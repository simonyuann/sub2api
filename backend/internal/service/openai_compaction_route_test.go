package service

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type compactionHistoryStub struct {
	UsageLogRepository
	user, key, group, owner int64
	session                 string
	reads                   int
	err                     error
}

func (h *compactionHistoryStub) IsolatedOpenAICompactionOwner(_ context.Context, userID, keyID, groupID int64, session string) (int64, error) {
	h.reads++
	h.user, h.key, h.group, h.session = userID, keyID, groupID, session
	return h.owner, h.err
}

func TestCompactionRouteSignals(t *testing.T) {
	for _, tt := range []struct {
		name, body        string
		generate, history bool
	}{
		{"normal", `{"input":"explain compaction_trigger"}`, false, false},
		{"reasoning", `{"input":[{"type":"reasoning","encrypted_content":"abc"}]}`, false, false},
		{"trigger", `{"input":[{"type":"compaction_trigger"}]}`, true, false},
		{"escaped", `{"input":[{"type":"\u0063ompaction_trigger"}]}`, true, false},
		{"automatic", `{"context_management":[{"type":"compaction","compact_threshold":1024}]}`, true, false},
		{"ws", `{"type":"response.create","response":{"input":[{"type":"compaction_trigger"}]}}`, true, false},
		{"replay", `{"input":[{"type":"compaction","encrypted_content":"opaque"}]}`, false, true},
		{"plain", `{"input":[{"type":"compaction_summary","content":"plain"}]}`, false, false},
		{"recompact", `{"input":[{"type":"compaction_summary","encrypted_content":"opaque"},{"type":"compaction_trigger"}]}`, true, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			gen, hist := openAICompactionSignals([]byte(tt.body))
			require.Equal(t, tt.generate, gen)
			require.Equal(t, tt.history, hist)
		})
	}
}

func TestCompactionRouteScopedHistory(t *testing.T) {
	h := &compactionHistoryStub{owner: 210}
	svc := &OpenAIGatewayService{usageLogRepo: h}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	group := int64(4)
	key := &APIKey{ID: 12, UserID: 7, GroupID: &group}
	ctx := context.Background()
	body := []byte(`{"input":[{"type":"compaction","encrypted_content":"opaque"}]}`)
	// No inference from model, key alone or prompt cache key.
	_, err := svc.OpenAICompactionRoute(ctx, c, key, body, false)
	require.NoError(t, err)
	c.Request.Header.Set("session_id", "client-session")
	_, err = svc.OpenAICompactionRoute(ctx, c, key, []byte(`{"input":[{"type":"reasoning","encrypted_content":"opaque"}]}`), false)
	require.NoError(t, err)
	require.Zero(t, h.reads)
	r, err := svc.OpenAICompactionRoute(ctx, c, key, body, false)
	require.NoError(t, err)
	require.Equal(t, int64(7), h.user)
	require.Equal(t, int64(12), h.key)
	require.Equal(t, group, h.group)
	require.Equal(t, "client-session", h.session)
	require.True(t, r.Allows(&Account{ID: 210}))
	require.False(t, r.Allows(&Account{ID: 211}))
	c.Request.Header.Set("x-openai-subagent", "guardian")
	c.Request.Header.Set("x-codex-parent-thread-id", "parent")
	ctx = WithOpenAIGuardianParentAffinity(ctx, c, body, codexAutoReviewModel)
	_, err = svc.OpenAICompactionRoute(ctx, c, key, body, false)
	require.NoError(t, err)
	require.Equal(t, "parent", h.session)
	h.err = errors.New("storage down")
	_, err = svc.OpenAICompactionRoute(ctx, c, key, body, false)
	require.ErrorIs(t, err, h.err)
}

func TestCompactionRouteBothSchedulers(t *testing.T) {
	for _, advanced := range []bool{false, true} {
		t.Run(map[bool]string{false: "legacy", true: "advanced"}[advanced], func(t *testing.T) {
			resetOpenAIAdvancedSchedulerSettingCacheForTest()
			t.Cleanup(resetOpenAIAdvancedSchedulerSettingCacheForTest)
			off := Account{ID: 210, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 5,
				Extra: map[string]any{"openai_compact_mode": OpenAICompactModeForceOff, "openai_responses_supported": true}}
			other := Account{ID: 211, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 5,
				Extra: map[string]any{"openai_compact_supported": false}}
			backup := other
			backup.ID = 213
			group := int64(4)
			compact := OpenAIEndpointCapabilityResponsesCompact
			chat := OpenAIEndpointCapabilityChatCompletions
			old := OpenAICompactionRoute{ownerID: off.ID}
			gen := OpenAICompactionRoute{generate: true}
			for _, tc := range []struct {
				name    string
				route   OpenAICompactionRoute
				cap     OpenAIEndpointCapability
				sticky  int64
				exclude []int64
				want    int64
			}{
				{"ordinary", OpenAICompactionRoute{}, chat, 210, nil, 210},
				{"v2", OpenAICompactionRoute{}, compact, 210, []int64{213}, 211},
				{"ws_trigger", gen, chat, 210, []int64{211}, 213},
				{"no_fallback_to_disabled", gen, compact, 210, []int64{211, 213}, 0},
				{"isolated_old_history", old, chat, 211, nil, 210},
				{"isolated_owner_failed", old, chat, 211, []int64{210}, 0},
				{"old_history_cannot_recompact_elsewhere", old, compact, 210, nil, 0},
				{"other_accounts_can_switch", OpenAICompactionRoute{}, chat, 211, []int64{211, 210}, 213},
			} {
				t.Run(tc.name, func(t *testing.T) {
					s := newOpenAICompactionSchedulerTestService([]Account{off, other, backup}, advanced)
					ctx := tc.route.WithContext(context.Background())
					require.NoError(t, s.setStickySessionAccountID(ctx, &group, "session", tc.sticky, s.openAIWSSessionStickyTTL()))
					blocked := map[int64]struct{}{}
					for _, id := range tc.exclude {
						blocked[id] = struct{}{}
					}
					result, _, err := s.SelectAccountWithSchedulerForCapability(ctx, &group, "", "session", "gpt-6.3-astra", blocked, OpenAIUpstreamTransportAny, tc.cap, false, false, true)
					if tc.want == 0 {
						require.Error(t, err)
						require.Nil(t, result)
						return
					}
					require.NoError(t, err)
					require.NotNil(t, result)
					if result.ReleaseFunc != nil {
						defer result.ReleaseFunc()
					}
					require.Equal(t, tc.want, result.Account.ID)
				})
			}
		})
	}
}
