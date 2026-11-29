package integrator

import (
	"api-oa-integrator/database"
	"api-oa-integrator/logger"
	"api-oa-integrator/setel"
	"api-oa-integrator/tng"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
)

var Integrators = []string{"tng", "setel"}

type Process interface {
	// VerifyVehicle returns the vendor's own session id when it issues one
	// (Setel), saved as the vendor reference id; "" otherwise.
	VerifyVehicle(plateNumber, entryLane string) (string, error)
	PerformTransaction(vendorReferenceId, locationId, plateNumber, entryLane, exitLane string, entryAt time.Time, amount float64) (map[string]any, map[string]any, *string, error)
	VoidTransaction(plateNumber, transactionId, reason string) error
	CancelEntry(vendorReferenceId string) error
}

// Vendor is a config with the site that owns the facility being served,
// loaded once per job by the oa module (GetVendorsByFacility or
// GetVendorByConfigAndFacility rows convert to it directly).
type Vendor struct {
	IntegratorConfig database.IntegratorConfig
	IntegratorSite   database.IntegratorSite
}

// process builds the vendor client. The site carries the clientId the vendor
// issued and the location the facility maps to. j tags its requests.
func (v Vendor) process(j logger.Journey) (Process, error) {
	cfg, site := v.IntegratorConfig, v.IntegratorSite
	j.Party = cfg.Name.String
	switch cfg.IntegratorName.String {
	case "tng":
		return tng.Config{IntegratorConfig: cfg, PlazaId: site.VendorLocationID.String, ClientId: site.ClientID.String, Journey: j}, nil
	case "setel":
		return setel.Config{IntegratorConfig: cfg, LocationId: site.VendorLocationID.String, ApiKey: site.ApiKey.String, ApiSecret: site.ApiSecret.String, Journey: j}, nil
	default:
		return nil, fmt.Errorf("integrator %v not found", cfg.IntegratorName.String)
	}
}

func VerifyVehicle(v Vendor, j logger.Journey, plateNumber, lane string) (string, error) {
	if plateNumber == "" {
		return "", errors.New("empty plate number")
	}
	p, err := v.process(j)
	if err != nil {
		return "", err
	}
	return p.VerifyVehicle(plateNumber, lane)
}

// CancelEntry voids the vendor's entry session. reason says why, for the
// journey.
func CancelEntry(v Vendor, j logger.Journey, vendorReferenceId, reason string) {
	j.Party = v.IntegratorConfig.Name.String
	fields := map[string]any{"reason": reason, "sessionId": vendorReferenceId}
	p, err := v.process(j)
	if err == nil {
		err = p.CancelEntry(vendorReferenceId)
	}
	if vendorReferenceId == "" {
		fields["result"] = "no session to cancel"
	}
	if err != nil {
		fields["error"] = err.Error()
		j.Step("error", "cancel_entry", fields)
		return
	}
	j.Step("info", "cancel_entry", fields)
}

type TransactionArg struct {
	BusinessTransactionId string
	Vendor                Vendor
	Facility              string
	LPN                   string
	EntryLane             string
	ExitLane              string
	EntryAt               time.Time
	Amount                float64
}

func PerformTransaction(arg TransactionArg) error {
	logger.LogData("info", "PerformTransaction", map[string]interface{}{"plateNumber": arg.LPN})
	if arg.LPN == "" {
		return errors.New("empty plate number")
	}
	integratorProcess, err := arg.Vendor.process(logger.Journey{BTID: arg.BusinessTransactionId, LPN: arg.LPN})
	if err != nil {
		return err
	}
	// Only vendors that issue their own id (Setel) have one; others get "".
	vendorReferenceId, _ := database.New(database.D()).GetOATransactionVendorReferenceId(context.Background(), arg.BusinessTransactionId)
	data, taxData, customStatus, txnErr := integratorProcess.PerformTransaction(vendorReferenceId.String, arg.Facility, arg.LPN, arg.EntryLane, arg.ExitLane, arg.EntryAt, arg.Amount)
	status := "success"
	if customStatus != nil {
		status = *customStatus
	}
	errorMessage := ""
	if txnErr != nil {
		status = "fail"
		errorMessage = txnErr.Error()
	}
	jsonStr, err := json.Marshal(data)
	taxJsonStr, err := json.Marshal(taxData)

	_, err = database.New(database.D()).CreateIntegratorTransaction(context.Background(), database.CreateIntegratorTransactionParams{
		Lpn:                   sql.NullString{String: arg.LPN, Valid: true},
		BusinessTransactionID: uuid.MustParse(arg.BusinessTransactionId),
		Extra:                 pqtype.NullRawMessage{Valid: err == nil, RawMessage: jsonStr},
		TaxData:               pqtype.NullRawMessage{Valid: err == nil, RawMessage: taxJsonStr},
		ID:                    arg.Vendor.IntegratorConfig.ID,
		Error:                 sql.NullString{String: errorMessage, Valid: txnErr != nil},
		Amount:                sql.NullString{String: fmt.Sprintf("%v", arg.Amount), Valid: true},
		Status:                sql.NullString{String: status, Valid: true},
	})

	return txnErr
}
