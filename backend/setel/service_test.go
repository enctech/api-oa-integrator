package setel

import (
	"api-oa-integrator/database"
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/sqlc-dev/pqtype"
)

func TestRequests(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Header.Get("x-api-key") != "k" || r.Header.Get("x-api-secret") != "s" {
			t.Errorf("missing auth headers on %v %v", r.Method, r.URL.Path)
		}
		got = append(got, r.Method+" "+r.URL.Path+" "+string(body))
		if r.URL.Path == "/parking/sessions/fail/charge" {
			w.WriteHeader(http.StatusBadRequest)
		}
		if r.Method == http.MethodPost {
			_, _ = w.Write([]byte(`{"locationCode":"LOC","metadata":{},"sessionId":"01SESSION"}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	c := Config{
		IntegratorConfig: database.IntegratorConfig{
			Url:   sql.NullString{String: srv.URL, Valid: true},
			Extra: pqtype.NullRawMessage{RawMessage: []byte(`{"apiKey":"k","apiSecret":"s"}`), Valid: true},
		},
		LocationId: "LOC",
	}

	if id, err := c.VerifyVehicle("ABC123", "L1"); err != nil || id != "01SESSION" {
		t.Fatalf("got %q, %v", id, err)
	}
	if _, _, _, err := c.PerformTransaction("b1", "", "ABC123", "L1", "X1", time.Now(), 1.5); err != nil {
		t.Fatal(err)
	}
	if err := c.CancelEntry("b2"); err != nil {
		t.Fatal(err)
	}
	if err := c.CancelEntry(""); err != nil { // never opened: no request
		t.Fatal(err)
	}
	if _, _, _, err := c.PerformTransaction("fail", "", "ABC123", "L1", "X1", time.Now(), 1); err == nil {
		t.Fatal("want error on non-2xx charge")
	}

	want := []string{
		`POST /parking/sessions {"entryLane":"L1","locationCode":"LOC","plateNumber":"ABC123"}`,
		`PUT /parking/sessions/b1/close {"exitLane":"X1","finalFees":1.5}`,
		`PUT /parking/sessions/b1/charge `,
		`PUT /parking/sessions/b2 {"remarks":"Session rejected"}`,
		`PUT /parking/sessions/fail/close {"exitLane":"X1","finalFees":1}`,
		`PUT /parking/sessions/fail/charge `,
	}
	if len(got) != len(want) {
		t.Fatalf("got %d requests %v", len(got), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("request %d:\n got  %v\n want %v", i, got[i], want[i])
		}
	}
}
