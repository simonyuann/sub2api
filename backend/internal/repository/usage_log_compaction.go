package repository

import (
	"context"
	"database/sql"
	"errors"
)

// Look at the latest summary first. Filtering by account mode before LIMIT
// would incorrectly pin a session after a newer compatible summary was made.
func (r *usageLogRepository) IsolatedOpenAICompactionOwner(ctx context.Context, userID, keyID, groupID int64, sessionID string) (int64, error) {
	const query = `
SELECT last_compaction.account_id
FROM (
    SELECT account_id FROM usage_logs
    WHERE api_key_id = $1 AND user_id = $2 AND COALESCE(group_id, 0) = $3 AND session_id = $4
      AND (native_compaction_v2 OR inbound_endpoint IN ('/v1/responses/compact', '/responses/compact'))
    ORDER BY created_at DESC, id DESC LIMIT 1
) last_compaction
JOIN accounts a ON a.id = last_compaction.account_id
WHERE a.platform = 'openai' AND a.extra->>'openai_compact_mode' = 'force_off'`
	var owner int64
	err := scanSingleRow(ctx, r.sql, query, []any{keyID, userID, groupID, sessionID}, &owner)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return owner, err
}
