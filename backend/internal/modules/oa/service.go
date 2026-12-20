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

// received tags metadata with the visit t belongs to and logs that S&B sent
// the job. The plate comes from the job, else from the visit.
func (m *RequestMetadata) received(job *Job, t database.OaTransaction) {
	m.journey.BTID = t.Businesstransactionid
	m.journey.LPN = job.MediaDataList.Identifier.Name
	if m.journey.LPN == "" {
		m.journey.LPN = t.Lpn.String
	}
	m.journey.Step("info", "sb_job", map[string]any{
		"jobType":    job.JobType,
		"deviceType": job.TimeAndPlace.Device.DeviceType,
		"device":     m.device,
		"facility":   m.facility,
		"jobId":      m.jobId,
	})
}

// party is the journey with p as the other side, for a vendor's steps.
func (m *RequestMetadata) party(p string) logger.Journey {
	j := m.journey
	j.Party = p
	return j
}

// entryAt is when the visit entered: the created_at of its first row. Every
// step adds a row, so t.CreatedAt is only the latest step's time. Falls back
// to it if the lookup fails.
func entryAt(t database.OaTransaction) time.Time {
	at, err := database.New(database.D()).GetOATransactionEntryAt(context.Background(), t.Businesstransactionid)
	if err != nil {
		logger.LogData("error", fmt.Sprintf("entry time for btid=%s: %v", t.Businesstransactionid, err), nil)
		return t.CreatedAt
	}
	return at
}

// vendorFor loads the transaction's integrator with the site owning facility.
func vendorFor(t database.OaTransaction, metadata *RequestMetadata) (integrator.Vendor, error) {
	row, err := database.New(database.D()).GetVendorByConfigAndFacility(context.Background(), database.GetVendorByConfigAndFacilityParams{
		ConfigID: t.IntegratorID.UUID,
		Facility: metadata.facility,
	})
	if err != nil {
		metadata.journey.Step("error", "no_vendor_site", map[string]any{"facility": metadata.facility, "error": err.Error()})
	}
	return integrator.Vendor(row), err
}

func handleIdentificationEntry(c echo.Context, job *Job, metadata *RequestMetadata) {
	if job.JobType != "IDENTIFICATION" || job.TimeAndPlace.Device.DeviceType != "ENTRY" {
		return
	}
	lpn := job.MediaDataList.Identifier.Name
	lane := job.TimeAndPlace.Device.DeviceNumber
	btid := uuid.New().String()
	customerId := encryptLpn(lpn)
	metadata.received(job, database.OaTransaction{Businesstransactionid: btid})

	// Only configs with a site owning this facility can verify the vehicle. A
	// site limited to lanes takes those lanes from the facility-wide sites. If
	// there are none, answer S&B before opening a transaction or calling any
	// vendor.
	rows, err := database.New(database.D()).GetVendorsByFacility(context.Background(), database.GetVendorsByFacilityParams{
		Facility: metadata.facility,
		Lane:     lane,
	})
	if err != nil || len(rows) == 0 {
		metadata.journey.Step("warn", "entry_no_site", map[string]any{"facility": metadata.facility, "lane": lane})
		go sendEmptyFinalMessage(metadata)
		return
	}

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
		metadata.journey.Step("error", "entry_save_failed", map[string]any{"error": err.Error()})
		go sendEmptyFinalMessage(metadata)
		return
	}

	vendors := make([]integrator.Vendor, len(rows))
	for i := range rows {
		vendors[i] = integrator.Vendor(rows[i])
	}

	// Every vendor verifies at once. The first to accept wins; the others get
	// entryWinnerGrace to answer, then entry goes ahead without them. Each
	// loser is cancelled once its answer is known, however late.
	type verifyResult struct {
		i         int
		sessionId string
		ok        bool
	}
	results := make(chan verifyResult, len(vendors))
	for i := range vendors {
		go func(i int) {
			j := metadata.party(vendors[i].IntegratorConfig.Name.String)
			sessionId, err := integrator.VerifyVehicle(vendors[i], j, lpn, lane)
			if err != nil {
				j.Step("error", "vendor_rejected", map[string]any{"error": err.Error()})
				results <- verifyResult{i: i}
				return
			}
			j.Step("info", "vendor_accepted", map[string]any{"sessionId": sessionId})
			results <- verifyResult{i: i, sessionId: sessionId, ok: true}
		}(i)
	}

	w := -1
	var sessionId string // the winner's
	var losers []verifyResult
	var grace <-chan time.Time // nil, so never fires, until there is a winner
	pending := len(vendors)
