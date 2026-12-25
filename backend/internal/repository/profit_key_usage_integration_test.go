//go:build integration

package repository

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

type profitUsageTransport struct {
	service.HTTPUpstream
	calls atomic.Int64
}

func (u *profitUsageTransport) DoWithTLS(r *http.Request, _ string, _ int64, _ int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	if r.Method != http.MethodGet || r.URL.Path != "/v1/usage" || r.URL.Host != "usage.example.org" || r.URL.Query().Get("timezone") != "Asia/Shanghai" {
		return nil, fmt.Errorf("unexpected request")
	}
	u.calls.Add(1)
	body := `{"isValid":true,"unit":"USD","usage":{"today":{"requests":3,"cost":80,"actual_cost":5.25}},"model_stats":[{"model":"fixture","requests":3,"actual_cost":5.25}]}`
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestProfitKeyUsageNativeCNY(t *testing.T) {
	t.Setenv("BILLING_CURRENCY", "CNY")
	ctx := context.Background()
	f := newChannelOperationsFixture(t)
	base := "https://usage.example.org"
	p, err := f.repo.CreateMatureProvider(ctx, service.MatureProviderInput{Name: fmt.Sprintf("profit-%d", f.account), SiteType: "sub2api", AuthMode: "key_probe", BaseURL: base})
	require.NoError(t, err)
	var cid int64
	require.NoError(t, integrationDB.QueryRow("SELECT channel_id FROM provider_profit_links WHERE provider_id=$1", p.ID).Scan(&cid))
	t.Cleanup(func() {
		_, _ = integrationDB.Exec("DELETE FROM upstream_channel_bindings WHERE account_id=$1", f.account)
		_, _ = integrationDB.Exec("DELETE FROM mature_providers WHERE id=$1", p.ID)
		_, _ = integrationDB.Exec("DELETE FROM upstream_channels WHERE id=$1", cid)
	})
	_, err = integrationDB.Exec(`UPDATE accounts SET type='apikey',status='active',schedulable=true,credentials=jsonb_build_object('base_url','https://usage.example.org/v1','api_key','test-'||id),
 extra='{"upstream_billing_probe_enabled":true,"cost_multiplier":0.15}' WHERE id=$1`, f.account)
	require.NoError(t, err)
	_, err = f.repo.BindUpstreamChannelAccounts(ctx, service.UpstreamChannelBindingsMutation{Confirm: true, ChannelID: cid, Bindings: []service.UpstreamChannelBinding{{AccountID: f.account}}})
	require.NoError(t, err)
	mode := "wallet"
	rate := 1.0
	link, err := f.repo.SetProviderProfitLink(ctx, p.ID, service.ProviderProfitLinkMutation{ChannelID: cid, Revision: 1, Confirm: true, CostMode: &mode, CNYPerUnit: &rate})
	require.NoError(t, err)
	require.Equal(t, 1.0, *link.CNYPerUnit)
	from, _ := service.ProfitConsumptionDay(time.Now())
	for i, fx := range []float64{6.5, 7.0} {
		_, err = integrationDB.Exec(`INSERT INTO usage_logs(user_id,api_key_id,account_id,request_id,model,upstream_model,total_cost,actual_cost,account_stats_cost,account_rate_multiplier,billing_currency,fx_rate,procurement_cost_snapshot,created_at)
   VALUES ($1,$2,$3,$4,'fixture','fixture',50,10,$5,1,'CNY',$6,'{"version":2,"basis":"account_usage","account_type":"apikey","token_basis":"account_stats","cost_multiplier":0.15}',now())`, f.user, f.key, f.account, fmt.Sprintf("native-%d-%d", f.account, i), fx*10, fx)
		require.NoError(t, err)
	}
	worker := newDashboardAggregationRepositoryWithSQL(integrationDB)
	for i := 0; i < 24; i++ {
		var pending bool
		require.NoError(t, integrationDB.QueryRow("SELECT EXISTS(SELECT 1 FROM account_usage_financial_pending WHERE bucket>=$1)", from).Scan(&pending))
		if !pending {
			break
		}
		_, err = worker.RefreshAccountUsageFinancial(ctx)
		require.NoError(t, err)
	}
	a := NewAccountRepository(integrationEntClient, integrationDB, nil)
	tr := &profitUsageTransport{}
	test := service.NewAccountTestService(a, nil, nil, nil, nil, tr, &config.Config{}, nil)
	probe := service.NewUpstreamBillingProbeService(a, test, nil)
	ch := service.NewChannelService(f.repo, nil, nil, nil, nil)
	filter := service.UpstreamOperationsFilter{From: from, Until: time.Now(), AccountID: f.account, ChannelID: cid, AccountUsage: true, Dimension: "account", ModelScope: "public", Sort: "requests", Direction: "desc", Page: 1, PageSize: 20}
	check := func(ctx context.Context, wantCost float64, n int) {
		t.Helper()
		report, err := f.repo.ReadProfitOperations(ctx, filter)
		require.NoError(t, err)
		require.Equal(t, "CNY", report.Currency)
		var doc map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(report.Usage, &doc))
		var amounts map[string]any
		require.NoError(t, json.Unmarshal(doc["summary"], &amounts))
		require.Equal(t, 2.0, amounts["requests"])
		require.Equal(t, 20.0, amounts["request_income"])
		require.Equal(t, wantCost, amounts["upstream_cost"])
		require.Equal(t, 20-wantCost, amounts["gross_profit"])
		require.Equal(t, float64(n), amounts["key_usage_requests"])
	}
	check(ctx, 3, 0)
	live := ch.WithProfitKeyUsage(ctx, probe, filter)
	require.Equal(t, int64(1), tr.calls.Load())
	check(live, 5.25, 3)
	filter.Dimension = "model"
	check(ch.WithProfitKeyUsage(ctx, probe, filter), 5.25, 3)
	filter.Dimension = "account"
	rate = 2
	_, err = f.repo.SetProviderProfitLink(ctx, p.ID, service.ProviderProfitLinkMutation{ChannelID: cid, Revision: link.Revision, Confirm: true, CNYPerUnit: &rate})
	require.NoError(t, err)
	check(live, 6, 0) // obsolete observations must not attach to the new link revision
	check(ch.WithProfitKeyUsage(ctx, probe, filter), 10.5, 3)
	// A model filter must not bill the whole upstream model to its
	// same-named public alias when another public name also used it.
	_, err = integrationDB.Exec("UPDATE usage_logs SET requested_model='alias' WHERE account_id=$1 AND fx_rate=7", f.account)
	require.NoError(t, err)
	filter.Model = "fixture"
	report, err := f.repo.ReadProfitOperations(ch.WithProfitKeyUsage(ctx, probe, filter), filter)
	require.NoError(t, err)
	var result struct {
		Summary struct {
			Requests     int64
			UpstreamCost float64 `json:"upstream_cost"`
			Observed     int64   `json:"key_usage_requests"`
		}
	}
	require.NoError(t, json.Unmarshal(report.Usage, &result))
	require.Equal(t, int64(1), result.Summary.Requests)
	require.Equal(t, 3.0, result.Summary.UpstreamCost)
	require.Zero(t, result.Summary.Observed)
	var stored float64
	require.NoError(t, integrationDB.QueryRow("SELECT SUM(actual_cost) FROM usage_logs WHERE account_id=$1", f.account).Scan(&stored))
	require.Equal(t, 20.0, stored)
}
