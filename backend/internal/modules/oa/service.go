package oa

import (
	"api-oa-integrator/database"
	"api-oa-integrator/internal/modules/integrator"
	"api-oa-integrator/logger"
	"api-oa-integrator/utils"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"maps"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/spf13/viper"
	"github.com/sqlc-dev/pqtype"
)

func handleIdentificationEntry(c echo.Context, job *Job, metadata *RequestMetadata) {
	if job.JobType != "IDENTIFICATION" || job.TimeAndPlace.Device.DeviceType != "ENTRY" {
		return
	}
	// A facility no vendor site lists can never be verified, so answer S&B
	// before opening a transaction or calling any vendor.
	hasSite, err := database.New(database.D()).FacilityHasSite(context.Background(), metadata.facility)
	if err != nil || !hasSite {
		logger.LogData("info", fmt.Sprintf("facility %v not configured on any site, sending empty final message", metadata.facility), nil)
		go sendEmptyFinalMessage(metadata)
		return
	}

	lpn := job.MediaDataList.Identifier.Name
	lane := job.TimeAndPlace.Device.DeviceNumber
	btid := uuid.New().String()
	customerId := encryptLpn(lpn)

	jsonStr, err := json.Marshal(map[string]any{
		"steps": "identification_entry_start",
	})
	if err != nil {
		logger.LogData("error", fmt.Sprintf("Error Marshal %v", err), nil)
		go sendEmptyFinalMessage(metadata)
		return
	}
	data, err := database.New(database.D()).CreateOATransaction(context.Background(), database.CreateOATransactionParams{
		Businesstransactionid: btid,
		Device:                sql.NullString{String: metadata.device, Valid: true},
		Facility:              sql.NullString{String: metadata.facility, Valid: true},
		Jobid:                 sql.NullString{String: metadata.jobId, Valid: true},
		Lpn:                   sql.NullString{String: lpn, Valid: true},
		Customerid:            sql.NullString{String: customerId, Valid: true},
		Extra:                 pqtype.NullRawMessage{Valid: true, RawMessage: jsonStr},
		EntryLane:             sql.NullString{String: lane, Valid: true},
	})

	if err != nil {
		logger.LogData("error", fmt.Sprintf("Error create oa transaction %v", err), nil)
		go sendEmptyFinalMessage(metadata)
		return
	}

	configs, err := database.New(database.D()).GetIntegratorConfigs(context.Background())
	if err != nil {
		logger.LogData("error", fmt.Sprintf("Error create oa transaction %v", err), nil)
		go sendEmptyFinalMessage(metadata)
		return
	}

	var wg sync.WaitGroup
	vendorChannel := make(chan string, 1)
	// Session id each vendor issued on verify (Setel): the winner's is saved
	// as the vendor reference, the losers' are voided.
	var sessionMu sync.Mutex
	sessionIds := map[string]string{}

	for i := range configs {
		wg.Add(1)
		go func(vendorName string) {
			defer wg.Done()
			// Declared here, not assigned to the outer err: every goroutine
			// shared that variable, so a vendor that failed could read another
			// vendor's nil and publish itself as the winner, sending S&B the
			// wrong provider and client id.
			sessionId, err := integrator.VerifyVehicle(vendorName, metadata.facility, lpn, lane)

			if err != nil {
				logger.LogData("error", fmt.Sprintf("Error integrator.VerifyVehicle %v", err), map[string]interface{}{
					"lpn":        lpn,
					"vendorName": vendorName,
					"facility":   metadata.facility,
				})
				return
			}
			sessionMu.Lock()
			sessionIds[vendorName] = sessionId
			sessionMu.Unlock()
			select {
			case vendorChannel <- vendorName:
			default: // Ignore if already filled
			}
		}(configs[i].Name.String)
	}

	wg.Wait()
	close(vendorChannel)

	var successfulVendor string
	select {
	case successfulVendor = <-vendorChannel:
		fmt.Printf("Success from: %s\n", successfulVendor)
	default:
		go sendEmptyFinalMessage(metadata)
		return
	}

	go func() {
		for _, cfg := range configs {
			vendor := cfg.Name.String
			if vendor != successfulVendor {
				go integrator.CancelEntry(sessionIds[vendor], vendor, metadata.facility)
			}
		}
	}()

	go func() {
		if successfulVendor == "" {
			go sendEmptyFinalMessage(metadata)
			return
		}

		jsonStr, err := json.Marshal(map[string]any{
			"steps": "identification_entry_done",
		})
		if err != nil {
			logger.LogData("error", fmt.Sprintf("Error Marshal %v", err), nil)
			go sendEmptyFinalMessage(metadata)
			return
		}

		config, err := utils.FirstWhere(configs, func(config database.IntegratorConfig) bool {
			return config.Name.String == successfulVendor
		})

		_, err = database.New(database.D()).UpdateOATransaction(context.Background(), database.UpdateOATransactionParams{
			Businesstransactionid: data.Businesstransactionid,
			Extra:                 pqtype.NullRawMessage{Valid: true, RawMessage: jsonStr},
			IntegratorID: uuid.NullUUID{
				UUID: config.ID, Valid: true,
			},
			VendorReferenceID: sql.NullString{String: sessionIds[successfulVendor], Valid: sessionIds[successfulVendor] != ""},
		})
		if err != nil {
			// Without the integrator and vendor reference saved, exit cannot
			// charge, so reject the entry and void the vendor's session.
			logger.LogData("error", fmt.Sprintf("Error update oa transaction %v", err), map[string]interface{}{"btid": btid, "vendorName": successfulVendor})
			go integrator.CancelEntry(sessionIds[successfulVendor], successfulVendor, metadata.facility)
			go sendEmptyFinalMessage(metadata)
			return
		}
		sendFinalMessageCustomer(metadata, FMCReq{
			Identifier:          Identifier{Name: lpn},
			BusinessTransaction: &BusinessTransaction{ID: btid},
			CustomerInformation: &CustomerInformation{
				Customer: Customer{
					CustomerId:    data.Customerid.String,
					CustomerGroup: successfulVendor,
				},
			},
			PaymentInformation: BuildPaymentInformation(nil),
		}, successfulVendor)
		watchLeaveLoopEntry(btid, config, sessionIds[successfulVendor], metadata)
	}()

	if c.Request().Header.Get("istest") != "" {
		c.Response().Header().Set("btid", btid)
		c.Response().Header().Set("customerId", data.Customerid.String)
	}
}

