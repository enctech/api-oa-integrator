package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRecordLogsVendorCalls(t *testing.T) {
	h := record("setel", setelRoute)
	body := `{"plateNumber":"ABC123","entryLane":"101","locationCode":"L1"}`
	h(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/parking/sessions", strings.NewReader(body)))
	h(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/_sim/config", nil))

	w := httptest.NewRecorder()
	h(w, httptest.NewRequest(http.MethodGet, "/_sim/log?after=0", nil))
	var got []call
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("want 1 call (control paths skipped), got %d", len(got))
	}
	c := got[0]
	if c.Vendor != "setel" || c.Path != "/parking/sessions" || c.Request != body ||
		c.Status != http.StatusCreated || !strings.Contains(c.Response, "sessionId") {
		t.Fatalf("bad call %+v", c)
	}
	if n := len(callsAfter(c.Seq)); n != 0 {
		t.Fatalf("after last seq want 0, got %d", n)
	}
}
