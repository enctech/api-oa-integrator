// sbsim simulates an S&B parking system driving one vehicle through this
// service: it posts jobs to /oa/AuthorizationService3rdParty and listens for
// the finalmessage callbacks on /AuthorizationServiceSB. Point the snb_config
// endpoint for the facility/device at -listen before running.
//
//	go run ./cmd/sbsim -flow entry -device 101 -lpn WXY1234
//	go run ./cmd/sbsim -flow exit  -device 201 -lpn WXY1234 -btid <id> -amount 500
//	go run ./cmd/sbsim -flow both  -device 101 -exit-device 201 -lpn WXY1234
package main

import (
	"bytes"
	"crypto/tls"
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

const facility = "9999" // matches cmd/sim-seed.sql; kept off any real facility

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
	timeout    = flag.Duration("timeout", 30*time.Second, "wait for finalmessage before sending cancel")
)

type finalMessage struct {
	BusinessTransaction *struct {
		ID string `xml:"id"`
	} `xml:"businessTransaction"`
	MediaDataList []struct{} `xml:"mediaDataList"`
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
	if *device == "" || *lpn == "" {
		log.Fatal("-device and -lpn are required")
	}
	jobId = *jobStart

	http.HandleFunc("/", callback)
	go func() { log.Fatal(http.ListenAndServe(*listen, nil)) }()

	var ok bool
	switch *flow {
	case "entry":
		_, ok = entry(*device)
	case "exit":
		if *btid == "" {
			log.Fatal("-btid is required for -flow exit")
		}
		ok = exit(*device, *btid)
	case "both":
		if *exitDevice == "" {
			log.Fatal("-exit-device is required for -flow both")
		}
		var id string
		if id, ok = entry(*device); ok && id != "" {
			ok = exit(*exitDevice, id)
		}
	default:
		log.Fatalf("unknown -flow %q", *flow)
	}
	if !ok {
		log.Fatal("flow aborted")
	}
	log.Print("flow done")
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

	url := fmt.Sprintf("%s/oa/AuthorizationService3rdParty/%s/%s/%s", *target, facility, dev, job)
	start := time.Now()
	log.Printf("-> %s %s job=%s", deviceType, jobType, job)
	if err := put("POST", url, jobXML(dev, deviceType, jobType, job, id)); err != nil {
		log.Printf("   %v", err)
		return finalMessage{}, false
	}

	select {
	case fm := <-ch:
		kind := "empty"
		if fm.customer() {
			kind = "customer"
		}
		log.Printf("<- finalmessage %s after %v", kind, time.Since(start).Round(time.Millisecond))
		return fm, true
	case <-time.After(*timeout):
		log.Printf("   no finalmessage in %v, cancelling job=%s", *timeout, job)
		body := `<?xml version="1.0" encoding="UTF-8"?><cancel><reason><cancelCode>TIMEOUT</cancelCode><reasonText>no final message</reasonText></reason></cancel>`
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
	fmt.Fprintf(&b, `<transactionTimeStamp><timeStamp>%s</timeStamp></transactionTimeStamp><facility><facilityNumber>%s</facilityNumber></facility></timeAndPlace>`, time.Now().Format(time.RFC3339), facility)
	if jobType == "PAYMENT" {
		fmt.Fprintf(&b, `<paymentData><originalAmount><amount>%s</amount><vatRate>0</vatRate></originalAmount></paymentData>`, *amount)
	}
	b.WriteString(`</job>`)
	return b.String()
}