// stepEntryCancelled marks an entry whose LEAVE_LOOP never came: the vendor
// session is cancelled and a late leave loop or exit gets an empty final
// message.
const stepEntryCancelled = "entry_cancelled_no_leave_loop"

func entryCancelled(t database.OaTransaction) bool {
	var extra map[string]any
	_ = json.Unmarshal(t.Extra.RawMessage, &extra)
	return extra["steps"] == stepEntryCancelled
}

// watchLeaveLoopEntry waits the leave loop timeout after a successful entry
// identification. If the entry is still at identification_entry_done the
// vehicle never drove in, so the vendor session is cancelled.
// ponytail: in-memory wait, lost on restart; sweep identification_entry_done rows if that matters.
func watchLeaveLoopEntry(btid string, cfg database.IntegratorConfig, sessionId string, metadata *RequestMetadata) {
	timeout := leaveLoopTimeout(cfg, metadata.facility)
	time.Sleep(timeout)

	oaTxn, err := database.New(database.D()).GetLatestOATransaction(context.Background(), btid)
	if err != nil {
		logger.LogData("error", fmt.Sprintf("leave loop watch: get btid=%s: %v", btid, err), nil)
		return
	}
	var extra map[string]any
	_ = json.Unmarshal(oaTxn.Extra.RawMessage, &extra)
	if extra["steps"] != "identification_entry_done" {
		return
	}

	vendor := cfg.Name.String
	logger.LogData("warn", fmt.Sprintf("no entry leave loop within %v, cancelling %s session for btid=%s", timeout, vendor, btid), nil)
	integrator.CancelEntry(sessionId, vendor, metadata.facility)

	jsonStr, _ := json.Marshal(map[string]any{"steps": stepEntryCancelled})
	if _, err = database.New(database.D()).CreateOATransaction(context.Background(), database.CreateOATransactionParams{
		Businesstransactionid: btid,
		Device:                oaTxn.Device,
		Facility:              oaTxn.Facility,
		Jobid:                 oaTxn.Jobid,
		Lpn:                   oaTxn.Lpn,
		Customerid:            oaTxn.Customerid,
		Extra:                 pqtype.NullRawMessage{Valid: true, RawMessage: jsonStr},
		EntryLane:             oaTxn.EntryLane,
		IntegratorID:          oaTxn.IntegratorID,
	}); err != nil {
		logger.LogData("error", fmt.Sprintf("leave loop watch: save cancel for btid=%s: %v", btid, err), nil)
	}
}

