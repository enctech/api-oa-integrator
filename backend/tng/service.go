package tng

import (
	"api-oa-integrator/database"
	"api-oa-integrator/logger"
	"api-oa-integrator/utils"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/viper"
)

type Config struct {
	database.IntegratorConfig
	PlazaId  string
	ClientId string         // overrides c.ClientID.String when set from plaza mapping
	Journey  logger.Journey // tags this vendor's requests in the logs
}

const statusCodeSuccess = "000"
const statusCodeDuplicateTransaction = "998"
const timeOut = time.Second * 5
const transactionTimeOut = time.Second * 3
const voidDelayDuration = time.Second * 5

// errNoResponse marks a request that never got a reply, so a charge may or
// may not have gone through.
var errNoResponse = errors.New("tng error: no response")

// call signs a falcon request for function and POSTs it to path. It returns
// the response code, the response body and the HTTP status.
func (c Config) call(function, path string, body map[string]any, timeout time.Duration) (string, map[string]any, int, error) {
	var extra map[string]string
	_ = json.Unmarshal(c.Extra.RawMessage, &extra)
	signer, err := NewSigner(extra["sshKey"])
	if err != nil {
		return "", nil, 0, fmt.Errorf("tng error: %w", err)
	}

	reqBody := map[string]any{
		"header": map[string]any{
			"requestId": uuid.New().String(),
			"timestamp": time.Now().Local().Format(time.RFC3339),
			"clientId":  c.ClientId,
			"function":  function,
			"version":   viper.GetString("app.version"),
		},
		"body": body,
	}
	original, err := json.Marshal(reqBody)
	if err != nil {
		return "", nil, 0, fmt.Errorf("tng error: %w", err)
	}
	signature, err := signer.Sign(string(original))
	if err != nil {
		return "", nil, 0, fmt.Errorf("tng error: %w", err)
	}
	jsonData, err := json.Marshal(map[string]any{"request": reqBody, "signature": signature})
	if err != nil {
		return "", nil, 0, fmt.Errorf("tng error: %w", err)
	}

	ctx, cancel := context.WithTimeout(c.Journey.Ctx(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Url.String+path, bytes.NewReader(jsonData))
	if err != nil {
		return "", nil, 0, fmt.Errorf("tng error: %w", err)
	}
	resp, err := utils.GlobalInsecureHttpClient.Do(req)
	if err != nil {
		return "", nil, 0, fmt.Errorf("%w: %v", errNoResponse, err)
	}
	defer resp.Body.Close()

	var data map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return "", nil, resp.StatusCode, fmt.Errorf("tng error: %w", err)
	}
	code, respBody, err := responseCode(data)
	return code, respBody, resp.StatusCode, err
}

func extendInfo(plateNumber string) string {
	b, _ := json.Marshal(map[string]any{
		"vehiclePlateNo": plateNumber,
		"vehicleType":    "Motorcar",
	})
	return string(b)
}

func (c Config) VerifyVehicle(plateNumber, entryLane string) (string, error) {
	// Logged on call, so the journey shows when verification started,
	// before any signing.
	logger.LogData("info", "VerifyVehicle", c.Journey.Tag("verify_start", map[string]any{"plateNumber": plateNumber, "vendor": "tng"}))
	if plateNumber == "" {
		return "", errors.New("tng error: empty plate number")
	}
	code, body, status, err := c.call("falcon.device.status", "/falcon/device/status", map[string]any{
		"deviceInfo": map[string]any{
			"deviceType": deviceTypeLPR,
			"deviceNo":   plateNumber,
		},
		"entryTimestamp": time.Now().Local().Format(time.RFC3339),
		"entrySPId":      c.SpID.String,
		"entryPlazaId":   c.PlazaId,
		"entryLaneId":    entryLane,
		"extendInfo":     extendInfo(plateNumber),
	}, timeOut)
	if err != nil {
		return "", err
	}
	if code != statusCodeSuccess {
		return "", fmt.Errorf("tng error: fail to verify vehicle %v", body)
	}
	if status != http.StatusOK {
		return "", errors.New("tng error: invalid response status")
	}
	return "", nil
}

