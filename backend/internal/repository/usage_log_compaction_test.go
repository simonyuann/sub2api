package repository

import (
	"context"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestIsolatedOpenAICompactionOwner(t *testing.T) {
	db, mock := newSQLMock(t)
	r := newUsageLogRepositoryWithSQL(nil, db)
	const pattern = `(?s)SELECT last_compaction.account_id.*api_key_id = \$1 AND user_id = \$2 AND COALESCE\(group_id, 0\) = \$3 AND session_id = \$4.*native_compaction_v2.*ORDER BY created_at DESC, id DESC LIMIT 1.*JOIN accounts.*openai_compact_mode.*force_off`
	expect := func() *sqlmock.ExpectedQuery {
		return mock.ExpectQuery(pattern).WithArgs(int64(123), int64(7), int64(4), "thread")
	}
	lookup := func() (int64, error) {
		return r.IsolatedOpenAICompactionOwner(context.Background(), 7, 123, 4, "thread")
	}
	expect().WillReturnRows(sqlmock.NewRows([]string{"account_id"}).AddRow(210))
	id, err := lookup()
	require.NoError(t, err)
	require.Equal(t, int64(210), id)
	expect().WillReturnRows(sqlmock.NewRows([]string{"account_id"}))
	id, err = lookup()
	require.NoError(t, err)
	require.Zero(t, id)
	failed := errors.New("lookup failed")
	expect().WillReturnError(failed)
	_, err = lookup()
	require.ErrorIs(t, err, failed)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestCompactionSchedulingSnapshotHonorsForceOff(t *testing.T) {
	full := service.Account{ID: 210, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Extra: map[string]any{
		"openai_compact_mode":        service.OpenAICompactModeForceOff,
		"openai_compact_supported":   true,
		"openai_responses_supported": true,
	}}
	snapshot := buildSchedulerMetadataAccount(full)
	require.Equal(t, service.OpenAICompactModeForceOff, snapshot.GetOpenAICompactMode())
	require.False(t, snapshot.AllowsOpenAICompact())
	require.False(t, snapshot.SupportsOpenAIEndpointCapability(service.OpenAIEndpointCapabilityResponsesCompact))
	require.True(t, snapshot.SupportsOpenAIEndpointCapability(service.OpenAIEndpointCapabilityResponses))
	full.Extra["openai_compact_mode"] = service.OpenAICompactModeAuto
	full.Extra["openai_compact_supported"] = false
	snapshot = buildSchedulerMetadataAccount(full)
	require.False(t, snapshot.AllowsOpenAICompact())
	require.True(t, snapshot.SupportsOpenAIEndpointCapability(service.OpenAIEndpointCapabilityResponsesCompact))
}

func TestOpenAIAccountBodyLimitSnapshot(t *testing.T) {
	full := service.Account{ID: 1, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Extra: map[string]any{service.OpenAIRequestBodyLimitMiBKey: float64(64)}}
	snapshot := buildSchedulerMetadataAccount(full)
	require.Equal(t, float64(64), snapshot.Extra[service.OpenAIRequestBodyLimitMiBKey])
}
