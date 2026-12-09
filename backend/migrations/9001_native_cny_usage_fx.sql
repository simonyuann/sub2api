-- Preserve the actual currency and FX snapshot used for each billed request.
ALTER TABLE usage_logs ADD COLUMN IF NOT EXISTS billing_currency varchar(3) NOT NULL DEFAULT 'USD';
ALTER TABLE usage_logs ADD COLUMN IF NOT EXISTS fx_rate numeric(20,10) NOT NULL DEFAULT 1;
