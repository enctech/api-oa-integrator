package main

import (
	"api-oa-integrator/database"
	"api-oa-integrator/setel"
	"api-oa-integrator/tng"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/sqlc-dev/pqtype"
)

// TestClients drives the real setel and tng clients against the simulator.
func TestClients(t *testing.T) {
	tngSrv := httptest.NewServer(http.HandlerFunc(tngRoute))
	defer tngSrv.Close()
	setelSrv := httptest.NewServer(http.HandlerFunc(setelRoute))
	defer setelSrv.Close()
	*tngReject, *setelReject = "BAD", "BAD"
	defer func() { *tngReject, *setelReject, *failCharge = "", "", false }()

	s := setel.Config{IntegratorConfig: database.IntegratorConfig{Url: sql.NullString{String: setelSrv.URL, Valid: true}, Extra: pqtype.NullRawMessage{RawMessage: []byte(`{}`), Valid: true}}, LocationId: "LOC"}
	id, err := s.VerifyVehicle("ABC", "L1")
	if err != nil || len(id) != 26 {
		t.Fatal(id, err)
	}
	if _, err := s.VerifyVehicle("BAD", "L1"); err == nil {
		t.Fatal("setel should reject BAD")
	}
	if _, _, _, err := s.PerformTransaction(id, "", "ABC", "L1", "X1", time.Now(), 5); err != nil {
		t.Fatal(err)
	}
	if err := s.CancelEntry(id); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.PerformTransaction("nope", "", "ABC", "L1", "X1", time.Now(), 5); err == nil {
		t.Fatal("setel should 404 an unknown session")
	}

	k, _ := rsa.GenerateKey(rand.Reader, 2048)
	pemKey := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)})
	extra, _ := json.Marshal(map[string]string{"sshKey": string(pemKey)})
	c := tng.Config{IntegratorConfig: database.IntegratorConfig{Url: sql.NullString{String: tngSrv.URL, Valid: true}, Extra: pqtype.NullRawMessage{RawMessage: extra, Valid: true}}}
	if _, err := c.VerifyVehicle("ABC", "L1"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.VerifyVehicle("BAD", "L1"); err == nil {
		t.Fatal("tng should reject BAD")
	}
	if _, _, _, err := c.PerformTransaction("", "", "ABC", "L1", "X1", time.Now(), 5); err != nil {
		t.Fatal(err)
	}
	if err := c.VoidTransaction("ABC", "123", ""); err != nil {
		t.Fatal(err)
	}

	*failCharge = true
	id2, _ := s.VerifyVehicle("ABC", "L1")
	if _, _, _, err := s.PerformTransaction(id2, "", "ABC", "L1", "X1", time.Now(), 5); err == nil {
		t.Fatal("setel charge should fail")
	}
	if _, _, _, err := c.PerformTransaction("", "", "ABC", "L1", "X1", time.Now(), 5); err == nil {
		t.Fatal("tng transaction should fail")
	}
}
