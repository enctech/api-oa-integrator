package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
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

func TestSetelProxyForwardsAndRecords(t *testing.T) {
	var gotPath, gotKey, gotBody string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotPath, gotKey, gotBody = r.URL.Path, r.Header.Get("x-api-key"), string(b)
		writeJSON(w, http.StatusOK, map[string]any{"sessionId": "UP1"})
	}))
	defer up.Close()
	u, _ := url.Parse(up.URL + "/b2c/api")

	h := record("setel", setelProxy(u))
	body := `{"plateNumber":"ABC123"}`
	req := httptest.NewRequest(http.MethodPost, "/parking/sessions", strings.NewReader(body))
	req.Header.Set("x-api-key", "k")
	w := httptest.NewRecorder()
	h(w, req)

	if w.Code != http.StatusOK || gotPath != "/b2c/api/parking/sessions" || gotKey != "k" || gotBody != body {
		t.Fatalf("forwarded %d %q key=%q body=%q", w.Code, gotPath, gotKey, gotBody)
	}
	c := callsAfter(lastSeq - 1)[0]
	if c.Request != body || !strings.Contains(c.Response, "UP1") {
		t.Fatalf("bad call %+v", c)
	}
}
