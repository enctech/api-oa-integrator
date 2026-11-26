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

func getConfigFromIntegratorBasedOnIntegrator(client, locationId string) (Process, database.IntegratorConfig, error) {
	cfg, err := database.New(database.D()).GetIntegratorConfigByName(context.Background(), sql.NullString{String: client, Valid: true})
	if err != nil {
		return nil, database.IntegratorConfig{}, err
	}
	// The facility decides which of the config's sites applies, and the site
	// carries the clientId the vendor issued and the location it maps to.
	// Facilities are unique per config, so at most one site can match.
	site, err := database.New(database.D()).GetSiteByConfigAndFacility(context.Background(), database.GetSiteByConfigAndFacilityParams{
		IntegratorConfigID: cfg.ID,
		Facility:           locationId,
	})
	if err != nil {
		return nil, database.IntegratorConfig{}, fmt.Errorf("no site for locationId %v: %w", locationId, err)
	}

	switch cfg.IntegratorName.String {
	case "tng":
		return tng.Config{IntegratorConfig: cfg, PlazaId: site.VendorLocationID.String, ClientId: site.ClientID.String}, cfg, nil
	case "setel":
		return setel.Config{IntegratorConfig: cfg, LocationId: site.VendorLocationID.String, ApiKey: site.ApiKey.String, ApiSecret: site.ApiSecret.String}, cfg, nil
	default:
		return nil, database.IntegratorConfig{}, errors.New(fmt.Sprintf("integrator %v not found", cfg.IntegratorName.String))
	}
}

func VerifyVehicle(client, locationId, plateNumber, lane string) (string, error) {
	if plateNumber == "" {
		return "", errors.New("empty plate number")
	}
	integratorConfig, _, err := getConfigFromIntegratorBasedOnIntegrator(client, locationId)
	if err != nil {
		return "", err
	}
	return integratorConfig.VerifyVehicle(plateNumber, lane)
}

func CancelEntry(vendorReferenceId, client, locationId string) {
	integratorConfig, _, _ := getConfigFromIntegratorBasedOnIntegrator(client, locationId)
	if integratorConfig != nil {
		_ = integratorConfig.CancelEntry(vendorReferenceId)
	}
}

type TransactionArg struct {
	BusinessTransactionId string
	Client                string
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
	integratorProcess, integratorConfig, err := getConfigFromIntegratorBasedOnIntegrator(arg.Client, arg.Facility)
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
		ID:                    integratorConfig.ID,
		Error:                 sql.NullString{String: errorMessage, Valid: txnErr != nil},
		Amount:                sql.NullString{String: fmt.Sprintf("%v", arg.Amount), Valid: true},
		Status:                sql.NullString{String: status, Valid: true},
	})

	return txnErr
}