// leaveLoopTimeout is the site's override when set, else the config's.
func leaveLoopTimeout(cfg database.IntegratorConfig, facility string) time.Duration {
	sec := cfg.LeaveLoopTimeoutSec
	site, err := database.New(database.D()).GetSiteByConfigAndFacility(context.Background(), database.GetSiteByConfigAndFacilityParams{
		IntegratorConfigID: cfg.ID,
		Facility:           facility,
	})
	if err == nil && site.LeaveLoopTimeoutSec.Valid && site.LeaveLoopTimeoutSec.Int32 > 0 {
		sec = site.LeaveLoopTimeoutSec.Int32
	}
	if sec <= 0 {
		sec = 30
	}
	return time.Duration(sec) * time.Second
}

func handleLeaveLoopEntry(job *Job, metadata *RequestMetadata) {
	if job.JobType != "LEAVE_LOOP" || job.TimeAndPlace.Device.DeviceType != "ENTRY" {
		return
	}
	if job.BusinessTransaction == nil {
		go sendEmptyFinalMessage(metadata)
		return
	}

	if job.BusinessTransaction.ID == "" {
		go sendEmptyFinalMessage(metadata)
		return
	}

	jsonStr, err := json.Marshal(map[string]any{
		"steps": "leave_loop_entry_done",
	})

	if err != nil {
		go sendEmptyFinalMessage(metadata)
		return
	}

	btid := job.BusinessTransaction.ID
	oaTxn, err := database.New(database.D()).GetLatestOATransaction(context.Background(), btid)
	if entryCancelled(oaTxn) {
		logger.LogData("warn", fmt.Sprintf("leave loop after the entry was cancelled for btid=%s", btid), nil)
		go sendEmptyFinalMessage(metadata)
		return
	}

	_, _ = database.New(database.D()).CreateOATransaction(context.Background(), database.CreateOATransactionParams{
		Businesstransactionid: btid,
		Device:                sql.NullString{String: metadata.device, Valid: true},
		Facility:              sql.NullString{String: metadata.facility, Valid: true},
		Jobid:                 sql.NullString{String: metadata.jobId, Valid: true},
		Lpn:                   sql.NullString{String: oaTxn.Lpn.String, Valid: true},
		Customerid:            sql.NullString{String: oaTxn.Customerid.String, Valid: true},
		Extra:                 pqtype.NullRawMessage{Valid: true, RawMessage: jsonStr},
		EntryLane:             sql.NullString{String: oaTxn.EntryLane.String, Valid: true},
		IntegratorID:          oaTxn.IntegratorID,
	})
	go sendEmptyFinalMessage(metadata)
}

