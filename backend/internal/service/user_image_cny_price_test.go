//go:build unit

package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/billingcurrency"
	"github.com/stretchr/testify/require"
)

func TestUserImageCNYPriceScope(t *testing.T) {
	t.Setenv("SUB2API_USER_IMAGE_PRICES_CNY", `{"58":{"gpt-image-2":0.1}}`)
	for _, tc := range []struct {
		name                  string
		user                  int64
		model, currency, mode string
		count                 int
		endpoint, want        bool
	}{
		{"one", 58, "gpt-image-2", "CNY", "image", 1, true, true},
		{"three", 58, "gpt-image-2", "CNY", "image", 3, true, true},
		{"other_user", 59, "gpt-image-2", "CNY", "image", 1, true, false},
		{"other_image", 58, "gpt-image-1", "CNY", "image", 1, true, false},
		{"text", 58, "gpt-6.1-terra", "CNY", "token", 1, true, false},
		{"no_image", 58, "gpt-image-2", "CNY", "image", 0, true, false},
		{"mixed", 58, "gpt-image-2", "CNY", "image", 1, false, false},
		{"token", 58, "gpt-image-2", "CNY", "token", 1, true, false},
		{"usd", 58, "gpt-image-2", "USD", "image", 1, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cost := &CostBreakdown{BillingCurrency: tc.currency, FXRate: 6.6638, BillingMode: tc.mode, TotalCost: 1.3394238, ActualCost: .241096284, OutputCost: 1.3394238, currencyConverted: true}
			before := *cost
			got := applyUserImageCNYPrice(cost, tc.user, tc.model, tc.count, tc.endpoint)
			require.Equal(t, tc.want, got)
			if tc.want {
				require.InDelta(t, .1*float64(tc.count), cost.ActualCost, 1e-12)
			} else {
				require.Equal(t, before.ActualCost, cost.ActualCost)
			}
			cost.ActualCost = before.ActualCost
			require.Equal(t, before, *cost, "only customer charge may change")
		})
	}
	for _, raw := range []string{"", `{`, `{"58":{"gpt-image-2":-1}}`, `{"58":{"gpt-image-2":0}}`} {
		t.Setenv("SUB2API_USER_IMAGE_PRICES_CNY", raw)
		require.False(t, applyUserImageCNYPrice(&CostBreakdown{BillingCurrency: "CNY", BillingMode: "image"}, 58, "gpt-image-2", 1, true))
	}
}

func TestRecordUsage_UserImageCNYPrice(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"base":"USD","quote":"CNY","rate":7,"date":"2026-11-07"}`))
	}))
	defer server.Close()
	t.Setenv("BILLING_CURRENCY", "CNY")
	t.Setenv("BILLING_FX_URL", server.URL)
	t.Setenv("BILLING_FX_DATA_DIR", t.TempDir())
	t.Setenv("UPDATE_PROXY_URL", "")
	t.Setenv("SUB2API_USER_IMAGE_PRICES_CNY", `{"58":{"gpt-image-2":0.1}}`)
	billingcurrency.Initialize()
	for _, size := range []string{"1K", "2K", "4K"} {
		for _, userID := range []int64{58, 59} {
			for _, count := range []int{1, 3} {
				usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
				userRepo := &openAIRecordUsageUserRepoStub{}
				svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, &openAIRecordUsageSubRepoStub{}, nil)
				groupID := int64(4)
				price := .201
				svc.resolver = newOpenAIImageChannelPricingResolverForTest(t, groupID, "gpt-image-2", price)
				key := &APIKey{ID: 146, UserID: userID, GroupID: &groupID, Group: &Group{ID: groupID, Platform: PlatformOpenAI, Hydrated: true, Status: StatusActive, RateMultiplier: .18}}
				require.NoError(t, svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
					Result: &OpenAIForwardResult{RequestID: "fixed-image-price", Model: "gpt-image-2", ImageEndpoint: true, ImageCount: count, ImageSize: size, Duration: time.Second},
					APIKey: key, User: &User{ID: userID}, Account: &Account{ID: 30, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
				}))
				require.NotNil(t, usageRepo.lastLog)
				row := usageRepo.lastLog
				want := row.TotalCost * .18
				if userID == 58 {
					want = .1 * float64(count)
				}
				require.InDelta(t, want, row.ActualCost, 1e-12)
				require.InDelta(t, want, userRepo.lastAmount, 1e-12, "actual balance deduction")
				require.InDelta(t, row.TotalCost*row.RateMultiplier, row.ActualCost, 1e-12, "logged effective multiplier")
				require.Equal(t, "CNY", row.BillingCurrency)
				require.Greater(t, row.TotalCost, row.ActualCost, "upstream cost retained")
			}
		}
	}
}
