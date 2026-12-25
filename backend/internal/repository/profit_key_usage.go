package repository

import (
	"context"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Resolve members from persisted links only. Decline a reused key if another
// account also used it in this window or if two live probe bindings claim it.
func (r *channelRepository) ProfitKeyTargets(ctx context.Context, f service.UpstreamOperationsFilter) ([]service.ProfitKeyTarget, error) {
	rows, err := r.db.QueryContext(ctx, `
 SELECT a.id,l.channel_id,p.id,l.revision,b.revision,p.base_url
 FROM provider_profit_links l JOIN mature_providers p ON p.id=l.provider_id
 JOIN upstream_channel_bindings b ON b.channel_id=l.channel_id
 JOIN accounts a ON a.id=b.account_id
 WHERE p.site_type='sub2api' AND p.auth_mode='key_probe' AND l.cost_mode='wallet' AND l.cny_per_unit>0
 AND a.type='apikey' AND a.deleted_at IS NULL AND a.status='active' AND a.schedulable
 AND a.extra->>'upstream_billing_probe_enabled'='true'
 AND ($1::bigint=0 OR l.channel_id=$1) AND ($2::bigint=0 OR a.id=$2)
 AND a.created_at<$4 AND a.created_at < $3::timestamptz+interval '1 day'
 AND NOT EXISTS (
  SELECT 1 FROM accounts other
  WHERE other.id<>a.id AND other.type='apikey' AND other.credentials->>'api_key'=a.credentials->>'api_key'
  AND (EXISTS (SELECT 1 FROM usage_logs u WHERE u.account_id=other.id AND u.created_at>=$3 AND u.created_at<$4)
       OR (other.deleted_at IS NULL AND other.status='active' AND other.schedulable
           AND EXISTS (SELECT 1 FROM upstream_channel_bindings b2 WHERE b2.account_id=other.id AND b2.channel_id IS NOT NULL)))
 )
 ORDER BY a.id LIMIT 64`, f.ChannelID, f.AccountID, f.From, f.Until)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []service.ProfitKeyTarget
	for rows.Next() {
		var v service.ProfitKeyTarget
		if err = rows.Scan(&v.AccountID, &v.ChannelID, &v.ProviderID, &v.Revision, &v.BindingRevision, &v.Site); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
