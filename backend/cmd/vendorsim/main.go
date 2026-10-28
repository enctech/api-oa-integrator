// vendorsim simulates the TNG and Setel parking APIs this service calls, each
// on its own port. Both run at once so entry can race them: set the integrator
// config url of tng to http://<host>:9091 and setel to http://<host>:9092.
// Pass an empty listen address to leave a vendor off.
//
//	go run ./cmd/vendorsim -tng-delay 2s -setel-reject WXY1234
//
// Signatures and api keys are not checked. Values the flow does not read are
// random.
package main

import (
	"crypto/rand"
	"encoding/json"
	"flag"
	"log"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"
)

var (
	tngListen   = flag.String("tng-listen", ":9091", "TNG listen address, empty to disable")
	setelListen = flag.String("setel-listen", ":9092", "Setel listen address, empty to disable")
	tngDelay    = flag.Duration("tng-delay", 0, "latency added to every TNG response")
	setelDelay  = flag.Duration("setel-delay", 0, "latency added to every Setel response")
	tngReject   = flag.String("tng-reject", "", "comma separated plates TNG rejects on verify, * for all")
	setelReject = flag.String("setel-reject", "", "comma separated plates Setel rejects on create session, * for all")
	failCharge  = flag.Bool("fail-charge", false, "TNG transaction and Setel charge fail")
)

var (
	mu       sync.Mutex
	sessions = map[string]map[string]any{} // Setel sessionId -> session
)

func main() {
	flag.Parse()

	errs := make(chan error)
	serve := func(name, addr string, h http.HandlerFunc) {
		if addr == "" {
			return
		}
		log.Printf("%s on %s", name, addr)
		go func() { errs <- http.ListenAndServe(addr, h) }()
	}
	serve("tng", *tngListen, tngRoute)
	serve("setel", *setelListen, setelRoute)
	log.Fatal(<-errs)
}

// Routes match by hand: the module targets go1.21, before ServeMux took
// methods and path wildcards.

func tngRoute(w http.ResponseWriter, r *http.Request) {
	time.Sleep(*tngDelay)
	log.Printf("tng   %s %s", r.Method, r.URL.Path)
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/falcon/device/status":
		tngVerify(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/falcon/parking/transaction":
		tngTransaction(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/falcon/parking/cancel/transaction-order":
		tngCancel(w, r)
	default:
		writeJSON(w, http.StatusNotFound, map[string]any{"message": "no route"})
	}
}

// setelRoute serves /parking/sessions[/{id}[/close|/charge]].
func setelRoute(w http.ResponseWriter, r *http.Request) {
	time.Sleep(*setelDelay)
	log.Printf("setel %s %s", r.Method, r.URL.Path)
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) < 2 || parts[0] != "parking" || parts[1] != "sessions" {
		writeJSON(w, http.StatusNotFound, map[string]any{"message": "no route"})
		return
	}
	switch {
	case r.Method == http.MethodPost && len(parts) == 2:
		setelCreate(w, r)
	case r.Method == http.MethodPut && len(parts) == 4 && parts[3] == "close":
		setelClose(w, parts[2])
	case r.Method == http.MethodPut && len(parts) == 4 && parts[3] == "charge":
		setelCharge(w, parts[2])
	case r.Method == http.MethodPut && len(parts) == 3:
		setelVoid(w, r, parts[2])
	default:
		writeJSON(w, http.StatusNotFound, map[string]any{"message": "no route"})
	}
}

// ---- TNG ----

type tngRequest struct {
	Request struct {
		Header map[string]any `json:"header"`
		Body   struct {
			DeviceInfo struct {
				DeviceNo string `json:"deviceNo"`
			} `json:"deviceInfo"`
			SerialNum string `json:"serialNum"`
		} `json:"body"`
	} `json:"request"`
}

func tngVerify(w http.ResponseWriter, r *http.Request) {
	var req tngRequest
	_ = json.NewDecoder(r.Body).Decode(&req)
	plate := req.Request.Body.DeviceInfo.DeviceNo
	if rejected(*tngReject, plate) {
		log.Printf("   tng reject %s", plate)
		tngReply(w, req, "010", "Vehicle not registered")
		return
	}
	tngReply(w, req, "000", "Success")
}

func tngTransaction(w http.ResponseWriter, r *http.Request) {
	var req tngRequest
	_ = json.NewDecoder(r.Body).Decode(&req)
	if *failCharge {
		tngReply(w, req, "051", "Insufficient balance")
		return
	}
	tngReply(w, req, "000", "Success")
}

