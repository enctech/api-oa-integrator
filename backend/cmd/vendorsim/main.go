// vendorsim simulates the TNG and Setel parking APIs this service calls, each
// on its own port. Both run at once so entry can race them: set the integrator
// config url of tng to http://<host>:9091 and setel to http://<host>:9092.
// Pass an empty listen address to leave a vendor off.
//
//	go run ./cmd/vendorsim -tng-delay 2s -setel-reject WXY1234
//
// Signatures and api keys are not checked. Values the flow does not read are
// random.
//
// GET/POST /_sim/config on either port reads or changes the conditions below
// while running; sbsim -ui edits them from its page. GET /_sim/log?after=N
// lists the vendor requests received since entry N, which the page shows.
//
// With -setel-upstream, a third port (-setel-proxy-listen, :9093) forwards
// every request to that real Setel API instead of answering itself. The Setel
// delay and down conditions still apply and the requests appear in the log,
// so a staging config can point at the proxy to be watched from the sbsim
// page. Rejects and failed charges are not simulated there.
package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"flag"
	"io"
	"log"
	"math/big"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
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

	setelUpstream    = flag.String("setel-upstream", "", "real Setel API base URL to forward to, e.g. https://api-staging.setel.com/b2c/api")
	setelProxyListen = flag.String("setel-proxy-listen", ":9093", "listen address of the -setel-upstream proxy")
)

var (
	mu       sync.Mutex
	sessions = map[string]map[string]any{} // Setel sessionId -> session

	// Set from -fail-charge at start, then per vendor through /_sim/config.
	// *failCharge stays checked too so tests can flip both at once.
	tngFailCharge, setelFailCharge bool
	tngDown, setelDown             bool // every request answers 503
)

// simConfig is the /_sim/config body.
type simConfig struct {
	TngDelayMs      int64  `json:"tngDelayMs"`
	SetelDelayMs    int64  `json:"setelDelayMs"`
	TngReject       string `json:"tngReject"`
	SetelReject     string `json:"setelReject"`
	TngFailCharge   bool   `json:"tngFailCharge"`
	SetelFailCharge bool   `json:"setelFailCharge"`
	TngDown         bool   `json:"tngDown"`
	SetelDown       bool   `json:"setelDown"`
}

func current() simConfig {
	mu.Lock()
	defer mu.Unlock()
	return simConfig{
		TngDelayMs: tngDelay.Milliseconds(), SetelDelayMs: setelDelay.Milliseconds(),
		TngReject: *tngReject, SetelReject: *setelReject,
		TngFailCharge: *failCharge || tngFailCharge, SetelFailCharge: *failCharge || setelFailCharge,
		TngDown: tngDown, SetelDown: setelDown,
	}
}

// simConfigRoute serves /_sim/config. CORS is open: it is a local simulator.
func simConfigRoute(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
	switch r.Method {
	case http.MethodOptions:
		return
	case http.MethodPost:
		var c simConfig
		if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"message": err.Error()})
			return
		}
		mu.Lock()
		*tngDelay = time.Duration(c.TngDelayMs) * time.Millisecond
		*setelDelay = time.Duration(c.SetelDelayMs) * time.Millisecond
		*tngReject, *setelReject = c.TngReject, c.SetelReject
		*failCharge, tngFailCharge, setelFailCharge = false, c.TngFailCharge, c.SetelFailCharge
		tngDown, setelDown = c.TngDown, c.SetelDown
		mu.Unlock()
		log.Printf("conditions %+v", c)
	}
	writeJSON(w, http.StatusOK, current())
}

func main() {
	flag.Parse()
	tngFailCharge, setelFailCharge = *failCharge, *failCharge

	errs := make(chan error)
	serve := func(name, addr string, h http.HandlerFunc) {
		if addr == "" {
			return
		}
		log.Printf("%s on %s", name, addr)
		go func() { errs <- http.ListenAndServe(addr, h) }()
	}
	serve("tng", *tngListen, record("tng", tngRoute))
	serve("setel", *setelListen, record("setel", setelRoute))
	if *setelUpstream != "" {
		u, err := url.Parse(*setelUpstream)
		if err != nil {
			log.Fatal(err)
		}
		serve("setel proxy to "+u.String(), *setelProxyListen, record("setel", setelProxy(u)))
	}
	log.Fatal(<-errs)
}