func handleIdentificationExit(job *Job, metadata *RequestMetadata) {
	if job.JobType != "IDENTIFICATION" || job.TimeAndPlace.Device.DeviceType != "EXIT" {
		return
	}

	if job.BusinessTransaction == nil {
		go sendEmptyFinalMessage(metadata)
		return
	}

	if job.BusinessTransaction.ID == "" {
		go sendEmptyFinalMessage(metadata)
		return
	}

	jsonStr, err := json.Marshal(map[string]any{
		"steps": "identification_exit_done",
	})

	if err != nil {
		go sendEmptyFinalMessage(metadata)
		return
	}

	lane := job.TimeAndPlace.Device.DeviceNumber
	btid := job.BusinessTransaction.ID
	oaTxn, err := database.New(database.D()).GetLatestOATransaction(context.Background(), btid)
	if entryCancelled(oaTxn) {
		logger.LogData("warn", fmt.Sprintf("exit for an entry cancelled without leave loop, btid=%s", btid), nil)
		go sendEmptyFinalMessage(metadata)
		return
	}
	config, err := database.New(database.D()).GetIntegratorConfig(context.Background(), oaTxn.IntegratorID.UUID)

	if err != nil {
		go sendEmptyFinalMessage(metadata)
		return
	}

	_, _ = database.New(database.D()).CreateOATransaction(context.Background(), database.CreateOATransactionParams{
		Businesstransactionid: btid,
		Device:                sql.NullString{String: metadata.device, Valid: true},
		Facility:              sql.NullString{String: metadata.facility, Valid: true},
		Jobid:                 sql.NullString{String: metadata.jobId, Valid: true},
		Lpn:                   sql.NullString{String: oaTxn.Lpn.String, Valid: true},
		Customerid:            sql.NullString{String: oaTxn.Customerid.String, Valid: true},
		Extra:                 pqtype.NullRawMessage{Valid: true, RawMessage: jsonStr},
		EntryLane:             sql.NullString{String: oaTxn.EntryLane.String, Valid: true},
		ExitLane:              sql.NullString{String: lane, Valid: true},
		IntegratorID:          oaTxn.IntegratorID,
	})

	go func() {
		cfg, err := database.New(database.D()).GetIntegratorConfigByName(context.Background(), sql.NullString{String: config.Name.String, Valid: true})
		if err != nil {
			go sendEmptyFinalMessage(metadata)
			return
		}
		sendFinalMessageCustomer(metadata, FMCReq{
			Identifier:          Identifier{Name: oaTxn.Lpn.String},
			BusinessTransaction: &BusinessTransaction{ID: oaTxn.Businesstransactionid},
			CustomerInformation: &CustomerInformation{Customer: Customer{
				CustomerId:    oaTxn.Customerid.String,
				CustomerGroup: cfg.Name.String,
			}},
			PaymentInformation: BuildPaymentInformation(nil),
		}, cfg.Name.String)
	}()
}