type TransactionArg struct {
	LPN       string
	EntryLane string
	ExitLane  string
	Amount    float64
	EntryTime time.Time
}

func (c Config) VoidTransaction(plateNumber, transactionId, reason string) error {
	logger.LogData("info", "VoidTransaction", map[string]interface{}{"plateNumber": plateNumber, "vendor": "tng"})
	code, body, status, err := c.call("falcon.parking.cancel.transaction.order", "/falcon/parking/cancel/transaction-order", map[string]any{
		"deviceInfo": map[string]any{
			"deviceType": deviceTypeLPR,
			"deviceNo":   plateNumber,
		},
		"serialNum":         transactionId,
		"cancelRequestTime": time.Now().Local().Format(time.RFC3339),
		"extendInfo":        nil,
	}, timeOut)
	if status != 0 && status != http.StatusOK {
		return errors.New("tng error: invalid response status")
	}
	if err != nil {
		return err
	}
	if code != statusCodeSuccess && code != statusCodeDuplicateTransaction {
		return fmt.Errorf("tng error: fail to void transaction %v", body)
	}
	return nil
}

func (c Config) PerformTransaction(vendorReferenceId, locationId, plateNumber, entryLane, exitLane string, entryAt time.Time, amount float64) (map[string]any, map[string]any, *string, error) {
	if plateNumber == "" {
		return nil, nil, nil, errors.New("tng error: empty plate number")
	}

	tax := c.calculateTax(amount)
	taxData := map[string]any{
		"surcharge":       tax.surcharge,
		"surchargeAmt":    tax.surchargeAmt,
		"surchargeTaxAmt": tax.surchargeTaxAmt,
		"parkingAmt":      tax.parkingAmt,
		"parkingTaxAmt":   tax.parkingTaxAmt,
	}
	now := time.Now()
	serialNum := fmt.Sprintf("3%v%v%v%v00", c.SpID.String, c.PlazaId, exitLane, now.Format("20060102150405"))
	body := map[string]any{
		"deviceInfo": map[string]any{
			"deviceType": deviceTypeLPR,
			"deviceNo":   plateNumber,
		},
		"serialNum":       serialNum,
		"transactionType": "C",                                         //Complete (Closed System – populate the Entry and Exit information)
		"entryTimestamp":  entryAt.In(time.Local).Format(time.RFC3339), // same form as exitTimestamp
		"entrySPId":       c.SpID.String,
		"entryPlazaId":    c.PlazaId,
		"entryLaneId":     entryLane,
		"appSector":       appSectorParking,
		"exitTimestamp":   now.Format(time.RFC3339),
		"exitSPId":        c.SpID.String,
		"exitPlazaId":     c.PlazaId,
		"exitLaneId":      exitLane,
		"vehicleClass":    vehicleClassPrivate,
		"tranAmt":         amount,
		"extendInfo":      extendInfo(plateNumber),
	}
	maps.Copy(body, taxData)

	code, _, _, err := c.call("falcon.parking.transaction", "/falcon/parking/transaction", body, transactionTimeOut)
	if errors.Is(err, errNoResponse) {
		// The charge may have landed without a reply, so void it.
		time.Sleep(voidDelayDuration)
		if err := c.VoidTransaction(plateNumber, serialNum, ""); err != nil {
			return body, taxData, nil, fmt.Errorf("fail to void transaction %v", err)
		}
		return body, taxData, nil, err
	}
	if err != nil {
		return body, taxData, nil, err
	}
	switch code {
	case statusCodeSuccess:
		return body, taxData, nil, nil
	case statusCodeDuplicateTransaction:
		status := "duplicate"
		return body, taxData, &status, nil
	default:
		return body, taxData, nil, fmt.Errorf("response code is not %v or %v", statusCodeSuccess, statusCodeDuplicateTransaction)
	}
}

