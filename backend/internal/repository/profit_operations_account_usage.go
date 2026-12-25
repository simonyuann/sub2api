package repository

import (
	"context"
	"database/sql"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/billingcurrency"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func readAccountUsageProfit(ctx context.Context, tx *sql.Tx, f service.UpstreamOperationsFilter) (*service.ProfitOperationsSnapshot, error) {
	if err := accountUsageReady(ctx, tx, f.From, f.Until); err != nil {
		return nil, err
	}
	raw, err := profitOperationsAccounts(ctx, tx, f)
	if err != nil {
		return nil, err
	}
	observed, err := service.ProfitKeySpendJSON(ctx)
	if err != nil {
		return nil, err
	}
	currency := "USD"
	if billingcurrency.Enabled() {
		currency = "CNY"
	}
	size, offset := f.PageSize, (f.Page-1)*f.PageSize
	if service.CollectProfitRows(ctx) {
		size, offset = 10001, 0
	}
	// sort and direction are allowlisted by NormalizeProfitOperationsFilter.
	q := financialWindowBounds + `, cfg AS (
 SELECT c.*,l.provider_id,l.revision AS link_revision,b.revision AS binding_revision,
        CASE WHEN $14::boolean AND p.auth_mode='key_probe' AND p.site_type='sub2api' AND c.account_type='apikey'
             THEN l.cny_per_unit END AS unit_price, l.cost_mode,a.extra->'image_purchase_prices' AS image_prices,
        c.account_type<>'gateway' AND a.extra->>'token_procurement_basis'='standard_charge' AS standard_tokens
 FROM jsonb_to_recordset($4::jsonb) AS c(id bigint,name text,key text,channel_id bigint,channel_name text,channel_code text,
 channel_remark text,assignment text,schedulable boolean,concurrency integer,status text,deleted boolean,cost_basis text,multiplier numeric,account_type text)
 LEFT JOIN accounts a ON a.id=c.id
 LEFT JOIN upstream_channel_bindings b ON b.account_id=c.id AND b.channel_id=c.channel_id
 LEFT JOIN provider_profit_links l ON l.channel_id=b.channel_id
 LEFT JOIN mature_providers p ON p.id=l.provider_id
), native_accounts AS (
 SELECT id FROM cfg WHERE unit_price IS NOT NULL AND NOT deleted AND ($3::bigint=0 OR id=$3)
   AND ($7::bigint=0 OR channel_id=$7) AND ($8='' OR key=$8)
), old_buckets AS (
 SELECT bucket FROM account_profit_legacy_buckets,bounds WHERE bucket>=lo AND bucket<hi
 UNION SELECT DISTINCT r.bucket FROM account_usage_financial_rollups r
 LEFT JOIN cfg c ON c.id=r.account_id CROSS JOIN bounds
 WHERE bucket>=lo AND bucket<hi AND ($3::bigint=0 OR r.account_id=$3)
   AND (procurement_source IS NULL OR procurement_source='account' OR
        (c.standard_tokens AND token_basis_projected IS NOT TRUE AND procurement_source IN ('legacy_rate','snapshot','legacy_token_debit')))
), facts AS (
 SELECT account_id,group_id,model,public_model,upstream_model,requests,standard_charge,user_charge,account_charge,procurement_source,procurement_amount,image_quantities,standard_token_amount,NULL::numeric AS request_fx
 FROM account_usage_financial_rollups,bounds WHERE NOT EXISTS (SELECT FROM native_accounts n WHERE n.id=account_id) AND bucket>=lo AND bucket<hi AND procurement_source IS NOT NULL AND NOT EXISTS (SELECT 1 FROM old_buckets b WHERE b.bucket=account_usage_financial_rollups.bucket) AND ($3::bigint=0 OR account_id=$3)
 UNION ALL
 SELECT e.account_id,e.group_id,e.model,e.public_model,e.upstream_model,e.requests,e.standard_charge,e.user_charge,e.account_charge,e.procurement_source,e.procurement_amount,e.image_quantities,e.standard_token_amount,NULL::numeric
 FROM (SELECT $1::timestamptz AS start_at,lo AS end_at FROM bounds UNION ALL
       SELECT GREATEST(lo,hi),$2::timestamptz FROM bounds UNION ALL
       SELECT bucket,bucket+interval '5 minutes' FROM old_buckets) ranges
 JOIN account_profit_events e ON e.created_at>=start_at AND e.created_at<end_at WHERE ($3::bigint=0 OR e.account_id=$3)
 AND NOT EXISTS (SELECT FROM native_accounts n WHERE n.id=e.account_id)
 UNION ALL
 -- Rollups do not retain the individual transaction FX rates. Read just
 -- the explicitly priced accounts from the ledger, once per request.
 SELECT e.account_id,e.group_id,e.model,e.public_model,e.upstream_model,e.requests,e.standard_charge,e.user_charge,e.account_charge,e.procurement_source,e.procurement_amount,e.image_quantities,e.standard_token_amount,
        CASE WHEN e.billing_currency='CNY' AND e.fx_rate>0 THEN e.fx_rate WHEN e.billing_currency='USD' THEN 1 END
 FROM native_accounts n JOIN account_profit_events e ON e.account_id=n.id AND e.created_at>=$1 AND e.created_at<$2
), priced AS (
 SELECT f.*,c.standard_tokens,COALESCE(c.key,'unknown:account_missing') AS upstream_key,c.name AS account_name,c.channel_id,c.channel_name,c.channel_code,
 c.channel_remark,c.assignment,CASE $5 WHEN 'public' THEN public_model WHEN 'recorded' THEN model ELSE COALESCE(upstream_model,'(unknown upstream model)') END AS model_key,
 CASE WHEN c.unit_price IS NOT NULL AND NOT c.deleted AND procurement_source IN ('legacy_rate','snapshot','snapshot_standard')
      THEN c.unit_price/NULLIF(f.request_fx,0) ELSE 1 END *
 CASE WHEN procurement_source='legacy_token_debit' AND c.standard_tokens THEN standard_token_amount
      WHEN procurement_source='snapshot' AND c.standard_tokens AND standard_token_amount IS NOT NULL THEN standard_token_amount
      WHEN procurement_source='legacy_rate' AND c.cost_basis='current_saved_multiplier' THEN
        (CASE WHEN c.standard_tokens THEN COALESCE(standard_token_amount,procurement_amount) ELSE procurement_amount END)*c.multiplier
      WHEN procurement_source='legacy_image_account' AND NULLIF(c.image_prices,'{}'::jsonb) IS NULL THEN account_charge
      WHEN procurement_source IN ('legacy_image','legacy_image_account') AND c.account_type<>'gateway' THEN profit_image_amount(image_quantities,c.image_prices)*requests
      WHEN procurement_source NOT IN ('legacy_rate','legacy_image','legacy_image_account') THEN procurement_amount END AS procurement_cost
 FROM facts f LEFT JOIN cfg c ON c.id=f.account_id
 WHERE ($6::bigint=0 OR f.group_id=$6) AND ($7::bigint=0 OR c.channel_id=$7) AND ($8='' OR COALESCE(c.key,'unknown:account_missing')=$8)
 -- Retain aliases of a selected upstream model for the coverage check.
 AND ($9='' OR CASE $5 WHEN 'public' THEN public_model WHEN 'recorded' THEN model ELSE upstream_model END=$9
      OR (c.unit_price IS NOT NULL AND upstream_model=$9))
),
-- A provider aggregate replaces the estimates at its own grain, never
-- individual charges. Settled rows win. Never split costs across aliases.
observations AS (
 SELECT c.id,c.key,c.name,c.channel_id,c.channel_name,c.channel_code,c.channel_remark,c.assignment,
        v.model AS remote_model,v.amount*c.unit_price AS actual,v.requests AS upstream_requests
 FROM jsonb_to_recordset($13::jsonb) AS v(account_id bigint,provider_id bigint,channel_id bigint,revision bigint,binding_revision bigint,model text,amount numeric,requests bigint)
 JOIN cfg c ON c.id=v.account_id AND c.provider_id=v.provider_id AND c.channel_id=v.channel_id AND c.link_revision=v.revision AND c.binding_revision=v.binding_revision
 WHERE c.unit_price>0 AND c.cost_mode='wallet' AND NOT c.deleted AND $6=0
   AND ($3=0 OR c.id=$3) AND ($7=0 OR c.channel_id=$7) AND ($8='' OR c.key=$8)
   AND (($10='model' OR $9<>'')=(v.model<>'')) AND ($9='' OR v.model=$9)
   AND ($9='' OR EXISTS (SELECT 1 FROM priced e WHERE e.account_id=c.id AND e.model_key=$9))
   AND NOT EXISTS (SELECT 1 FROM priced e WHERE e.account_id=c.id AND
       (e.procurement_source='settled' OR (v.model<>'' AND (e.model_key=v.model OR e.upstream_model=v.model)
         AND e.model_key IS DISTINCT FROM e.upstream_model)))
), combined AS (
 SELECT f.account_id,f.upstream_key,f.account_name,f.channel_id,f.channel_name,f.channel_code,f.channel_remark,f.assignment,
        f.model_key,f.requests,f.standard_charge,f.user_charge,f.procurement_source,f.procurement_cost,f.standard_tokens,f.standard_token_amount,
        0::bigint AS upstream_requests
 FROM priced f WHERE ($9='' OR f.model_key=$9) AND NOT EXISTS(SELECT 1 FROM observations o WHERE o.id=f.account_id AND (o.remote_model='' OR o.remote_model=f.model_key))
 UNION ALL
 SELECT o.id,o.key,o.name,o.channel_id,o.channel_name,o.channel_code,o.channel_remark,o.assignment,o.remote_model,
        COALESCE(sum(f.requests),0),COALESCE(sum(f.standard_charge),0),COALESCE(sum(f.user_charge),0),'key_usage',o.actual,false,NULL::numeric,o.upstream_requests
 FROM observations o LEFT JOIN priced f ON f.account_id=o.id AND (o.remote_model='' OR o.remote_model=f.model_key)
 GROUP BY o.id,o.key,o.name,o.channel_id,o.channel_name,o.channel_code,o.channel_remark,o.assignment,o.remote_model,o.actual,o.upstream_requests
), named AS (
 SELECT *, CASE $10 WHEN 'upstream' THEN upstream_key WHEN 'account' THEN account_id::text ELSE model_key END AS key,
 CASE $10 WHEN 'upstream' THEN COALESCE(NULLIF(channel_name,''),upstream_key)
 WHEN 'account' THEN COALESCE(account_name,'Deleted account')||' #'||account_id::text ELSE model_key END AS name FROM combined
), totals AS (
 SELECT grouping(key) AS is_total,key,max(name) AS name,COALESCE(sum(requests),0) AS requests,
 COALESCE(sum(standard_charge),0) AS standard_charge,COALESCE(sum(user_charge),0) AS request_income,CASE WHEN count(*)=0 THEN 0 ELSE sum(procurement_cost) END AS upstream_cost,
 CASE WHEN count(*)=0 THEN 0 ELSE sum(user_charge-procurement_cost) END AS gross_profit,
 sum(user_charge-procurement_cost)/NULLIF(sum(user_charge) FILTER(WHERE procurement_cost IS NOT NULL),0) AS gross_margin,
 COALESCE(sum(requests) FILTER(WHERE procurement_cost IS NOT NULL),0) AS cost_covered_requests,
 COALESCE(sum(requests) FILTER(WHERE procurement_cost IS NULL),0) AS unknown_cost_requests,
 COALESCE(sum(user_charge) FILTER(WHERE procurement_cost IS NULL),0) AS unknown_cost_income,
 COALESCE(sum(procurement_cost) FILTER(WHERE procurement_source='settled'),0) AS covered_reconciled_cost,
 COALESCE(sum(procurement_cost) FILTER(WHERE procurement_source NOT IN ('settled','key_usage')),0) AS covered_estimated_cost,
 COALESCE(sum(procurement_cost) FILTER(WHERE procurement_source='key_usage'),0) AS key_usage_cost,
 COALESCE(sum(upstream_requests),0) AS key_usage_requests,
 COALESCE(sum(requests) FILTER(WHERE procurement_source='key_usage'),0) AS key_local_requests,
 COALESCE(sum(requests) FILTER(WHERE procurement_source NOT IN ('settled','key_usage') AND procurement_cost IS NOT NULL),0) AS estimated_requests,
 COALESCE(sum(requests) FILTER(WHERE procurement_source='settled'),0) AS reconciled_requests,
 COALESCE(sum(requests) FILTER(WHERE (procurement_source IN ('legacy_rate','legacy_image') OR
   (procurement_source IN ('snapshot','legacy_token_debit') AND standard_tokens AND standard_token_amount IS NOT NULL)) AND procurement_cost IS NOT NULL),0) AS current_config_requests,
 'procurement_coverage' AS cost_source,CASE WHEN $10='upstream' THEN max(channel_id) END AS channel_id,
 max(channel_code) AS channel_code,max(channel_remark) AS channel_remark,max(assignment) AS assignment
 FROM named GROUP BY GROUPING SETS ((key),())
), members AS (
 SELECT * FROM cfg c WHERE NOT deleted AND ($7::bigint=0 OR channel_id=$7) AND ($8='' OR key=$8)
 AND ($6::bigint=0 OR EXISTS(SELECT 1 FROM account_groups ag WHERE ag.account_id=c.id AND ag.group_id=$6))
), catalog AS (SELECT key,max(channel_id) AS channel_id,COALESCE(NULLIF(max(channel_name),''),key) AS name,count(*) AS accounts FROM members GROUP BY key)
 SELECT jsonb_build_object('basis','account_usage','summary',(SELECT to_jsonb(t)-'is_total' FROM totals t WHERE is_total=1),
 'total',(SELECT count(*) FROM totals WHERE is_total=0),
 'rows',COALESCE((SELECT jsonb_agg(to_jsonb(t)-'is_total' ORDER BY ` + f.Sort + ` ` + f.Direction + ` NULLS LAST,key) FROM (
 SELECT * FROM totals WHERE is_total=0 ORDER BY ` + f.Sort + ` ` + f.Direction + ` NULLS LAST,key LIMIT $11 OFFSET $12)t),'[]'),
 'catalog_total',(SELECT count(*) FROM catalog),'catalog',COALESCE((SELECT jsonb_agg(to_jsonb(c) ORDER BY key) FROM (SELECT * FROM catalog ORDER BY key LIMIT $11 OFFSET $12)c),'[]'),
 'member_total',(SELECT count(*) FROM members),'members',COALESCE((SELECT jsonb_agg(to_jsonb(m) ORDER BY id) FROM (SELECT id,name FROM members ORDER BY id LIMIT $11 OFFSET $12)m),'[]'),
 'accounts','[]'::jsonb,'account_details_limit',0)`
	out := &service.ProfitOperationsSnapshot{UpstreamOperationsSnapshot: service.UpstreamOperationsSnapshot{
		Scope: f, QueriedAt: time.Now().UTC(), Attribution: "current_account_channel",
		Quality: service.ChannelOperationsSection{Status: "not_requested"}, Errors: service.ChannelOperationsSection{Status: "not_requested"},
	}, Currency: currency}
	err = tx.QueryRowContext(ctx, q, f.From, f.Until, f.AccountID, string(raw), f.ModelScope, f.GroupID, f.ChannelID, f.Upstream, f.Model, f.Dimension, size, offset, observed, billingcurrency.Enabled()).Scan(&out.Usage)
	return out, err
}
