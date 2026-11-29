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

// recordStep adds a row for prev's transaction with new extra, carrying the
// identity (plate, customer, lanes, integrator) forward from prev.
func recordStep(prev database.OaTransaction, metadata *RequestMetadata, extra map[string]any) error {
	jsonStr, err := json.Marshal(extra)
	if err != nil {
		return err
	}
	_, err = database.New(database.D()).CreateOATransaction(context.Background(), database.CreateOATransactionParams{
		Businesstransactionid: prev.Businesstransactionid,
		Device:                sql.NullString{String: metadata.device, Valid: true},
		Facility:              sql.NullString{String: metadata.facility, Valid: true},
		Jobid:                 sql.NullString{String: metadata.jobId, Valid: true},
		Lpn:                   sql.NullString{String: prev.Lpn.String, Valid: true},
		Customerid:            sql.NullString{String: prev.Customerid.String, Valid: true},
		Extra:                 pqtype.NullRawMessage{Valid: true, RawMessage: jsonStr},
		EntryLane:             sql.NullString{String: prev.EntryLane.String, Valid: true},
		ExitLane:              prev.ExitLane,
		IntegratorID:          prev.IntegratorID,
	})
	if err != nil {
		logger.LogData("error", fmt.Sprintf("save step %v for btid=%s: %v", extra["steps"], prev.Businesstransactionid, err), nil)
	}
	return err
}

// vendorFor loads the transaction's integrator with the site owning facility.
func vendorFor(t database.OaTransaction, facility string) (integrator.Vendor, error) {
	row, err := database.New(database.D()).GetVendorByConfigAndFacility(context.Background(), database.GetVendorByConfigAndFacilityParams{
		ConfigID: t.IntegratorID.UUID,
		Facility: facility,
	})
	if err != nil {
		logger.LogData("error", fmt.Sprintf("no vendor site for btid=%s facility %v: %v", t.Businesstransactionid, facility, err), nil)
	}
	return integrator.Vendor(row), err
}

