package service

import (
	"math"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestKeySpendWindow(t *testing.T) {
	now := time.Date(2026, 12, 25, 14, 32, 0, 0, ProfitConsumptionLocation())
	day, _ := ProfitConsumptionDay(now)
	f := UpstreamOperationsFilter{From: day, Until: now, AccountUsage: true, Dimension: "account"}
	w, ok := keyUsageWindow(f, now)
	require.True(t, ok)
	require.Equal(t, "2026-12-25", w.start)
	require.Equal(t, w.start, w.end)
	u, err := url.Parse(w.endpoint("https://provider.example/v1"))
	require.NoError(t, err)
	require.Equal(t, "/v1/usage", u.Path)
	require.Equal(t, "Asia/Shanghai", u.Query().Get("timezone"))
	require.Equal(t, "1", u.Query().Get("days"))
	for _, change := range []func(*UpstreamOperationsFilter){
		func(x *UpstreamOperationsFilter) { x.GroupID = 8 },
		func(x *UpstreamOperationsFilter) { x.Until = now.Add(-time.Hour) },
		func(x *UpstreamOperationsFilter) { x.From = day.Add(time.Hour) },
		func(x *UpstreamOperationsFilter) { x.From = day.AddDate(0, 0, -92) },
		func(x *UpstreamOperationsFilter) { x.AccountUsage = false },
	} {
		x := f
		change(&x)
		_, ok = keyUsageWindow(x, now)
		require.False(t, ok)
	}
	f.From = day.AddDate(0, 0, -1)
	f.Until = day
	prev, ok := keyUsageWindow(f, now)
	require.True(t, ok)
	require.Equal(t, "2026-12-24", prev.end)
	require.Equal(t, 2, prev.days)
	todayOnly := []byte(`{"isValid":true,"usage":{"today":{"actual_cost":10.7,"requests":1149}}}`)
	require.Empty(t, prev.decode(todayOnly, ProfitKeyTarget{}))
	require.Equal(t, 10.7, w.decode(todayOnly, ProfitKeyTarget{})[0].Amount)
	// A rolling total may span yesterday; the requested day wins.
	dated := []byte(`{"isValid":true,"usage":{"today":{"actual_cost":10.7,"requests":1149}},"daily_usage":[{"date":"2026-12-25","requests":100,"actual_cost":1}]}`)
	require.Equal(t, 1.0, w.decode(dated, ProfitKeyTarget{})[0].Amount)
	require.Empty(t, w.decode([]byte(`{"isValid":true,"usage":{"today":{"actual_cost":10.7,"requests":1149}},"daily_usage":[{"date":"2026-12-24","requests":1,"actual_cost":1}]}`), ProfitKeyTarget{}))
}

func TestKeySpendRequiresActualCostAndCompleteCoverage(t *testing.T) {
	w := keySpendWindow{start: "2026-12-24", end: "2026-12-25"}
	target := ProfitKeyTarget{AccountID: 386, ChannelID: 2, ProviderID: 1, Revision: 2}
	for _, raw := range []string{
		`{"isValid":true,"usage":{"today":{"cost":48}}}`,
		`{"isValid":true,"daily_usage":[{"date":"2026-12-25","requests":3,"actual_cost":1}]}`,
		`{"isValid":true,"daily_usage":[{"date":"2026-12-24","requests":1,"actual_cost":0},{"date":"2026-12-25","requests":2,"actual_cost":-2}]}`,
		`{"isValid":true,"daily_usage":[{"date":"2026-12-24","requests":1,"cost":2},{"date":"2026-12-25","requests":2,"actual_cost":1}]}`,
		`{"isValid":true,"daily_usage":[{"date":"2026-12-24","requests":1,"actual_cost":1},{"date":"2026-12-24","requests":2,"actual_cost":2},{"date":"2026-12-25","requests":1,"actual_cost":1}]}`,
	} {
		require.Empty(t, w.decode([]byte(raw), target))
	}
	data := []byte(`{"isValid":true,"unit":"USD","remaining":88,"daily_usage":[{"date":"2026-12-24","requests":2,"actual_cost":10.25},{"date":"2026-12-25","requests":1,"actual_cost":0.25}],"model_stats":[{"model":"m1","requests":1,"actual_cost":2},{"model":"m2","requests":2,"actual_cost":8.5}]}`)
	require.Equal(t, []ProfitKeySpend{{ProfitKeyTarget: target, Amount: 10.5, Requests: 3}}, w.decode(data, target))
	w.byModel = true
	require.Len(t, w.decode(data, target), 2)
	w.start = w.end
	require.Empty(t, w.decode(data, target))
}

func TestProviderProfitCNYRateValidation(t *testing.T) {
	for _, x := range []float64{0, 1, 0.25, 7.1, -1, 1e7, math.Inf(1), math.NaN()} {
		m := ProviderProfitLinkMutation{CNYPerUnit: &x, ChannelID: 2, Revision: 1, Confirm: true}
		require.Equal(t, x >= 0 && x <= 1e6, m.Validate(1) == nil)
	}
}
