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

	t.Run("multi-turn reservation and settlement convert once", func(t *testing.T) {
		const model = "gpt-6.3-astra"
		videoGroup := &Group{ID: 7, Platform: PlatformOpenAI, RateMultiplier: 1, ModelPricing: []ChannelModelPricing{
			{Models: []string{model}, BillingMode: BillingModeToken, InputPrice: f(0.001), OutputPrice: f(0.002)},
		}}
		key := &APIKey{User: &User{ID: 1}, GroupID: &videoGroup.ID, Group: videoGroup}
		request := InflightEstimateRequest{Model: model, BodyBytes: 4000, Turns: 2}
		reserved, known := newInflightEstimateGateway(t, nil).EstimateInflightReservation(t.Context(), key, request)
		if !known || math.Abs(reserved-49) > 1e-8 {
			t.Fatalf("reserved=%v known=%t want 49 CNY", reserved, known)
		}
		gateway := &OpenAIGatewayService{billingService: billing, resolver: resolver}
		result := &OpenAIForwardResult{TurnUsages: []OpenAIUsage{
			{InputTokens: 1000, OutputTokens: 1000}, {InputTokens: 2000, OutputTokens: 1000},
		}}
		cost, err := gateway.calculateOpenAIRecordUsageCost(t.Context(), result, key, []string{model},
			1, 1, 1, 1, UsageTokens{InputTokens: 3000, OutputTokens: 2000}, "", nil, false, time.Now())
		if err != nil || cost == nil || cost.BillingCurrency != "CNY" || cost.FXRate != 7 || math.Abs(cost.ActualCost-49) > 1e-8 {
			t.Fatalf("settled=%+v err=%v want 49 CNY", cost, err)
		}
	})

	t.Run("media and tools settle once in ledger currency", func(t *testing.T) {
		gateway := &OpenAIGatewayService{billingService: billing}
		key := &APIKey{User: &User{}, Group: &Group{RateMultiplier: 0.5}}
		deps := inflightEstimateDeps{billing: billing}
		tool := &DeepseekToolsUsage{Endpoint: "search", Units: 1000}
		for _, tc := range []struct {
			name   string
			result OpenAIForwardResult
			tool   *DeepseekToolsUsage
			want   float64
		}{
			{"wan", OpenAIForwardResult{VideoCount: 1, WanBaseCost: f(2)}, nil, 7},
			{"minimax", OpenAIForwardResult{VideoCount: 1, MiniMaxH3BaseCost: f(2)}, nil, 7},
			{"deepseek", OpenAIForwardResult{}, tool, 5.25},
			{"web search", OpenAIForwardResult{WebSearchCalls: 2}, nil, 0.14},
		} {
			ctx := t.Context()
			if tc.tool != nil {
				ctx = context.WithValue(ctx, deepseekSettlementKey{}, tc.tool)
			}
			cost, err := gateway.calculateOpenAIRecordUsageCost(ctx, &tc.result, key, []string{tc.name},
				1, 1, 0.5, 1, UsageTokens{}, "", nil, false, time.Now())
			if err != nil || cost == nil || cost.BillingCurrency != "CNY" || cost.FXRate != 7 || math.Abs(cost.ActualCost-tc.want) > 1e-8 {
				t.Fatalf("%s: cost=%+v err=%v want=%v", tc.name, cost, err, tc.want)
			}
			if tc.tool != nil || tc.result.MiniMaxH3BaseCost != nil {
				reserved, known := deps.estimateBase(ctx, key, InflightEstimateRequest{MiniMaxH3BaseCost: tc.result.MiniMaxH3BaseCost, DeepseekTool: tc.tool})
				if !known || math.Abs(reserved-tc.want) > 1e-8 {
					t.Fatalf("%s: reserved=%v known=%t want=%v", tc.name, reserved, known, tc.want)
				}
			}
		}
	})
	t.Run("cache storage uses ledger currency for cost and account stats", func(t *testing.T) {
		gateway, _ := newGeminiCacheBillingGatewayForTest(t)
		result := &ForwardResult{Model: "gemini-2.5-pro", CacheStorageTokenHours: 1_000_000}
		at := time.Now()
		cost := gateway.calculateRecordUsageCost(t.Context(), result, &APIKey{}, result.Model, 2, 1, at)
		log := &UsageLog{AccountStatsCost: f(1)}
		addCacheStorageToAccountStatsCost(log, gateway.cacheStorageCost(result, result.Model, at))
		if cost.BillingCurrency != "CNY" || cost.FXRate != 7 || math.Abs(cost.ActualCost-63) > 1e-8 || math.Abs(*log.AccountStatsCost-32.5) > 1e-8 {
			t.Fatalf("storage: cost=%+v account=%v", cost, *log.AccountStatsCost)
		}
	})
}