collect:
	for pending > 0 {
		select {
		case r := <-results:
			pending--
			if r.ok && w < 0 {
				w, sessionId = r.i, r.sessionId
				grace = time.After(entryWinnerGrace)
				continue
			}
			losers = append(losers, r)
		case <-grace:
			break collect
		}
	}

	if w < 0 {
		metadata.journey.Step("warn", "no_vendor_accepted", nil)
		go sendEmptyFinalMessage(metadata)
		return
	}
	vendor := vendors[w]
	vendorName := vendor.IntegratorConfig.Name.String
	for _, r := range losers {
		go integrator.CancelEntry(vendors[r.i], metadata.journey, r.sessionId, "lost to "+vendorName)
	}
	// Vendors still verifying after the grace period are cancelled when they
	// answer, so a late acceptance does not leave a session open.
	if pending > 0 {
		go func(pending int) {
			for ; pending > 0; pending-- {
				r := <-results
				integrator.CancelEntry(vendors[r.i], metadata.journey, r.sessionId, "lost to "+vendorName+" (answered after grace)")
			}
		}(pending)
	}
	metadata.party(vendorName).Step("info", "vendor_won", map[string]any{"sessionId": sessionId})

	timeout := leaveLoopTimeout(vendor)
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
			// The sweeper cancels the entry if LEAVE_LOOP has not come by then.
			LeaveLoopTimeoutSec: sql.NullInt32{Int32: int32(timeout / time.Second), Valid: true},
		})
		if err != nil {
			// Without the integrator and vendor reference saved, exit cannot
			// charge, so reject the entry and void the vendor's session.
			metadata.journey.Step("error", "entry_save_failed", map[string]any{"error": err.Error()})
			go integrator.CancelEntry(vendor, metadata.journey, sessionId, "entry not saved")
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
		metadata.journey.Step("info", "leave_loop_wait", map[string]any{"timeoutSec": timeout.Seconds()})
	}()

	if c.Request().Header.Get("istest") != "" {
		c.Response().Header().Set("btid", btid)
		c.Response().Header().Set("customerId", data.Customerid.String)
	}
}

// entryWinnerGrace is how long entry waits, after the first vendor accepts,
// for the other vendors to answer before going ahead with the winner.
const entryWinnerGrace = 2 * time.Second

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

// SweepLeaveLoops cancels, every second, the entries whose leave loop
// deadline passed. The deadline is in the DB, so waits survive a restart.
func SweepLeaveLoops() {
	for range time.Tick(time.Second) {
		due, err := database.New(database.D()).ClaimDueLeaveLoops(context.Background())
		if err != nil {
			logger.LogData("error", fmt.Sprintf("leave loop sweep: %v", err), nil)
			continue
		}
		for _, t := range due {
			go cancelIfNoLeaveLoop(t)
		}
	}
}

