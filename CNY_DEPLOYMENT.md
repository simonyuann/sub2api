# Native RMB billing

This custom build keeps model catalogs and group model price cards in USD and uses CNY for balances, credits, billed cost components, account cost statistics and internal quota limits. The ledger currency is selected with BILLING_CURRENCY=CNY. USD-named legacy database fields retain their names for API compatibility; their monetary values are CNY after the one-time migration.

OpenAI group multiplier stays 0.3. DeepSeek stays 1 with explicit fixed peak price cards (including independent Pro pricing). Currency conversion happens once at the outer billing boundary. Search/media charges use the same request pricing time. The published exchange-rate history is persisted in /app/data/billing-fx.json; each usage log stores billing_currency and fx_rate. Updating FX does not revalue balances or past consumption.

The backend polls https://api.frankfurter.dev/v2/rate/usd/cny every five minutes. This is a latest published reference rate, not intraday trading data. Startup requires a verified live or persisted rate. A failed refresh preserves the previous verified quote. The frontend gets the same snapshot from GET /api/v1/billing/currency and uses it only for USD catalog display and model price editing. Ledger amounts are displayed directly as RMB.

Native RMB recharge credits the cash amount 1:1, disables extra fees/bonus tiers and rejects non-CNY payment methods. Existing provider connections and payment enablement are not changed. Payment provider credentials still need to be configured before online recharge can be used.

Before switching: stop the app, take a PostgreSQL custom-format dump and config backups, convert existing USD ledger balances/quotas/history at the chosen rate in one transaction, and clear the dedicated Redis cache. Preserve the original model USD prices and account/provider-native balance snapshots. The deployment script is /home/simon/deploy-sub2api-cny.py and refuses a second migration when the billing_currency marker is already CNY.

Tests: deterministic FX response validation, in-flight request FX pinning, failure fallback, fixed CNY display under changing FX, OpenAI discount, DeepSeek peak/off-peak fixed price cards including Pro, no double conversion, 10 CNY recharge credit and all usage-log insert SQL shapes.

Build with Dockerfile; run the deployment with the tested image sub2api-cny:20261015. Replacing this custom image with the upstream image removes native CNY billing; rebuild this source when upgrading.
