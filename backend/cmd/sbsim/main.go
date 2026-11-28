// sbsim simulates an S&B parking system driving one vehicle through this
// service: it posts jobs to /oa/AuthorizationService3rdParty and listens for
// the finalmessage callbacks on /AuthorizationServiceSB. Point the snb_config
// endpoint for the facility/device at -listen before running.
//
//	go run ./cmd/sbsim -flow entry -device 101 -lpn WXY1234
//	go run ./cmd/sbsim -flow exit  -device 201 -lpn WXY1234 -btid <id> -amount 500
//	go run ./cmd/sbsim -flow both  -device 101 -exit-device 201 -lpn WXY1234
//	go run ./cmd/sbsim -ui      # page at http://localhost:9090/ui
package main

import (
	"bytes"
	"crypto/tls"
	_ "embed"
	"encoding/json"
	"encoding/xml"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	target     = flag.String("target", "http://localhost:1323/api", "base URL that the /oa group is mounted under")
	user       = flag.String("user", "914", "basic auth username")
	pass       = flag.String("pass", "914Online", "basic auth password")
	listen     = flag.String("listen", ":9090", "address for finalmessage callbacks")
	flow       = flag.String("flow", "both", "entry | exit | both")
	device     = flag.String("device", "", "entry device (or exit device when -flow exit)")
	exitDevice = flag.String("exit-device", "", "exit device for -flow both")
	lpn        = flag.String("lpn", "", "license plate")
	btid       = flag.String("btid", "", "business transaction id for -flow exit")
	amount     = flag.String("amount", "500", "PAYMENT amount in cents")
	jobStart   = flag.Int("job", int(time.Now().UnixMilli()%1000000000), "first jobId, increments per job")
	facility   = flag.String("facility", "9999", "OA facility; 9999 matches cmd/sim-seed.sql and is kept off any real facility")
	timeout    = flag.Duration("timeout", 30*time.Second, "wait for finalmessage before sending cancel")
	ui         = flag.Bool("ui", false, "serve a page at <listen>/ui that runs flows and animates each step")
)

//go:embed ui.html
var uiPage []byte

type finalMessage struct {
	BusinessTransaction *struct {
		ID string `xml:"id"`
	} `xml:"businessTransaction"`
	MediaDataList []struct{} `xml:"mediaDataList"`
	Raw           string     `xml:"-"` // body as received, shown on the ui page
}

// customer reports a finalMessageCustomer with content; the empty one has no children.
func (f finalMessage) customer() bool {
	return len(f.MediaDataList) > 0 || f.BusinessTransaction != nil
}

var (
	mu      sync.Mutex
	waiting = map[string]chan finalMessage{} // jobId -> callback
	jobId   int
	client  = &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
)

func main() {
	flag.Parse()
	jobId = *jobStart
	http.HandleFunc("/", callback)

	if *ui {
		if *device == "" {
			*device = "101"
		}
		if *exitDevice == "" {
			*exitDevice = "201"
		}
		http.HandleFunc("/ui", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(uiPage)
		})
		http.HandleFunc("/ui/run", runUI)
		log.Printf("ui on http://localhost%s/ui", *listen)
		log.Fatal(http.ListenAndServe(*listen, nil))
	}

	if *device == "" || *lpn == "" {
		log.Fatal("-device and -lpn are required")
	}
	if *flow == "exit" && *btid == "" {
		log.Fatal("-btid is required for -flow exit")
	}
	if *flow == "both" && *exitDevice == "" {
		log.Fatal("-exit-device is required for -flow both")
	}
	go func() { log.Fatal(http.ListenAndServe(*listen, nil)) }()

	exitDev := *exitDevice
	if *flow == "exit" {
		exitDev = *device
	}
	if !runFlow(*flow, *device, exitDev, *btid) {
		log.Fatal("flow aborted")
	}
	log.Print("flow done")
}

