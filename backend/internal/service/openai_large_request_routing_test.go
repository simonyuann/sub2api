//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestLargeRequestConfigAndSnapshot(t *testing.T) {
	ctx := context.Background()
	settings := &accountOpsSettingsStub{raw: `{"priority":6}`}
	ops := NewAccountOpsService(settings, nil, nil)
	ops.autoGroups = autoConfigGroups{}
	ops.accounts = &apiKeyFallbackAccounts{targets: []*Account{
		{ID: 20, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
		{ID: 30, Platform: PlatformOpenAI, Type: AccountTypeOAuth},
	}}
	svc := &OpenAIGatewayService{accountOps: ops}
	cfg, err := ops.GetOAuthAutoConfig(ctx)
	require.NoError(t, err)
	require.Equal(t, DefaultOpenAILargeRequestRoutingConfig(), cfg.OpenAILargeRequestRouting)
	require.Equal(t, ctx, svc.WithOpenAILargeRequestRouting(ctx, PlatformOpenAI, 33<<20))
	cfg.OpenAILargeRequestRouting = OpenAILargeRequestRoutingConfig{true, 32, []int64{30, 20}}
	saved, err := ops.SaveOAuthAutoConfig(ctx, cfg)
	require.NoError(t, err)
	reloaded, err := ops.GetOAuthAutoConfig(ctx)
	require.NoError(t, err)
	require.Equal(t, cfg.OpenAILargeRequestRouting, reloaded.OpenAILargeRequestRouting)
	require.Equal(t, []int64{30, 20}, saved.OpenAILargeRequestRouting.AccountIDs)
	for _, size := range []int{0, 32<<20 - 1, 32 << 20} {
		require.False(t, OpenAILargeRequestRouted(svc.WithOpenAILargeRequestRouting(ctx, PlatformOpenAI, size)))
	}
	require.False(t, OpenAILargeRequestRouted(svc.WithOpenAILargeRequestRouting(ctx, PlatformGrok, 33<<20)))
	inFlight := svc.WithOpenAILargeRequestRouting(ctx, PlatformOpenAI, 32<<20+1)
	require.True(t, OpenAILargeRequestRouted(inFlight))
	saved.OpenAILargeRequestRouting = OpenAILargeRequestRoutingConfig{true, 47, []int64{20}}
	_, err = ops.SaveOAuthAutoConfig(ctx, saved)
	require.NoError(t, err)
	require.False(t, OpenAILargeRequestRouted(svc.WithOpenAILargeRequestRouting(ctx, PlatformOpenAI, 47<<20)))
	newCtx := svc.WithOpenAILargeRequestRouting(ctx, PlatformOpenAI, 47<<20+1)
	a := &Account{ID: 30, Platform: PlatformOpenAI}
	require.True(t, accountAllowedByAPIKeyGroup(inFlight, a))
	require.False(t, accountAllowedByAPIKeyGroup(newCtx, a))
	settings.raw = "{"
	ops.refreshAutoConfig(ctx)
	require.True(t, OpenAILargeRequestRouted(svc.WithOpenAILargeRequestRouting(ctx, PlatformOpenAI, 48<<20)))
}

func TestLargeRequestRoutingScheduler(t *testing.T) {
	for _, advanced := range []string{"false", "true"} {
		t.Run("advanced="+advanced, func(t *testing.T) {
			t.Cleanup(resetOpenAIAdvancedSchedulerSettingCacheForTest)
			ctx, group := issue1081RoutingContext(t, true, []int64{1})
			accounts := []Account{
				issue1081RoutingAccount(10, 1, 1), issue1081RoutingAccount(20, 1, 2),
				issue1081RoutingAccount(30, 1, 3), issue1081RoutingAccount(40, 2, 4),
				issue1081RoutingAccount(50, 1, 5), issue1081RoutingAccount(60, 1, 6),
			}
			accounts[4].Schedulable = false
			accounts[5].Credentials["model_mapping"] = map[string]any{"other": "other"}
			cache := &schedulerTestGatewayCache{sessionBindings: map[string]int64{"openai:session": 10}}
			acquired := []int64{}
			cfg := &config.Config{}
			cfg.Gateway.Scheduling.LoadBatchEnabled = true
			svc := &OpenAIGatewayService{cfg: cfg, accountOps: NewAccountOpsService(nil, nil, nil), cache: cache,
				accountRepo:        schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: accounts}},
				rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService(advanced),
				concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{acquiredIDs: &acquired})}
			svc.accountOps.publishLargeRequestRoute(OpenAILargeRequestRoutingConfig{true, 32, []int64{20, 30, 40, 50, 60}})
			selectID := func(ctx context.Context, previous string, excluded map[int64]struct{}) int64 {
				t.Helper()
				got, _, err := svc.SelectAccountWithSchedulerForCapability(ctx, &group.ID, previous, "session", issue1081RoutingModel, excluded, OpenAIUpstreamTransportAny, OpenAIEndpointCapabilityChatCompletions, false, false, true)
				if err != nil {
					require.Nil(t, got)
					return 0
				}
				require.NotNil(t, got)
				if got.ReleaseFunc != nil {
					got.ReleaseFunc()
				}
				return got.Account.ID
			}
			large := svc.WithOpenAILargeRequestRouting(ctx, PlatformOpenAI, 32<<20+1)
			key := &APIKey{AllowedAccountIDs: []int64{10, 30}}
			restricted := WithAPIKeyGroupConstraint(large, key)
			require.Equal(t, int64(30), selectID(restricted, "", nil))
			require.Equal(t, []int64{10, 30}, key.AllowedAccountIDs)
			require.Equal(t, int64(20), selectID(large, "", map[int64]struct{}{30: {}}))
			require.Equal(t, int64(30), selectID(large, "", map[int64]struct{}{20: {}}))
			require.NoError(t, svc.BindStickySessionAfterProfitAdmission(large, &group.ID, "session", 30))
			require.Equal(t, int64(10), cache.sessionBindings["openai:session"])
			require.Empty(t, cache.deletedSessions)
			acquired = nil
			require.Zero(t, selectID(large, "", map[int64]struct{}{20: {}, 30: {}}))
			disjoint := WithAPIKeyGroupConstraint(ctx, &APIKey{AllowedAccountIDs: []int64{10}})
			require.Zero(t, selectID(svc.WithOpenAILargeRequestRouting(disjoint, PlatformOpenAI, 33<<20), "", nil))
			store := svc.getOpenAIWSStateStore()
			require.NoError(t, store.BindResponseAccount(ctx, group.ID, "resp_pinned", 10, time.Hour))
			require.Zero(t, selectID(large, "resp_pinned", nil))
			owner, err := store.GetResponseAccount(ctx, group.ID, "resp_pinned")
			require.NoError(t, err)
			require.Equal(t, int64(10), owner)
			require.Empty(t, acquired)
			require.Equal(t, int64(10), selectID(svc.WithOpenAILargeRequestRouting(ctx, PlatformOpenAI, 32<<20), "", nil))
			svc.accountOps.publishLargeRequestRoute(DefaultOpenAILargeRequestRoutingConfig())
			require.Equal(t, int64(10), selectID(svc.WithOpenAILargeRequestRouting(ctx, PlatformOpenAI, 33<<20), "", nil))
		})
	}
}