func tngCancel(w http.ResponseWriter, r *http.Request) {
	var req tngRequest
	_ = json.NewDecoder(r.Body).Decode(&req)
	tngReply(w, req, "000", "Success")
}

func tngReply(w http.ResponseWriter, req tngRequest, code, message string) {
	header := req.Request.Header
	if header == nil {
		header = map[string]any{}
	}
	header["responseTime"] = time.Now().Format(time.RFC3339)
	writeJSON(w, http.StatusOK, map[string]any{
		"response": map[string]any{
			"header": header,
			"body": map[string]any{
				"responseInfo": map[string]any{
					"responseCode":    code,
					"responseMessage": message,
				},
				"serialNum":     req.Request.Body.SerialNum,
				"transactionId": randomString(20, digits),
			},
		},
		"signature": randomString(344, base64Chars),
	})
}

// ---- Setel ----

func setelCreate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PlateNumber  string `json:"plateNumber"`
		EntryLane    string `json:"entryLane"`
		LocationCode string `json:"locationCode"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if rejected(*setelReject, req.PlateNumber) {
		log.Printf("   setel reject %s", req.PlateNumber)
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"message": "Vehicle not registered"})
		return
	}
	id := randomString(26, ulidChars)
	mu.Lock()
	sessions[id] = map[string]any{
		"id":           id,
		"checkinAt":    time.Now().UTC().Format(time.RFC3339Nano),
		"entryLane":    req.EntryLane,
		"locationId":   randomString(26, ulidChars),
		"locationName": "Simulated Location",
		"merchantId":   randomString(24, hexChars),
		"plateNumber":  req.PlateNumber,
		"profileId":    randomString(24, hexChars),
		"status":       "ACTIVE",
		"locationCode": req.LocationCode,
	}
	mu.Unlock()
	writeJSON(w, http.StatusCreated, map[string]any{
		"sessionId":    id,
		"locationCode": req.LocationCode,
		"metadata":     map[string]any{"responseTimestamp": now()},
	})
}

func setelClose(w http.ResponseWriter, id string) {
	s, ok := session(w, id)
	if !ok {
		return
	}
	mu.Lock()
	s["status"] = "CLOSED"
	mu.Unlock()
	writeJSON(w, http.StatusOK, setelMeta(s, nil))
}

func setelCharge(w http.ResponseWriter, id string) {
	s, ok := session(w, id)
	if !ok {
		return
	}
	if *failCharge {
		writeJSON(w, http.StatusPaymentRequired, map[string]any{"message": "Charge declined"})
		return
	}
	mu.Lock()
	s["status"] = "PAID"
	mu.Unlock()
	writeJSON(w, http.StatusOK, setelMeta(s, map[string]any{"approvalCode": randomString(19, digits)}))
}

func setelVoid(w http.ResponseWriter, r *http.Request, id string) {
	s, ok := session(w, id)
	if !ok {
		return
	}
	var req struct {
		Remarks string `json:"remarks"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	mu.Lock()
	s["status"] = "VOIDED"
	s["remarks"] = req.Remarks
	out := map[string]any{}
	for k, v := range s {
		if k != "locationCode" {
			out[k] = v
		}
	}
	mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"session": out})
}

func session(w http.ResponseWriter, id string) (map[string]any, bool) {
	mu.Lock()
	s := sessions[id]
	mu.Unlock()
	if s == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"message": "Session not found"})
		return nil, false
	}
	return s, true
}

func setelMeta(s map[string]any, extra map[string]any) map[string]any {
	meta := map[string]any{"requestTimestamp": now(), "responseTimestamp": now()}
	for k, v := range extra {
		meta[k] = v
	}
	return map[string]any{"sessionId": s["id"], "locationCode": s["locationCode"], "metadata": meta}
}

// ---- helpers ----

const (
	digits      = "0123456789"
	hexChars    = "0123456789abcdef"
	ulidChars   = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	base64Chars = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
)

func rejected(list, plate string) bool {
	for _, p := range strings.Split(list, ",") {
		if p = strings.TrimSpace(p); p == "*" || (p != "" && strings.EqualFold(p, plate)) {
			return true
		}
	}
	return false
}

func randomString(n int, chars string) string {
	b := make([]byte, n)
	for i := range b {
		k, _ := rand.Int(rand.Reader, big.NewInt(int64(len(chars))))
		b[i] = chars[k.Int64()]
	}
	return string(b)
}

func now() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000Z") }

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
