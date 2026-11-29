package utils

import (
	"api-oa-integrator/logger"
	"bytes"
	"fmt"
	"io"
	"net/http"
	"time"
)

type LoggingRoundTripper struct {
	Transport http.RoundTripper
}

func (lrt *LoggingRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	// Capture the request body
	reqInfo := map[string]interface{}{
		"method": req.Method,
		"url":    req.URL.String(),
	}
	var requestBody bytes.Buffer
	if req.Body != nil {
		_, _ = io.Copy(&requestBody, req.Body)
		req.Body = io.NopCloser(bytes.NewReader(requestBody.Bytes()))
		reqInfo["body"] = requestBody.String()
	}

	logger.LogData("info", fmt.Sprintf("HTTP Request %v", req.URL.String()), reqInfo)

	// Perform the actual HTTP request
	start := time.Now()
	resp, err := lrt.Transport.RoundTrip(req)
	resInfo := map[string]interface{}{
		"method":     req.Method,
		"url":        req.URL.String(),
		"durationMs": time.Since(start).Milliseconds(),
		"startedAt":  start.UTC().Format(time.RFC3339Nano),
	}
	// The response line carries the request too, so only it joins the journey.
	if j, ok := logger.JourneyFrom(req.Context()); ok {
		resInfo = j.Tag("http", resInfo)
	}
	if req.Body != nil {
		resInfo["request-body"] = requestBody.String()
	}
	if err != nil {
		resInfo["error"] = err.Error()
		logger.LogData("info", "HTTP Response", resInfo)
		return nil, err
	}

	resInfo["status"] = resp.Status

	// Capture the response body
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		resInfo["error"] = err.Error()
		logger.LogData("info", fmt.Sprintf("HTTP Response error %v", req.URL.String()), resInfo)
		return nil, err
	}
	if resp.Body != nil {
		resInfo["response-body"] = string(responseBody)
	}

	logger.LogData("info", fmt.Sprintf("HTTP Response %v", req.URL.String()), resInfo)

	// Create a new response object with the same status, headers, and body
	newResponse := &http.Response{
		Status:        resp.Status,
		StatusCode:    resp.StatusCode,
		Header:        resp.Header,
		Body:          io.NopCloser(bytes.NewReader(responseBody)),
		ContentLength: int64(len(responseBody)),
	}

	return newResponse, nil
}
