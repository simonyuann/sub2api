-- Only successful summary-producing turns are needed for historical routing.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_usage_logs_compaction_session_owner
    ON usage_logs (api_key_id, session_id, created_at DESC, id DESC)
    WHERE native_compaction_v2 OR inbound_endpoint IN ('/v1/responses/compact', '/responses/compact');