// cancelIfNoLeaveLoop cancels the vendor session of entry row t if the visit
// is still at identification_entry_done: the vehicle never drove in.
// ponytail: the deadline is cleared before the cancel, so a crash in between drops that one cancel.
func cancelIfNoLeaveLoop(t database.OaTransaction) {
	btid := t.Businesstransactionid
	metadata := &RequestMetadata{
		device:   t.Device.String,
		facility: t.Facility.String,
		jobId:    t.Jobid.String,
		journey:  logger.Journey{BTID: btid, LPN: t.Lpn.String},
	}
	oaTxn, err := database.New(database.D()).GetLatestOATransaction(context.Background(), btid)
	if err != nil {
		logger.LogData("error", fmt.Sprintf("leave loop sweep: get btid=%s: %v", btid, err), nil)
		return
	}
	if steps(oaTxn) != "identification_entry_done" {
		return
	}
	vendor, err := vendorFor(oaTxn, metadata)
	if err != nil {
		// Still mark it, so later jobs for this visit get an empty final message.
		_ = recordStep(oaTxn, metadata, map[string]any{"steps": stepEntryCancelled})
		return
	}

	// Invalidate the transaction first, for every vendor, so a job arriving
	// during the vendor call already sees it cancelled. Vendors without a
	// cancel endpoint (TNG) only get this mark.
	timeout := leaveLoopTimeout(vendor)
	metadata.party(vendor.IntegratorConfig.Name.String).Step("warn", stepEntryCancelled, map[string]any{"timeoutSec": timeout.Seconds()})
	_ = recordStep(oaTxn, metadata, map[string]any{"steps": stepEntryCancelled})
	integrator.CancelEntry(vendor, metadata.journey, t.VendorReferenceID.String, fmt.Sprintf("no entry leave loop within %v", timeout))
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
	oaTxn.Businesstransactionid = btid
	metadata.received(job, oaTxn)
	if entryCancelled(oaTxn) {
		metadata.journey.Step("warn", "leave_loop_after_cancel", nil)
		go sendEmptyFinalMessage(metadata)
		return
	}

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
	oaTxn.Businesstransactionid = btid
	metadata.received(job, oaTxn)
	if entryCancelled(oaTxn) {
		metadata.journey.Step("warn", "exit_after_cancel", nil)
		go sendEmptyFinalMessage(metadata)
		return
	}
	vendor, err := vendorFor(oaTxn, metadata)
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
	oaTxn.Businesstransactionid = btid
	metadata.received(job, oaTxn)
	if err != nil {
		metadata.journey.Step("error", "visit_not_found", map[string]any{"error": err.Error()})
		go sendEmptyFinalMessage(metadata)
		return
	}
	if entryCancelled(oaTxn) {
		metadata.journey.Step("warn", "payment_after_cancel", nil)
		go sendEmptyFinalMessage(metadata)
		return
	}
	prevStep := steps(oaTxn)

	_ = recordStep(oaTxn, metadata, map[string]any{"steps": "payment_exit_start"})

	vendor, err := vendorFor(oaTxn, metadata)
	if err != nil {
		go sendEmptyFinalMessage(metadata)
		return
	}
	vendorName := vendor.IntegratorConfig.Name.String
	j := metadata.party(vendorName)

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
		j.Step("error", "payment_failed", map[string]any{"error": "invalid amount " + job.PaymentData.OriginalAmount.Amount})
		go sendAmount("0")
		return
	}

	if prevStep != "identification_exit_done" && prevStep != "leave_loop_entry_done" {
		j.Step("error", "payment_failed", map[string]any{"error": fmt.Sprintf("previous step is %v, not identification_exit_done or leave_loop_entry_done", prevStep)})
		go sendAmount("0")
		return
	}

	err = integrator.PerformTransaction(integrator.TransactionArg{
		LPN:                   lpn,
		EntryLane:             oaTxn.EntryLane.String,
		ExitLane:              oaTxn.ExitLane.String,
		Amount:                amount / 100,
		EntryAt:               entryAt(oaTxn),
		BusinessTransactionId: btid,
		Vendor:                vendor,
		Facility:              metadata.facility,
	})
	if err != nil {
		j.Step("error", "payment_failed", map[string]any{"amount": amount / 100, "error": err.Error()})
		go sendAmount("0")
		_ = recordStep(oaTxn, metadata, map[string]any{"steps": "payment_exit_error", "error": err.Error()})
		return
	}
	j.Step("info", "payment_done", map[string]any{"amount": amount / 100})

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
	oaTxn.Businesstransactionid = btid
	metadata.received(job, oaTxn)

	if entryCancelled(oaTxn) {
		metadata.journey.Step("warn", "exit_leave_loop_after_cancel", nil)
		go sendEmptyFinalMessage(metadata)
		return
	}

	var extra map[string]any
	if err := json.Unmarshal(oaTxn.Extra.RawMessage, &extra); err != nil {
		go sendEmptyFinalMessage(metadata)
		return
	}

	// The vendor is only needed when payment never completed.
	if extra["steps"] != "payment_exit_done" {
		metadata.journey.Step("warn", "zero_amount_charge", map[string]any{"previousStep": extra["steps"]})
		if vendor, err := vendorFor(oaTxn, metadata); err == nil {
			_ = integrator.PerformTransaction(integrator.TransactionArg{
				LPN:                   lpn,
				EntryLane:             oaTxn.EntryLane.String,
				ExitLane:              oaTxn.ExitLane.String,
				Amount:                0.00,
				EntryAt:               entryAt(oaTxn),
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
		metadata.party("S&B").Step("error", "sb_not_configured", map[string]any{"facility": metadata.facility, "device": metadata.device, "error": err.Error()})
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

	req, err := http.NewRequestWithContext(metadata.party("S&B").Ctx(), "PUT", fmt.Sprintf("%v/AuthorizationServiceSB/%v/%v/%v/finalmessage", config.Endpoint.String, metadata.facility, metadata.device, metadata.jobId), bytes.NewBuffer(xmlData))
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
		metadata.party("S&B").Step("error", "sb_not_configured", map[string]any{"facility": metadata.facility, "device": metadata.device, "error": err.Error()})
		return
	}

	xmlData, err := xml.Marshal(&FinalMessageCustomer{})
	if err != nil {
		logger.LogData("error", fmt.Sprintf("sendEmptyFinalMessage: marshal XML: %v", err), nil)
		return
	}

	ctx, cancel := context.WithTimeout(metadata.party("S&B").Ctx(), time.Second*10)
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
