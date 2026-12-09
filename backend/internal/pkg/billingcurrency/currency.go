// Package billingcurrency converts USD model prices to the deployment's ledger currency.
// Balances are native ledger amounts and are never revalued when the FX rate changes.
package billingcurrency

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Snapshot struct {
	Currency    string    `json:"currency"`
	Rate        float64   `json:"usd_cny_rate"`
	Date        string    `json:"rate_date"`
	EffectiveAt time.Time `json:"effective_at"`
	CheckedAt   time.Time `json:"checked_at"`
	Source      string    `json:"source"`
}

var state struct {
	sync.RWMutex
	history []Snapshot
}
var start sync.Once

const source = "https://api.frankfurter.dev/v2/rate/usd/cny"

func Enabled() bool { return strings.EqualFold(os.Getenv("BILLING_CURRENCY"), "CNY") }
func cachePath() string {
	dir := os.Getenv("BILLING_FX_DATA_DIR")
	if dir == "" {
		dir = "/app/data"
	}
	return filepath.Join(dir, "billing-fx.json")
}

// Initialize requires a verified live or persisted rate, never an invented default.
func Initialize() {
	if !Enabled() {
		return
	}
	start.Do(func() {
		if b, err := os.ReadFile(cachePath()); err == nil {
			var h []Snapshot
			if json.Unmarshal(b, &h) == nil {
				valid := len(h) > 0
				for _, s := range h {
					if !validRate(s.Rate) || s.EffectiveAt.IsZero() {
						valid = false
					}
				}
				if valid {
					state.Lock()
					state.history = h
					state.Unlock()
				}
			}
		}
		if err := refresh(context.Background()); err != nil {
			state.RLock()
			ready := len(state.history) > 0
			state.RUnlock()
			if !ready {
				panic(fmt.Sprintf("CNY billing needs a verified FX rate: %v", err))
			}
			slog.Warn("billing_fx_using_persisted_rate", "error", err)
		}
		go func() {
			ticker := time.NewTicker(5 * time.Minute)
			defer ticker.Stop()
			for range ticker.C {
				if err := refresh(context.Background()); err != nil {
					slog.Warn("billing_fx_refresh_failed", "error", err)
				}
			}
		}()
	})
}

func validRate(r float64) bool { return r > 0 && !math.IsNaN(r) && !math.IsInf(r, 0) }

func fetch(ctx context.Context, client *http.Client, endpoint string) (Snapshot, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return Snapshot{}, err
	}
	// The public rate service rejects generic Python/Go bot user agents.
	req.Header.Set("User-Agent", "Mozilla/5.0")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return Snapshot{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Snapshot{}, fmt.Errorf("FX HTTP status %d", resp.StatusCode)
	}
	var body struct {
		Base  string  `json:"base"`
		Quote string  `json:"quote"`
		Rate  float64 `json:"rate"`
		Date  string  `json:"date"`
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&body); err != nil {
		return Snapshot{}, err
	}
	if body.Base != "USD" || body.Quote != "CNY" || !validRate(body.Rate) {
		return Snapshot{}, fmt.Errorf("invalid USD/CNY quote")
	}
	if _, err = time.Parse("2006-01-02", body.Date); err != nil {
		return Snapshot{}, fmt.Errorf("invalid FX date")
	}
	now := time.Now().UTC()
	return Snapshot{Currency: "CNY", Rate: body.Rate, Date: body.Date, EffectiveAt: now, CheckedAt: now, Source: source}, nil
}

func refresh(ctx context.Context) error {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if proxy := os.Getenv("UPDATE_PROXY_URL"); proxy != "" {
		u, err := url.Parse(proxy)
		if err != nil {
			return err
		}
		transport.Proxy = http.ProxyURL(u)
	}
	defer transport.CloseIdleConnections()
	endpoint := os.Getenv("BILLING_FX_URL")
	if endpoint == "" {
		endpoint = source
	}
	snapshot, err := fetch(ctx, &http.Client{Timeout: 10 * time.Second, Transport: transport}, endpoint)
	if err != nil {
		return err
	}
	state.Lock()
	defer state.Unlock()
	h := append([]Snapshot(nil), state.history...)
	if len(h) > 0 && h[len(h)-1].Rate == snapshot.Rate && h[len(h)-1].Date == snapshot.Date {
		h[len(h)-1].CheckedAt = snapshot.CheckedAt
	} else {
		h = append(h, snapshot)
	}
	b, err := json.MarshalIndent(h, "", "  ")
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(cachePath()), 0700); err != nil {
		return err
	}
	if err = os.WriteFile(cachePath()+".tmp", b, 0600); err != nil {
		return err
	}
	if err = os.Rename(cachePath()+".tmp", cachePath()); err != nil {
		return err
	}
	state.history = h
	slog.Info("billing_fx_updated", "rate", snapshot.Rate, "rate_date", snapshot.Date)
	return nil
}

func Info() Snapshot {
	if !Enabled() {
		return Snapshot{Currency: "USD", Rate: 1}
	}
	Initialize()
	state.RLock()
	defer state.RUnlock()
	return state.history[len(state.history)-1]
}

// At selects the rate effective when the request started, including across refreshes.
func At(at time.Time) Snapshot {
	if !Enabled() {
		return Snapshot{Currency: "USD", Rate: 1}
	}
	Initialize()
	state.RLock()
	defer state.RUnlock()
	if at.IsZero() {
		return state.history[len(state.history)-1]
	}
	for i := len(state.history) - 1; i >= 0; i-- {
		if !state.history[i].EffectiveAt.After(at) {
			return state.history[i]
		}
	}
	return state.history[0]
}