func runFlow(flow, entryDev, exitDev, id string) bool {
	var ok bool
	switch flow {
	case "entry":
		_, ok = entry(entryDev)
	case "entry-noleave": // vehicle identified but never drives in
		_, ok = step(entryDev, "ENTRY", "IDENTIFICATION", "")
	case "exit":
		ok = exit(exitDev, id)
	case "both":
		if id, ok = entry(entryDev); ok && id != "" {
			ok = exit(exitDev, id)
		}
	default:
		log.Printf("unknown flow %q", flow)
	}
	return ok
}

// emit hands a step event to the page while runUI is streaming one.
var (
	emitMu sync.Mutex
	emitFn func(map[string]any)
	busy   sync.Mutex // one flow at a time: lpn and amount are globals
)

func emit(e map[string]any) {
	emitMu.Lock()
	f := emitFn
	emitMu.Unlock()
	if f != nil {
		e["at"] = time.Now().UnixMilli() // the page orders vendorsim calls by it
		f(e)
	}
}

// runUI runs one flow and streams its step events as server-sent events.
func runUI(w http.ResponseWriter, r *http.Request) {
	if !busy.TryLock() {
		http.Error(w, "a flow is already running", http.StatusConflict)
		return
	}
	defer busy.Unlock()
	q := r.URL.Query()
	if *lpn = strings.TrimSpace(q.Get("lpn")); *lpn == "" {
		http.Error(w, "lpn is required", http.StatusBadRequest)
		return
	}
	if a := q.Get("amount"); a != "" {
		*amount = a
	}
	if f := strings.TrimSpace(q.Get("facility")); f != "" {
		*facility = f
	}
	flusher, _ := w.(http.Flusher)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")

	events := make(chan map[string]any, 16)
	emitMu.Lock()
	emitFn = func(e map[string]any) { events <- e }
	emitMu.Unlock()
	go func() {
		ok := runFlow(q.Get("flow"), *device, *exitDevice, q.Get("btid"))
		emit(map[string]any{"type": "done", "ok": ok})
		emitMu.Lock()
		emitFn = nil
		emitMu.Unlock()
		close(events)
	}()
	for e := range events {
		b, _ := json.Marshal(e)
		fmt.Fprintf(w, "data: %s\n\n", b)
		if flusher != nil {
			flusher.Flush()
		}
	}
}

// entry returns the btid when the vehicle was identified, "" when rejected.
func entry(dev string) (string, bool) {
	fm, ok := step(dev, "ENTRY", "IDENTIFICATION", "")
	if !ok {
		return "", false
	}
	if !fm.customer() {
		log.Print("entry: not identified")
		return "", true
	}
	id := fm.BusinessTransaction.ID
	log.Printf("entry: identified btid=%s", id)
	_, ok = step(dev, "ENTRY", "LEAVE_LOOP", id)
	return id, ok
}

func exit(dev, id string) bool {
	fm, ok := step(dev, "EXIT", "IDENTIFICATION", id)
	if !ok {
		return false
	}
	if fm.customer() {
		if fm, ok = step(dev, "EXIT", "PAYMENT", id); !ok {
			return false
		}
		if !fm.customer() {
			log.Print("exit: payment rejected")
			return true
		}
	}
	_, ok = step(dev, "EXIT", "LEAVE_LOOP", id)
	return ok
}

