package utils

import (
	"crypto/tls"
	"net/http"
	"time"
)

// Timeout caps every vendor and S&B call. A shorter context deadline on the
// request (TNG and Setel use 5s) still wins.
var GlobalInsecureHttpClient = &http.Client{
	Timeout: 10 * time.Second,
	Transport: &LoggingRoundTripper{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				InsecureSkipVerify: true,
			},
			MaxIdleConns:        200,
			MaxIdleConnsPerHost: 50,
			MaxConnsPerHost:     100,
			IdleConnTimeout:     90 * time.Second,
		},
	},
}