func handlePaymentExit(job *Job, metadata *RequestMetadata) {
	if job.JobType != "PAYMENT" || job.TimeAndPlace.Device.DeviceType != "EXIT" {
		return
	}

	if job.BusinessTransaction == nil {
		go sendEmptyFinalMessage(metadata)
		return
	}
	btid := job.BusinessTransaction.ID

	jsonStr, err := json.Marshal(map[string]any{
		"steps": "payment_exit_start",
	})

	if err != nil {
		go sendEmptyFinalMessage(metadata)
		return
	}

	lpn := job.MediaDataList.Identifier.Name

	oaTxn, err := database.New(database.D()).GetLatestOATransaction(context.Background(), btid)

	if err != nil {
		go sendEmptyFinalMessage(metadata)
		return
	}

	var extra map[string]string
	_ = json.Unmarshal(oaTxn.Extra.RawMessage, &extra)

	_, _ = database.New(database.D()).CreateOATransaction(context.Background(), database.CreateOATransactionParams{
		Businesstransactionid: btid,
		Device:                sql.NullString{String: metadata.device, Valid: true},
		Facility:              sql.NullString{String: metadata.facility, Valid: true},
		Jobid:                 sql.NullString{String: metadata.jobId, Valid: true},
		Lpn:                   sql.NullString{String: oaTxn.Lpn.String, Valid: true},
		Customerid:            sql.NullString{String: oaTxn.Customerid.String, Valid: true},
		Extra:                 pqtype.NullRawMessage{Valid: true, RawMessage: jsonStr},
		EntryLane:             sql.NullString{String: oaTxn.EntryLane.String, Valid: true},
		ExitLane:              sql.NullString{String: oaTxn.ExitLane.String, Valid: true},
		IntegratorID:          oaTxn.IntegratorID,
	})

	cfg, err := database.New(database.D()).GetIntegratorConfig(context.Background(), oaTxn.IntegratorID.UUID)

	if err != nil {
		go sendEmptyFinalMessage(metadata)
		return
	}

	customerInformation := &CustomerInformation{Customer: Customer{
		CustomerId:    oaTxn.Customerid.String,
		CustomerGroup: cfg.Name.String,
	}}

	sendZeroAmount := func() {
		sendFinalMessageCustomer(metadata, FMCReq{
			Identifier:          Identifier{Name: oaTxn.Lpn.String},
			BusinessTransaction: &BusinessTransaction{ID: oaTxn.Businesstransactionid},
			CustomerInformation: customerInformation,
			PaymentInformation: BuildPaymentInformation(&PaymentData{
				OriginalAmount: OriginalAmount{
					VatRate: job.PaymentData.OriginalAmount.VatRate,
					Amount:  "0",
				},
			}),
		}, cfg.Name.String)
	}

	amount, err := strconv.ParseFloat(job.PaymentData.OriginalAmount.Amount, 64)
	if err != nil {
		logger.LogData("error", fmt.Sprintf("failed to ParseFloat %v", err), nil)
		go sendZeroAmount()
		return
	}
	amountConv := amount / 100

	if extra["steps"] != "identification_exit_done" && extra["steps"] != "leave_loop_entry_done" {
		logger.LogData("error", "previous step is not either identification_exit_done or leave_loop_entry_done", nil)
		go sendZeroAmount()
		return
	}

	arg := integrator.TransactionArg{
		LPN:                   lpn,
		EntryLane:             oaTxn.EntryLane.String,
		ExitLane:              oaTxn.ExitLane.String,
		Amount:                amountConv,
		EntryAt:               oaTxn.CreatedAt,
		BusinessTransactionId: btid,
		Client:                cfg.Name.String,
		Facility:              metadata.facility,
	}
	err = integrator.PerformTransaction(arg)
	if err != nil {
		jsonStr, err = json.Marshal(map[string]any{
			"steps": "payment_exit_error",
			"error": err.Error(),
		})
		go sendZeroAmount()
		_, _ = database.New(database.D()).CreateOATransaction(context.Background(), database.CreateOATransactionParams{
			Businesstransactionid: btid,
			Device:                sql.NullString{String: metadata.device, Valid: true},
			Facility:              sql.NullString{String: metadata.facility, Valid: true},
			Jobid:                 sql.NullString{String: metadata.jobId, Valid: true},
			Lpn:                   sql.NullString{String: oaTxn.Lpn.String, Valid: true},
			Customerid:            sql.NullString{String: oaTxn.Customerid.String, Valid: true},
			Extra:                 pqtype.NullRawMessage{Valid: true, RawMessage: jsonStr},
			EntryLane:             sql.NullString{String: oaTxn.EntryLane.String, Valid: true},
			ExitLane:              sql.NullString{String: oaTxn.ExitLane.String, Valid: true},
			IntegratorID:          oaTxn.IntegratorID,
		})
		return
	}
	jsonStr, err = json.Marshal(map[string]any{
		"steps":     "payment_exit_done",
		"paymentAt": time.Now().UTC(),
	})

	if err != nil {
		go sendZeroAmount()
		return
	}

	_, err = database.New(database.D()).CreateOATransaction(context.Background(), database.CreateOATransactionParams{
		Businesstransactionid: btid,
		Device:                sql.NullString{String: metadata.device, Valid: true},
		Facility:              sql.NullString{String: metadata.facility, Valid: true},
		Jobid:                 sql.NullString{String: metadata.jobId, Valid: true},
		Lpn:                   sql.NullString{String: oaTxn.Lpn.String, Valid: true},
		Customerid:            sql.NullString{String: oaTxn.Customerid.String, Valid: true},
		Extra:                 pqtype.NullRawMessage{Valid: true, RawMessage: jsonStr},
		EntryLane:             sql.NullString{String: oaTxn.EntryLane.String, Valid: true},
		ExitLane:              sql.NullString{String: oaTxn.ExitLane.String, Valid: true},
		IntegratorID:          oaTxn.IntegratorID,
	})
	if err != nil {
		logger.LogData("error", fmt.Sprintf("failed to save payment_exit_done for btid=%s: %v", btid, err), nil)
	}

	go sendFinalMessageCustomer(metadata, FMCReq{
		Identifier:          Identifier{Name: oaTxn.Lpn.String},
		BusinessTransaction: &BusinessTransaction{ID: oaTxn.Businesstransactionid},
		CustomerInformation: customerInformation,
		PaymentInformation: BuildPaymentInformation(&PaymentData{
			OriginalAmount: OriginalAmount{
				VatRate: job.PaymentData.OriginalAmount.VatRate,
				Amount:  job.PaymentData.OriginalAmount.Amount,
			},
		}),
	}, cfg.Name.String)
}

