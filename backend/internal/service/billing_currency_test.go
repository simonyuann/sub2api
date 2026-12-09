//go:build unit

package service

import (
	"context"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/billingcurrency"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestNativeCNYBillingPolicies(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"base":"USD","quote":"CNY","rate":7,"date":"2026-10-15"}`))
	}))
	defer server.Close()
	t.Setenv("BILLING_CURRENCY", "CNY")
	t.Setenv("BILLING_FX_URL", server.URL)
	t.Setenv("BILLING_FX_DATA_DIR", t.TempDir())
	t.Setenv("UPDATE_PROXY_URL", "")
	billingcurrency.Initialize()
	billing := NewBillingService(&config.Config{}, nil)
	resolver := NewModelPricingResolver(nil, billing)
	f := func(v float64) *float64 { return &v }
	group := &Group{ModelPricing: []ChannelModelPricing{
		{Models: []string{"deepseek-v4-pro*"}, BillingMode: BillingModeToken, InputPrice: f(1.32e-6), OutputPrice: f(3.96e-6), CacheReadPrice: f(.044e-6)},
		{Models: []string{"deepseek-flash*"}, BillingMode: BillingModeToken, InputPrice: f(.3e-6), OutputPrice: f(1.2e-6), CacheReadPrice: f(.006e-6)},
	}}
	for _, tc := range []struct {
		model            string
		multiplier, want float64
	}{
		{"gpt-5.6-luna", .3, 2.94},
		{"gpt-6.1-terra", .3, 12.6},
		{"deepseek-flash", 1, 10.5},
		{"deepseek-v4-pro", 1, 36.96},
	} {
		for _, hour := range []int{2, 12} {
			t.Run(tc.model+time.Date(2026, 10, 15, hour, 0, 0, 0, time.UTC).String(), func(t *testing.T) {
				at := time.Date(2026, 10, 15, hour, 0, 0, 0, time.UTC)
				cost, err := billing.CalculateCostUnified(CostInput{Ctx: context.Background(), Model: tc.model, Group: group, Tokens: UsageTokens{InputTokens: 1_000_000, OutputTokens: 1_000_000}, RateMultiplier: tc.multiplier, PricingAt: at, Resolver: resolver})
				if err != nil {
					t.Fatal(err)
				}
				if math.Abs(cost.ActualCost-tc.want) > 1e-8 {
					t.Fatalf("got %v want %v", cost.ActualCost, tc.want)
				}
				if cost.BillingCurrency != "CNY" || cost.FXRate != 7 {
					t.Fatalf("missing FX snapshot: %+v", cost)
				}
				convertBillingCurrency(cost, at, nil, tc.model)
				if math.Abs(cost.ActualCost-tc.want) > 1e-8 {
					t.Fatal("currency converted twice")
				}
			})
		}
	}
	quote := quoteRechargeBonus(&PaymentConfig{BalanceRechargeMultiplier: 1}, 10, "CNY")
	if quote.Credited != 10 || quote.PayBase != 10 {
		t.Fatalf("RMB recharge changed: %+v", quote)
	}
}
