package billingcurrency

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestFetchValidatesQuote(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		ok         bool
	}{
		{"valid", `{"base":"USD","quote":"CNY","rate":6.6875,"date":"2026-10-15"}`, true},
		{"wrong pair", `{"base":"EUR","quote":"CNY","rate":7,"date":"2026-10-15"}`, false},
		{"zero", `{"base":"USD","quote":"CNY","rate":0,"date":"2026-10-15"}`, false},
		{"bad date", `{"base":"USD","quote":"CNY","rate":7,"date":"invalid"}`, false},
		{"malformed", `not json`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(tc.body)) }))
			defer server.Close()
			s, err := fetch(context.Background(), server.Client(), server.URL)
			if (err == nil) != tc.ok {
				t.Fatalf("snapshot=%+v error=%v", s, err)
			}
		})
	}
}

func TestHistoryPersistsAndPinsRate(t *testing.T) {
	t.Setenv("BILLING_CURRENCY", "CNY")
	t.Setenv("BILLING_FX_DATA_DIR", t.TempDir())
	t.Setenv("UPDATE_PROXY_URL", "")
	body := `{"base":"USD","quote":"CNY","rate":7,"date":"2026-10-15"}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(body)) }))
	defer server.Close()
	t.Setenv("BILLING_FX_URL", server.URL)
	Initialize()
	requestStart := time.Now()
	body = `{"base":"USD","quote":"CNY","rate":7.1,"date":"2026-10-16"}`
	if err := refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if At(requestStart).Rate != 7 {
		t.Fatal("in-flight request rate changed")
	}
	if Info().Rate != 7.1 {
		t.Fatal("new requests did not get new rate")
	}
	server.Close()
	if err := refresh(context.Background()); err == nil {
		t.Fatal("expected refresh failure")
	}
	if Info().Rate != 7.1 {
		t.Fatal("last verified rate lost after network failure")
	}
}
