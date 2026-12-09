package service

import (
	"context"
	"github.com/Wei-Shaw/sub2api/internal/pkg/billingcurrency"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGrokImageQualityBilling(t *testing.T) {
	gateway := &OpenAIGatewayService{billingService: &BillingService{}}
	key := &APIKey{Group: &Group{}}
	for _, tc := range []struct {
		resolution, quality string
		price               float64
	}{
		{"1k", "low", .04}, {"2k", "low", .06}, {"1k", "medium", .06}, {"2k", "medium", .08},
	} {
		t.Run(tc.resolution+"/"+tc.quality, func(t *testing.T) {
			body := []byte(`{"model":"grok-imagine-image-2.0","resolution":"` + tc.resolution + `","quality":"` + tc.quality + `"}`)
			info := ParseGrokMediaRequest("application/json", body)
			meta := grokMediaUsageFromResponse(GrokMediaEndpointImagesGenerations, info, []byte(`{"data":[{"url":"https://example.com/image"}]}`))
			result := &OpenAIForwardResult{ImageCount: meta.ImageCount, ImageSize: meta.ImageSize, ImageInputSize: meta.ImageInputSize, GrokImageQuality: meta.ImageQuality}
			ApplyOpenAIImageBillingResolution(result)
			cost := gateway.calculateOpenAIImageCost(context.Background(), "grok-imagine-image-2.0", key, result, .2)
			require.Equal(t, 1, result.ImageCount)
			require.InDelta(t, tc.price, cost.TotalCost, 0.000001)
			require.InDelta(t, tc.price*.2, cost.ActualCost, 0.000001)
		})
	}
}

func TestGrokImageDefaultAndOverride(t *testing.T) {
	info := ParseGrokMediaRequest("application/json", []byte(`{"model":"grok-imagine-image-2.0"}`))
	meta := grokMediaUsageFromResponse(GrokMediaEndpointImagesGenerations, info, []byte(`{"data":[{"url":"https://example.com/image"}]}`))
	require.Equal(t, "low", meta.ImageQuality)
	require.Equal(t, "1k", meta.ImageInputSize)
	result := &OpenAIForwardResult{ImageCount: meta.ImageCount, ImageSize: meta.ImageSize, ImageInputSize: meta.ImageInputSize, GrokImageQuality: meta.ImageQuality}
	ApplyOpenAIImageBillingResolution(result)
	override := 0.25
	key := &APIKey{Group: &Group{ImagePrice1K: &override}}
	gateway := &OpenAIGatewayService{billingService: &BillingService{}}
	cost := gateway.calculateOpenAIImageCost(context.Background(), "grok-imagine-image-2.0", key, result, .2)
	require.InDelta(t, .25, cost.TotalCost, 0.000001)
	require.InDelta(t, .05, cost.ActualCost, 0.000001)
}

func TestGrokImageCNYConversion(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"base":"USD","quote":"CNY","rate":7,"date":"2026-11-15"}`))
	}))
	defer server.Close()
	t.Setenv("BILLING_CURRENCY", "CNY")
	t.Setenv("BILLING_FX_URL", server.URL)
	t.Setenv("BILLING_FX_DATA_DIR", t.TempDir())
	billingcurrency.Initialize()
	gateway := &OpenAIGatewayService{billingService: &BillingService{}}
	result := &OpenAIForwardResult{ImageCount: 1, ImageSize: "1K", GrokImageQuality: "low"}
	cost := gateway.calculateOpenAIImageCost(context.Background(), "grok-imagine-image-2.0", &APIKey{Group: &Group{}}, result, .2)
	require.Equal(t, "CNY", cost.BillingCurrency)
	require.InDelta(t, 0.28, cost.TotalCost, 0.000001)
	require.InDelta(t, 0.056, cost.ActualCost, 0.000001)
}