func handleIdentificationEntry(c echo.Context, job *Job, metadata *RequestMetadata) {
	if job.JobType != "IDENTIFICATION" || job.TimeAndPlace.Device.DeviceType != "ENTRY" {
		return
	}
	// Only configs with a site owning this facility can verify the vehicle. If
	// there are none, answer S&B before opening a transaction or calling any
	// vendor.
	rows, err := database.New(database.D()).GetVendorsByFacility(context.Background(), metadata.facility)
	if err != nil || len(rows) == 0 {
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

	vendors := make([]integrator.Vendor, len(rows))
	for i := range rows {
		vendors[i] = integrator.Vendor(rows[i])
	}

	var wg sync.WaitGroup
	winner := make(chan int, 1)
	// Session id each vendor issued on verify (Setel), by index into vendors:
	// the winner's is saved as the vendor reference, the losers' are voided.
	sessionIds := make([]string, len(vendors))

	for i := range vendors {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sessionId, err := integrator.VerifyVehicle(vendors[i], lpn, lane)
			if err != nil {
				logger.LogData("error", fmt.Sprintf("Error integrator.VerifyVehicle %v", err), map[string]interface{}{
					"lpn":        lpn,
					"vendorName": vendors[i].IntegratorConfig.Name.String,
					"facility":   metadata.facility,
				})
				return
			}
			// Each goroutine writes only its own slot; wg.Wait orders the reads.
			sessionIds[i] = sessionId
			select {
			case winner <- i:
			default: // Ignore if already filled
			}
		}(i)
	}

	wg.Wait()
	close(winner)

	w, ok := <-winner
	if !ok {
		go sendEmptyFinalMessage(metadata)
		return
	}
	vendor := vendors[w]
	vendorName := vendor.IntegratorConfig.Name.String
	sessionId := sessionIds[w]
	fmt.Printf("Success from: %s\n", vendorName)

	for i := range vendors {
		if i != w {
			go integrator.CancelEntry(vendors[i], sessionIds[i])
		}
	}

	go func() {
		jsonStr, err := json.Marshal(map[string]any{
			"steps": "identification_entry_done",
		})
		if err != nil {
			logger.LogData("error", fmt.Sprintf("Error Marshal %v", err), nil)
			go sendEmptyFinalMessage(metadata)
			return
		}

		_, err = database.New(database.D()).UpdateOATransaction(context.Background(), database.UpdateOATransactionParams{
			Businesstransactionid: data.Businesstransactionid,
			Extra:                 pqtype.NullRawMessage{Valid: true, RawMessage: jsonStr},
			IntegratorID: uuid.NullUUID{
				UUID: vendor.IntegratorConfig.ID, Valid: true,
			},
			VendorReferenceID: sql.NullString{String: sessionId, Valid: sessionId != ""},
		})
		if err != nil {
			// Without the integrator and vendor reference saved, exit cannot
			// charge, so reject the entry and void the vendor's session.
			logger.LogData("error", fmt.Sprintf("Error update oa transaction %v", err), map[string]interface{}{"btid": btid, "vendorName": vendorName})
			go integrator.CancelEntry(vendor, sessionId)
			go sendEmptyFinalMessage(metadata)
			return
		}
		sendFinalMessageCustomer(metadata, FMCReq{
			Identifier:          Identifier{Name: lpn},
			BusinessTransaction: &BusinessTransaction{ID: btid},
			CustomerInformation: &CustomerInformation{
				Customer: Customer{
					CustomerId:    data.Customerid.String,
					CustomerGroup: vendorName,
				},
			},
			PaymentInformation: BuildPaymentInformation(nil),
		}, vendor)
		watchLeaveLoopEntry(btid, vendor, sessionId, metadata)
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

func steps(t database.OaTransaction) any {
	var extra map[string]any
	_ = json.Unmarshal(t.Extra.RawMessage, &extra)
	return extra["steps"]
}

func entryCancelled(t database.OaTransaction) bool {
	return steps(t) == stepEntryCancelled
}

// watchLeaveLoopEntry waits the leave loop timeout after a successful entry
// identification. If the entry is still at identification_entry_done the
// vehicle never drove in, so the vendor session is cancelled.
// ponytail: in-memory wait, lost on restart; sweep identification_entry_done rows if that matters.
func watchLeaveLoopEntry(btid string, vendor integrator.Vendor, sessionId string, metadata *RequestMetadata) {
	timeout := leaveLoopTimeout(vendor)
	time.Sleep(timeout)

	oaTxn, err := database.New(database.D()).GetLatestOATransaction(context.Background(), btid)
	if err != nil {
		logger.LogData("error", fmt.Sprintf("leave loop watch: get btid=%s: %v", btid, err), nil)
		return
	}
	if steps(oaTxn) != "identification_entry_done" {
		return
	}

	logger.LogData("warn", fmt.Sprintf("no entry leave loop within %v, cancelling %s session for btid=%s", timeout, vendor.IntegratorConfig.Name.String, btid), nil)
	integrator.CancelEntry(vendor, sessionId)
	_ = recordStep(oaTxn, metadata, map[string]any{"steps": stepEntryCancelled})
}

// leaveLoopTimeout is the site's override when set, else the config's.
func leaveLoopTimeout(vendor integrator.Vendor) time.Duration {
	sec := vendor.IntegratorConfig.LeaveLoopTimeoutSec
	if site := vendor.IntegratorSite; site.LeaveLoopTimeoutSec.Valid && site.LeaveLoopTimeoutSec.Int32 > 0 {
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
	if job.BusinessTransaction == nil || job.BusinessTransaction.ID == "" {
		go sendEmptyFinalMessage(metadata)
		return
	}

	btid := job.BusinessTransaction.ID
	oaTxn, _ := database.New(database.D()).GetLatestOATransaction(context.Background(), btid)
	if entryCancelled(oaTxn) {
		logger.LogData("warn", fmt.Sprintf("leave loop after the entry was cancelled for btid=%s", btid), nil)
		go sendEmptyFinalMessage(metadata)
		return
	}

	oaTxn.Businesstransactionid = btid
	_ = recordStep(oaTxn, metadata, map[string]any{"steps": "leave_loop_entry_done"})
	go sendEmptyFinalMessage(metadata)
}

func handleIdentificationExit(job *Job, metadata *RequestMetadata) {
	if job.JobType != "IDENTIFICATION" || job.TimeAndPlace.Device.DeviceType != "EXIT" {
		return
	}
	if job.BusinessTransaction == nil || job.BusinessTransaction.ID == "" {
		go sendEmptyFinalMessage(metadata)
		return
	}

	btid := job.BusinessTransaction.ID
	oaTxn, _ := database.New(database.D()).GetLatestOATransaction(context.Background(), btid)
	if entryCancelled(oaTxn) {
		logger.LogData("warn", fmt.Sprintf("exit for an entry cancelled without leave loop, btid=%s", btid), nil)
		go sendEmptyFinalMessage(metadata)
		return
	}
	vendor, err := vendorFor(oaTxn, metadata.facility)
	if err != nil {
		go sendEmptyFinalMessage(metadata)
		return
	}

	oaTxn.ExitLane = sql.NullString{String: job.TimeAndPlace.Device.DeviceNumber, Valid: true}
	_ = recordStep(oaTxn, metadata, map[string]any{"steps": "identification_exit_done"})

	vendorName := vendor.IntegratorConfig.Name.String
	go sendFinalMessageCustomer(metadata, FMCReq{
		Identifier:          Identifier{Name: oaTxn.Lpn.String},
		BusinessTransaction: &BusinessTransaction{ID: oaTxn.Businesstransactionid},
		CustomerInformation: &CustomerInformation{Customer: Customer{
			CustomerId:    oaTxn.Customerid.String,
			CustomerGroup: vendorName,
		}},
		PaymentInformation: BuildPaymentInformation(nil),
	}, vendor)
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
	lpn := job.MediaDataList.Identifier.Name

	oaTxn, err := database.New(database.D()).GetLatestOATransaction(context.Background(), btid)
	if err != nil {
		go sendEmptyFinalMessage(metadata)
		return
	}
	prevStep := steps(oaTxn)

	_ = recordStep(oaTxn, metadata, map[string]any{"steps": "payment_exit_start"})

	vendor, err := vendorFor(oaTxn, metadata.facility)
	if err != nil {
		go sendEmptyFinalMessage(metadata)
		return
	}
	vendorName := vendor.IntegratorConfig.Name.String

	customerInformation := &CustomerInformation{Customer: Customer{
		CustomerId:    oaTxn.Customerid.String,
		CustomerGroup: vendorName,
	}}
	sendAmount := func(amount string) {
		sendFinalMessageCustomer(metadata, FMCReq{
			Identifier:          Identifier{Name: oaTxn.Lpn.String},
			BusinessTransaction: &BusinessTransaction{ID: oaTxn.Businesstransactionid},
			CustomerInformation: customerInformation,
			PaymentInformation: BuildPaymentInformation(&PaymentData{
				OriginalAmount: OriginalAmount{
					VatRate: job.PaymentData.OriginalAmount.VatRate,
					Amount:  amount,
				},
			}),
		}, vendor)
	}

	amount, err := strconv.ParseFloat(job.PaymentData.OriginalAmount.Amount, 64)
	if err != nil {
		logger.LogData("error", fmt.Sprintf("failed to ParseFloat %v", err), nil)
		go sendAmount("0")
		return
	}

	if prevStep != "identification_exit_done" && prevStep != "leave_loop_entry_done" {
		logger.LogData("error", "previous step is not either identification_exit_done or leave_loop_entry_done", nil)
		go sendAmount("0")
		return
	}

	err = integrator.PerformTransaction(integrator.TransactionArg{
		LPN:                   lpn,
		EntryLane:             oaTxn.EntryLane.String,
		ExitLane:              oaTxn.ExitLane.String,
		Amount:                amount / 100,
		EntryAt:               oaTxn.CreatedAt,
		BusinessTransactionId: btid,
		Vendor:                vendor,
		Facility:              metadata.facility,
	})
	if err != nil {
		go sendAmount("0")
		_ = recordStep(oaTxn, metadata, map[string]any{"steps": "payment_exit_error", "error": err.Error()})
		return
	}

	_ = recordStep(oaTxn, metadata, map[string]any{"steps": "payment_exit_done", "paymentAt": time.Now().UTC()})
	go sendAmount(job.PaymentData.OriginalAmount.Amount)
}

func handleLeaveLoopExit(job *Job, metadata *RequestMetadata) {
	if job.JobType != "LEAVE_LOOP" || job.TimeAndPlace.Device.DeviceType != "EXIT" {
		return
	}
	if job.BusinessTransaction == nil {
		go sendEmptyFinalMessage(metadata)
		return
	}

	btid := job.BusinessTransaction.ID
	lpn := job.MediaDataList.Identifier.Name
	oaTxn, _ := database.New(database.D()).GetLatestOATransaction(context.Background(), btid)

	var extra map[string]any
	if err := json.Unmarshal(oaTxn.Extra.RawMessage, &extra); err != nil {
		go sendEmptyFinalMessage(metadata)
		return
	}

	// The vendor is only needed when payment never completed.
	if extra["steps"] != "payment_exit_done" {
		logger.LogData("warn", fmt.Sprintf("handleLeaveLoopExit: steps is '%v' (not payment_exit_done), performing 0-amount transaction for btid=%s", extra["steps"], btid), nil)
		if vendor, err := vendorFor(oaTxn, metadata.facility); err == nil {
			_ = integrator.PerformTransaction(integrator.TransactionArg{
				LPN:                   lpn,
				EntryLane:             oaTxn.EntryLane.String,
				ExitLane:              oaTxn.ExitLane.String,
				Amount:                0.00,
				EntryAt:               oaTxn.CreatedAt,
				BusinessTransactionId: btid,
				Vendor:                vendor,
				Facility:              metadata.facility,
			})
		}
	}

	maps.Copy(extra, map[string]any{
		"steps":   "exit_leave_loop_done",
		"leaveAt": time.Now().UTC(),
	})
	_ = recordStep(oaTxn, metadata, extra)
	go sendEmptyFinalMessage(metadata)
}

type FMCReq struct {
	PaymentInformation  *PaymentInformation
	BusinessTransaction *BusinessTransaction
	CustomerInformation *CustomerInformation
	Identifier          Identifier
}

func sendFinalMessageCustomer(metadata *RequestMetadata, in FMCReq, vendor integrator.Vendor) {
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

	var counting *string = nil
	if in.PaymentInformation != nil {
		_counting := "NON-RESERVED"
		counting = &_counting
	}
	xmlData, err := xml.Marshal(&FinalMessageCustomer{
		PaymentInformation: in.PaymentInformation,
		ProviderInformation: &ProviderInformation{
			Provider: Provider{
				// S&B accepts a single providerId per server, so the site
				// owning the facility decides it.
				ProviderId:   fmt.Sprintf("%v", vendor.IntegratorSite.ProviderID.Int32),
				ProviderName: vendor.IntegratorConfig.Name.String,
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