func handleLeaveLoopExit(job *Job, metadata *RequestMetadata) {
	if job.JobType != "LEAVE_LOOP" || job.TimeAndPlace.Device.DeviceType != "EXIT" {
		return
	}

	lpn := job.MediaDataList.Identifier.Name

	if job.BusinessTransaction == nil {
		go sendEmptyFinalMessage(metadata)
		return
	}

	btid := job.BusinessTransaction.ID

	oaTxn, err := database.New(database.D()).GetLatestOATransaction(context.Background(), btid)

	var extra map[string]any

	err = json.Unmarshal(oaTxn.Extra.RawMessage, &extra)
	if err != nil {
		go sendEmptyFinalMessage(metadata)
		return
	}

	cfg, err := database.New(database.D()).GetIntegratorConfig(context.Background(), oaTxn.IntegratorID.UUID)

	if extra["steps"] != "payment_exit_done" {
		logger.LogData("warn", fmt.Sprintf("handleLeaveLoopExit: steps is '%v' (not payment_exit_done), performing 0-amount transaction for btid=%s", extra["steps"], btid), nil)
		arg := integrator.TransactionArg{
			LPN:                   lpn,
			EntryLane:             oaTxn.EntryLane.String,
			ExitLane:              oaTxn.ExitLane.String,
			Amount:                0.00,
			EntryAt:               oaTxn.CreatedAt,
			BusinessTransactionId: btid,
			Client:                cfg.Name.String,
			Facility:              metadata.facility,
		}
		err = integrator.PerformTransaction(arg)
	}

	newExtra := map[string]any{
		"steps":   "exit_leave_loop_done",
		"leaveAt": time.Now().UTC(),
	}

	maps.Copy(extra, newExtra)

	jsonStr, err := json.Marshal(extra)
	if err != nil {
		go sendEmptyFinalMessage(metadata)
		return
	}

	_, _ = database.New(database.D()).CreateOATransaction(context.Background(), database.CreateOATransactionParams{
		Businesstransactionid: btid,
		Device:                sql.NullString{String: metadata.device, Valid: true},
		Facility:              sql.NullString{String: metadata.facility, Valid: true},
		Jobid:                 sql.NullString{String: metadata.jobId, Valid: true},
		Lpn:                   sql.NullString{String: oaTxn.Lpn.String, Valid: true},
		Customerid:            sql.NullString{String: oaTxn.Customerid.String, Valid: true},
		Extra:                 pqtype.NullRawMessage{Valid: true, RawMessage: jsonStr},
		EntryLane:             sql.NullString{String: oaTxn.EntryLane.String, Valid: true},
		ExitLane:              sql.NullString{String: oaTxn.ExitLane.String, Valid: true},
		IntegratorID:          oaTxn.IntegratorID,
	})

	go sendEmptyFinalMessage(metadata)
}

type FMCReq struct {
	PaymentInformation  *PaymentInformation
	BusinessTransaction *BusinessTransaction
	CustomerInformation *CustomerInformation
	Identifier          Identifier
}

// providerIdFor returns the providerId of the site owning facility. S&B
// accepts a single providerId per server, so this is the value that must come
// back on the final message for that facility.
func providerIdFor(cfg database.IntegratorConfig, facility string) int32 {
	site, err := database.New(database.D()).GetSiteByConfigAndFacility(context.Background(), database.GetSiteByConfigAndFacilityParams{
		IntegratorConfigID: cfg.ID,
		Facility:           facility,
	})
	if err != nil {
		logger.LogData("error", fmt.Sprintf("no site for facility %v: %v", facility, err), nil)
		return 0
	}
	return site.ProviderID.Int32
}