// step posts one job and blocks until its finalmessage arrives, or cancels
// the job after -timeout.
func step(dev, deviceType, jobType, id string) (finalMessage, bool) {
	mu.Lock()
	jobId++
	job := strconv.Itoa(jobId)
	ch := make(chan finalMessage, 1)
	waiting[job] = ch
	mu.Unlock()
	defer func() { mu.Lock(); delete(waiting, job); mu.Unlock() }()

	url := fmt.Sprintf("%s/oa/AuthorizationService3rdParty/%s/%s/%s", *target, *facility, dev, job)
	start := time.Now()
	log.Printf("-> %s %s job=%s", deviceType, jobType, job)
	ev := func(state string, kv ...any) {
		e := map[string]any{"type": "step", "phase": deviceType, "job": jobType, "state": state,
			"lpn": *lpn, "amount": *amount, "ms": time.Since(start).Milliseconds()}
		for i := 0; i+1 < len(kv); i += 2 {
			e[kv[i].(string)] = kv[i+1]
		}
		emit(e)
	}
	body := jobXML(dev, deviceType, jobType, job, id)
	ev("processing", "method", "POST", "url", url, "body", body)
	if err := put("POST", url, body); err != nil {
		log.Printf("   %v", err)
		ev("error", "detail", err.Error())
		return finalMessage{}, false
	}

	select {
	case fm := <-ch:
		kind := "empty"
		if fm.customer() {
			kind = "customer"
		}
		log.Printf("<- finalmessage %s after %v", kind, time.Since(start).Round(time.Millisecond))
		if fm.BusinessTransaction != nil {
			ev(kind, "btid", fm.BusinessTransaction.ID, "body", fm.Raw)
		} else {
			ev(kind, "body", fm.Raw)
		}
		return fm, true
	case <-time.After(*timeout):
		log.Printf("   no finalmessage in %v, cancelling job=%s", *timeout, job)
		body = `<?xml version="1.0" encoding="UTF-8"?><cancel><reason><cancelCode>TIMEOUT</cancelCode><reasonText>no final message</reasonText></reason></cancel>`
		ev("timeout", "detail", fmt.Sprintf("no final message in %v, job cancelled", *timeout),
			"method", "PUT", "url", url+"/cancel", "body", body)
		if err := put("PUT", url+"/cancel", body); err != nil {
			log.Printf("   %v", err)
		}
		return finalMessage{}, false
	}
}

func put(method, url, body string) error {
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/xml")
	req.SetBasicAuth(*user, *pass)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%s %s: %d %s", method, url, resp.StatusCode, b)
	}
	return nil
}

// callback handles PUT .../AuthorizationServiceSB/{facility}/{device}/{jobId}/finalmessage.
func callback(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimSuffix(r.URL.Path, "/"), "/")
	if len(parts) < 2 || parts[len(parts)-1] != "finalmessage" {
		w.WriteHeader(http.StatusCreated) // version pings etc.
		return
	}
	body, _ := io.ReadAll(r.Body)
	var fm finalMessage
	if err := xml.Unmarshal(body, &fm); err != nil {
		log.Printf("   bad finalmessage: %v: %s", err, body)
	}
	fm.Raw = string(body)

	job := parts[len(parts)-2]
	mu.Lock()
	ch := waiting[job]
	mu.Unlock()
	if ch == nil {
		log.Printf("   finalmessage for unknown job=%s (late?)", job)
	} else {
		select {
		case ch <- fm:
		default:
			log.Printf("   duplicate finalmessage for job=%s", job)
		}
	}
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write([]byte(`<confirmation><confirmationDetailStatus>FINALMESSAGECUSTOMER_RECEIVED</confirmationDetailStatus><confirmationStatus>OK</confirmationStatus></confirmation>`))
}

func jobXML(dev, deviceType, jobType, job, id string) string {
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><job>`)
	fmt.Fprintf(&b, `<jobType>%s</jobType><jobId><id>%s</id></jobId>`, jobType, job)
	if id != "" {
		fmt.Fprintf(&b, `<businessTransaction><id>%s</id></businessTransaction>`, id)
	}
	b.WriteString(`<mediaDataList><mediaType>LICENSE_PLATE</mediaType><identifier><name>`)
	xml.EscapeText(&b, []byte(*lpn))
	b.WriteString(`</name></identifier></mediaDataList>`)
	fmt.Fprintf(&b, `<timeAndPlace><device><deviceNumber>%s</deviceNumber><deviceType>%s</deviceType></device>`, dev, deviceType)
	fmt.Fprintf(&b, `<transactionTimeStamp><timeStamp>%s</timeStamp></transactionTimeStamp><facility><facilityNumber>%s</facilityNumber></facility></timeAndPlace>`, time.Now().Format(time.RFC3339), *facility)
	if jobType == "PAYMENT" {
		fmt.Fprintf(&b, `<paymentData><originalAmount><amount>%s</amount><vatRate>0</vatRate></originalAmount></paymentData>`, *amount)
	}
	b.WriteString(`</job>`)
	return b.String()
}
