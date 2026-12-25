//go:build unit

package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestOpenAIAccountBodyLimitSettings(t *testing.T) {
	ctx := context.Background()
	const key = OpenAIRequestBodyLimitMiBKey
	for _, value := range []any{0, 1, int64(64), float64(64), json.Number("4096")} {
		require.NoError(t, validateOpenAIRequestBodyLimit(PlatformOpenAI, map[string]any{key: value}))
	}
	for _, value := range []any{-1, 4097, 0.5, true, "64", nil, json.Number("1.5"), json.Number("bad")} {
		require.Error(t, validateOpenAIRequestBodyLimit(PlatformOpenAI, map[string]any{key: value}))
	}
	svc, repo := newBPSProxyConfigService()
	extra := map[string]any{key: float64(64)}
	require.Error(t, validateOpenAIRequestBodyLimit(PlatformAnthropic, extra))
	a, err := svc.CreateAccount(ctx, &CreateAccountInput{Name: "limited", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, SkipDefaultGroupBind: true, Extra: extra})
	require.NoError(t, err)
	require.EqualValues(t, 64<<20, a.openAIRequestBodyLimitBytes())
	a, err = svc.UpdateAccount(ctx, a.ID, &UpdateAccountInput{Extra: map[string]any{"openai_passthrough": true}})
	require.NoError(t, err)
	require.EqualValues(t, 64<<20, a.openAIRequestBodyLimitBytes())
	require.Error(t, svc.UpdateAccountExtra(ctx, a.ID, map[string]any{key: 1.1}))
	_, err = svc.UpdateAccount(ctx, a.ID, &UpdateAccountInput{Extra: map[string]any{key: 4097}})
	require.Error(t, err)
	a, err = svc.UpdateAccount(ctx, a.ID, &UpdateAccountInput{Extra: map[string]any{key: 0}})
	require.NoError(t, err)
	require.Zero(t, a.openAIRequestBodyLimitBytes())
	repo.accounts = []*Account{a, {ID: 2, Platform: PlatformAnthropic, Type: AccountTypeAPIKey}}
	bulk := &BulkUpdateAccountsInput{AccountIDs: []int64{1, 2}, Extra: map[string]any{key: 64}}
	_, err = svc.BulkUpdateAccounts(ctx, bulk)
	require.Error(t, err)
	require.Zero(t, repo.bulkUpdateCalls)
	repo.accounts[1].Platform = PlatformOpenAI
	_, err = svc.BulkUpdateAccounts(ctx, bulk)
	require.NoError(t, err)
	require.Equal(t, 1, repo.bulkUpdateCalls)
}

func TestOpenAIAccountBodyLimitScheduler(t *testing.T) {
	for _, advanced := range []string{"false", "true"} {
		t.Run(advanced, func(t *testing.T) {
			t.Cleanup(resetOpenAIAdvancedSchedulerSettingCacheForTest)
			base, group := issue1081RoutingContext(t, true, []int64{1})
			accounts := []Account{issue1081RoutingAccount(10, 1, 1), issue1081RoutingAccount(20, 1, 2)}
			accounts[0].Extra = map[string]any{OpenAIRequestBodyLimitMiBKey: 64}
			accounts[1].Extra = map[string]any{OpenAIRequestBodyLimitMiBKey: 128}
			cache := &schedulerTestGatewayCache{sessionBindings: map[string]int64{"openai:session": 10}}
			svc := &OpenAIGatewayService{cfg: &config.Config{}, accountOps: NewAccountOpsService(nil, nil, nil), cache: cache,
				accountRepo:        schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: accounts}},
				rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService(advanced),
				concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{acquiredIDs: &[]int64{}})}
			svc.cfg.Gateway.Scheduling.LoadBatchEnabled = true
			check := func(ctx context.Context, size int, want int64, over bool) {
				t.Helper()
				route := svc.WithOpenAIHTTPBodyRouting(ctx, PlatformOpenAI, size)
				selection, _, err := svc.SelectAccountWithSchedulerForCapability(route, &group.ID, "", "session", issue1081RoutingModel, nil, OpenAIUpstreamTransportAny, OpenAIEndpointCapabilityChatCompletions, false, false, true)
				if want == 0 {
					require.Error(t, err)
					require.Nil(t, selection)
				} else {
					require.NoError(t, err)
					if selection.ReleaseFunc != nil {
						selection.ReleaseFunc()
					}
					require.Equal(t, want, selection.Account.ID)
				}
				require.Equal(t, over, OpenAIAllAccountsOverBodyLimit(route))
			}
			check(base, 64<<20, 10, false)
			check(base, (64<<20)+1, 20, false)
			require.EqualValues(t, 10, cache.sessionBindings["openai:session"])
			require.Empty(t, cache.deletedSessions)
			check(base, (128<<20)+1, 0, true)
			svc.accountOps.publishLargeRequestRoute(OpenAILargeRequestRoutingConfig{true, 32, []int64{10}})
			check(base, (64<<20)+1, 0, true)
			disjoint := WithAPIKeyGroupConstraint(base, &APIKey{AllowedAccountIDs: []int64{20}})
			check(disjoint, (64<<20)+1, 0, false)
			check(base, 32<<20, 10, false)
		})
	}
}

func TestOpenAIAccountBodyLimitOutbound(t *testing.T) {
	svc := &OpenAIGatewayService{}
	a := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Extra: map[string]any{OpenAIRequestBodyLimitMiBKey: 64}}
	ctx := svc.WithOpenAIHTTPBodyRouting(context.Background(), PlatformOpenAI, 1)
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "https://test.invalid/v1/responses", nil)
	req.ContentLength = 64 << 20
	require.NoError(t, checkOpenAIOutboundBody(req, a))
	req.ContentLength++
	_, err := svc.doOpenAIUpstream(req, "", a)
	require.ErrorIs(t, err, errOpenAIAccountBodyTooLarge)
	failure, ok := svc.handleOpenAIUpstreamTransportError(ctx, nil, a, err, false).(*UpstreamFailoverError)
	require.True(t, ok)
	require.Equal(t, http.StatusRequestEntityTooLarge, failure.ClientStatusCode)
	require.False(t, failure.ShouldReportAccountScheduleFailure())
	require.False(t, failure.RetryableOnSameAccount)
}