func sendFinalMessageCustomer(metadata *RequestMetadata, in FMCReq, vendorName string) {
	time.Sleep(500 * time.Millisecond)
	config, err := database.New(database.D()).GetSnbConfigByFacilityAndDevice(context.Background(), database.GetSnbConfigByFacilityAndDeviceParams{
		Device:   metadata.device,
		Facility: metadata.facility,
	})

	if err != nil {
		logger.LogData("error", fmt.Sprintf("sendFinalMessageCustomer: no snb_config for facility %v device %v: %v", metadata.facility, metadata.device, err), nil)
		go sendEmptyFinalMessage(metadata)
		return
	}

	vendor, err := database.New(database.D()).GetIntegratorConfigByName(context.Background(), sql.NullString{String: vendorName, Valid: true})

	var counting *string = nil
	if in.PaymentInformation != nil {
		_counting := "NON-RESERVED"
		counting = &_counting
	}
	xmlData, err := xml.Marshal(&FinalMessageCustomer{
		PaymentInformation: in.PaymentInformation,
		ProviderInformation: &ProviderInformation{
			Provider: Provider{
				ProviderId:   fmt.Sprintf("%v", providerIdFor(vendor, metadata.facility)),
				ProviderName: vendor.Name.String,
			},
		},
		Counting: counting,
		MediaDataList: &[]MediaDataList{
			{
				MediaType:  "LICENSE_PLATE",
				Identifier: in.Identifier,
			},
		},
		CustomerInformation: in.CustomerInformation,
		BusinessTransaction: in.BusinessTransaction,
	})
	if err != nil {
		logger.LogData("error", fmt.Sprintf("sendFinalMessageCustomer: marshal XML: %v", err), nil)
		go sendEmptyFinalMessage(metadata)
		return
	}

	req, err := http.NewRequest("PUT", fmt.Sprintf("%v/AuthorizationServiceSB/%v/%v/%v/finalmessage", config.Endpoint.String, metadata.facility, metadata.device, metadata.jobId), bytes.NewBuffer(xmlData))
	if err != nil {
		logger.LogData("error", fmt.Sprintf("sendFinalMessageCustomer: create request: %v", err), nil)
		go sendEmptyFinalMessage(metadata)
		return
	}

	req.Header.Set("Content-Type", "application/xml")
	req.SetBasicAuth(config.Username.String, config.Password.String)

	resp, err := utils.GlobalInsecureHttpClient.Do(req)
	if err != nil {
		logger.LogData("error", fmt.Sprintf("sendFinalMessageCustomer: send request: %v", err), nil)
		go sendEmptyFinalMessage(metadata)
		return
	}
	defer resp.Body.Close()
	return
}

func sendEmptyFinalMessage(metadata *RequestMetadata) {
	config, err := database.New(database.D()).GetSnbConfigByFacilityAndDevice(context.Background(), database.GetSnbConfigByFacilityAndDeviceParams{
		Device:   metadata.device,
		Facility: metadata.facility,
	})

	if err != nil {
		logger.LogData("error", fmt.Sprintf("sendEmptyFinalMessage: no snb_config for facility %v device %v: %v", metadata.facility, metadata.device, err), nil)
		return
	}

	xmlData, err := xml.Marshal(&FinalMessageCustomer{})
	if err != nil {
		logger.LogData("error", fmt.Sprintf("sendEmptyFinalMessage: marshal XML: %v", err), nil)
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second*10)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "PUT", fmt.Sprintf("%v/AuthorizationServiceSB/%v/%v/%v/finalmessage", config.Endpoint.String, metadata.facility, metadata.device, metadata.jobId), bytes.NewBuffer(xmlData))
	if err != nil {
		logger.LogData("error", fmt.Sprintf("sendEmptyFinalMessage: create request: %v", err), nil)
		return
	}
	req.Header.Set("Content-Type", "application/xml")
	req.SetBasicAuth(config.Username.String, config.Password.String)

	resp, err := utils.GlobalInsecureHttpClient.Do(req)
	if err != nil {
		logger.LogData("error", fmt.Sprintf("sendEmptyFinalMessage: send request: %v", err), nil)
		return
	}
	defer resp.Body.Close()
}

func CheckSystemAvailability(facility, device string) error {
	config, err := database.New(database.D()).GetSnbConfigByFacilityAndDevice(context.Background(), database.GetSnbConfigByFacilityAndDeviceParams{
		Device:   device,
		Facility: facility,
	})

	if err != nil {
		fmt.Println("Error get config", err)
		return err
	}

	// Fake request body. Request body is required for this endpoint.
	// We don't really care about the response. We're good if there is response.
	xmlOut := []byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><version>
	<customerVersion>%v</customerVersion>
	<sbAuthorizationServiceVersion>2.5.6</sbAuthorizationServiceVersion>
	<configuration>
	</configuration>
	</version>`, viper.GetString("app.version")))

	ctx, cancel := context.WithTimeout(context.Background(), time.Second*5)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, "PUT", fmt.Sprintf("%v/AuthorizationServiceSB/version", config.Endpoint.String), bytes.NewBuffer(xmlOut))
	if err != nil {
		fmt.Println("Error creating request:", err)
		return err
	}
	req.Header.Set("Content-Type", "application/xml")
	req.SetBasicAuth(config.Username.String, config.Password.String)

	resp, err := utils.GlobalInsecureHttpClient.Do(req)
	if err != nil {
		fmt.Println("Error sending request:", err)
		return err
	}
	defer resp.Body.Close()
	return nil
}