type TaxCalculation struct {
	surcharge       float64
	surchargeAmt    float64
	surchargeTaxAmt float64
	parkingAmt      float64
	parkingTaxAmt   float64
}

func (c Config) calculateTax(txn float64) TaxCalculation {
	tax, _ := strconv.ParseFloat(c.TaxRate.String, 64)
	surcharge, _ := strconv.ParseFloat(c.Surcharge.String, 64)
	if c.SurchangeType.SurchargeType == database.SurchargeTypeExact {
		return calculateExactSurchargeAmount(txn, tax, surcharge)
	}

	return calculatePercentSurchargeAmount(txn, tax, surcharge)
}
func (c Config) CancelEntry(vendorReferenceId string) error {
	return nil
}

func calculateExactSurchargeAmount(txnAmt, tax, surcharge float64) TaxCalculation {
	surcF := surcharge
	taxPerc := (tax / 100) * 100
	surchargeAmt := surcF * (100 / (100 + taxPerc))
	surchargeTaxAmt := surcF * (tax / (100 + taxPerc))
	parkingAmt := (txnAmt - surcF) * (100 / (100 + taxPerc))
	parkingTaxAmt := (txnAmt - surcF) * (tax / (100 + taxPerc))
	return TaxCalculation{
		surcharge:       utils.RoundMoney(surcF),
		surchargeAmt:    utils.RoundMoney(surchargeAmt),
		surchargeTaxAmt: utils.RoundMoney(surchargeTaxAmt),
		parkingAmt:      utils.RoundMoney(parkingAmt),
		parkingTaxAmt:   utils.RoundMoney(parkingTaxAmt),
	}
}

// Formula:
//
//	surcharge=(TranAmt-(TranAmt*(Surc%/(100+Tax%))))*(Tax%/(100+Tax%))
//
//	surchargeAmt=(TranAmt*(Surc%/(100+Tax%)))*(100/(100+Tax%))
//
//	surchargeTaxAmt=(TranAmt*(Surc%/(100+Tax%)))*(Surc%/(100+Tax%))
//
//	parkingAmt=(TranAmt-(TranAmt*(Surc%/(100+Tax%))))*(100/(100+Tax%))
//
//	parkingTaxAmt=(TranAmt-(TranAmt*(Surc%/(100+Tax%))))*(Tax%/(100+Tax%))
func calculatePercentSurchargeAmount(txnAmt, tax, surc float64) TaxCalculation {
	_surcharge := utils.RoundMoney((txnAmt - (txnAmt * (surc / (100 + tax)))) * (tax / (100 + tax)))

	surchargeAmt := utils.RoundMoney((txnAmt * (surc / (100 + tax))) * (100 / (100 + tax)))

	surchargeTaxAmt := utils.RoundMoney((txnAmt * (surc / (100 + tax))) * (surc / (100 + tax)))

	parkingAmt := utils.RoundMoney((txnAmt - (txnAmt * (surc / (100 + tax)))) * (100 / (100 + tax)))

	parkingTaxAmt := utils.RoundMoney((txnAmt - (txnAmt * (surc / (100 + tax)))) * (tax / (100 + tax)))
	return TaxCalculation{
		surcharge:       _surcharge,
		surchargeAmt:    surchargeAmt,
		surchargeTaxAmt: surchargeTaxAmt,
		parkingAmt:      parkingAmt,
		parkingTaxAmt:   parkingTaxAmt,
	}
}

// responseCode reads response.body.responseInfo.responseCode. A reply
// without it, such as a gateway error page, is an error instead of a panic
// that takes the whole service down.
func responseCode(data map[string]any) (string, map[string]any, error) {
	response, _ := data["response"].(map[string]any)
	body, _ := response["body"].(map[string]any)
	info, _ := body["responseInfo"].(map[string]any)
	code, ok := info["responseCode"].(string)
	if !ok {
		return "", body, fmt.Errorf("tng error: unexpected response %v", data)
	}
	return code, body, nil
}