// setelProxy forwards to the real Setel API at upstream, after the Setel delay
// and down conditions.
func setelProxy(upstream *url.URL) http.HandlerFunc {
	p := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(upstream)
		// Let the proxy's transport ask for gzip and unpack it, so the log
		// holds plain bodies.
		r.Out.Header.Del("Accept-Encoding")
	}}
	return func(w http.ResponseWriter, r *http.Request) {
		if simRoute(w, r) {
			return
		}
		c := current()
		time.Sleep(time.Duration(c.SetelDelayMs) * time.Millisecond)
		log.Printf("setel %s %s -> %s", r.Method, r.URL.Path, upstream.Host)
		if c.SetelDown {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"message": "Service unavailable"})
			return
		}
		p.ServeHTTP(w, r)
	}
}

// Routes match by hand: the module targets go1.21, before ServeMux took
// methods and path wildcards.

func tngRoute(w http.ResponseWriter, r *http.Request) {
	if simRoute(w, r) {
		return
	}
	c := current()
	time.Sleep(time.Duration(c.TngDelayMs) * time.Millisecond)
	log.Printf("tng   %s %s", r.Method, r.URL.Path)
	switch {
	case c.TngDown:
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"message": "Service unavailable"})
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
	if simRoute(w, r) {
		return
	}
	c := current()
	time.Sleep(time.Duration(c.SetelDelayMs) * time.Millisecond)
	log.Printf("setel %s %s", r.Method, r.URL.Path)
	if c.SetelDown {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"message": "Service unavailable"})
		return
	}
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

// simRoute serves the /_sim/ control paths and reports whether it did.
func simRoute(w http.ResponseWriter, r *http.Request) bool {
	switch r.URL.Path {
	case "/_sim/config":
		simConfigRoute(w, r)
	case "/_sim/log":
		w.Header().Set("Access-Control-Allow-Origin", "*")
		after, _ := strconv.Atoi(r.URL.Query().Get("after"))
		writeJSON(w, http.StatusOK, callsAfter(after))
	default:
		return false
	}
	return true
}

// ---- request log ----

// call is one vendor request as the backend sent it and what it got back.
type call struct {
	Seq      int    `json:"seq"`
	Vendor   string `json:"vendor"`
	Method   string `json:"method"`
	Path     string `json:"path"`
	Request  string `json:"request"`
	Status   int    `json:"status"`
	Response string `json:"response"`
	Ms       int64  `json:"ms"`
	At       int64  `json:"at"` // unix ms the request arrived
}

const maxCalls = 200

var (
	callsMu sync.Mutex
	calls   []call
	lastSeq int
)

func callsAfter(after int) []call {
	callsMu.Lock()
	defer callsMu.Unlock()
	out := []call{}
	for _, c := range calls {
		if c.Seq > after {
			out = append(out, c)
		}
	}
	return out
}

type recorder struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
}

func (r *recorder) WriteHeader(code int) { r.status = code; r.ResponseWriter.WriteHeader(code) }
func (r *recorder) Write(b []byte) (int, error) {
	r.body.Write(b)
	return r.ResponseWriter.Write(b)
}

// record keeps the last maxCalls vendor requests for /_sim/log. Headers are
// left out: the Setel ones carry the site's api key and secret.
func record(vendor string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/_sim/") {
			h(w, r)
			return
		}
		req, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(req))
		rec := &recorder{ResponseWriter: w, status: http.StatusOK}
		start := time.Now()
		h(rec, r)
		callsMu.Lock()
		lastSeq++
		calls = append(calls, call{
			Seq: lastSeq, Vendor: vendor, Method: r.Method, Path: r.URL.RequestURI(),
			Request: string(req), Status: rec.status, Response: rec.body.String(),
			Ms: time.Since(start).Milliseconds(), At: start.UnixMilli(),
		})
		if len(calls) > maxCalls {
			calls = calls[len(calls)-maxCalls:]
		}
		callsMu.Unlock()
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
	if rejected(current().TngReject, plate) {
		log.Printf("   tng reject %s", plate)
		tngReply(w, req, "010", "Vehicle not registered")
		return
	}
	tngReply(w, req, "000", "Success")
}

func tngTransaction(w http.ResponseWriter, r *http.Request) {
	var req tngRequest
	_ = json.NewDecoder(r.Body).Decode(&req)
	if current().TngFailCharge {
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
	if rejected(current().SetelReject, req.PlateNumber) {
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
	if current().SetelFailCharge {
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
