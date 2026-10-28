package setel

import (
	"api-oa-integrator/database"
	"api-oa-integrator/logger"
	"api-oa-integrator/utils"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Config reads apiKey and apiSecret from IntegratorConfig.Extra. Url is the
// API base, e.g. http://api-pre-prod.setel.com/b2c/api.
type Config struct {
	database.IntegratorConfig
	LocationId string
	ClientId   string
}

const timeOut = time.Second * 5

// Returns the session id Setel issues. It is saved as the vendor reference
// id and identifies the session in every later call.
func (c Config) VerifyVehicle(plateNumber, entryLane string) (string, error) {
	logger.LogData("info", "VerifyVehicle", map[string]interface{}{"plateNumber": plateNumber, "vendor": "setel"})
	if plateNumber == "" {
		return "", errors.New("setel error: empty plate number")
	}
	data, err := c.do(http.MethodPost, "/parking/sessions", map[string]any{
		"plateNumber":  plateNumber,
		"entryLane":    entryLane,
		"locationCode": c.LocationId,
	})
	if err != nil {
		return "", err
	}
	sessionId, _ := data["sessionId"].(string)
	if sessionId == "" {
		return "", fmt.Errorf("setel error: no sessionId in response %v", data)
	}
	return sessionId, nil
}

func (c Config) PerformTransaction(sessionId, locationId, plateNumber, entryLane, exitLane string, entryAt time.Time, amount float64) (map[string]any, map[string]any, *string, error) {
	if sessionId == "" {
		return nil, nil, nil, errors.New("setel error: no session id for this transaction")
	}
	logger.LogData("info", "PerformTransaction", map[string]interface{}{"plateNumber": plateNumber, "vendor": "setel"})
	data := map[string]any{}
	closeResp, err := c.do(http.MethodPut, fmt.Sprintf("/parking/sessions/%v/close", sessionId), map[string]any{
		"finalFees": amount,
		"exitLane":  exitLane,
	})
	data["close"] = closeResp
	if err != nil {
		return data, nil, nil, err
	}
	chargeResp, err := c.do(http.MethodPut, fmt.Sprintf("/parking/sessions/%v/charge", sessionId), nil)
	data["charge"] = chargeResp
	return data, nil, nil, err
}

func (c Config) VoidTransaction(plateNumber, transactionId, reason string) error {
	logger.LogData("info", "VoidTransaction", map[string]interface{}{"plateNumber": plateNumber, "vendor": "setel"})
	_, err := c.do(http.MethodPut, fmt.Sprintf("/parking/sessions/%v", transactionId), map[string]any{
		"remarks": reason,
	})
	return err
}

// sessionId is empty when this vendor never opened a session.
func (c Config) CancelEntry(sessionId string) error {
	if sessionId == "" {
		return nil
	}
	return c.VoidTransaction("", sessionId, "Session rejected")
}

// do sends body as JSON (none when nil) and returns the decoded response.
// Any non-2xx status is an error.
func (c Config) do(method, path string, body map[string]any) (map[string]any, error) {
	var extra map[string]string
	_ = json.Unmarshal(c.Extra.RawMessage, &extra)

	var reqBody io.Reader
	if body != nil {
		jsonData, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("setel error: %w", err)
		}
		reqBody = bytes.NewBuffer(jsonData)
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeOut)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, c.Url.String+path, reqBody)
	if err != nil {
		return nil, fmt.Errorf("setel error: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("accept", "application/json")
	req.Header.Set("x-api-key", extra["apiKey"])
	req.Header.Set("x-api-secret", extra["apiSecret"])

	resp, err := utils.GlobalInsecureHttpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("setel error: %w", err)
	}
	defer resp.Body.Close()

	var data map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&data)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return data, fmt.Errorf("setel error: %v %v status %v: %v", method, path, resp.StatusCode, data)
	}
	return data, nil
}
