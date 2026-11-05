package services

// What the asset-class profit-share model cannot declare: the status enum
// and the percentage range a proposal depends on.

import "log/slog"

func ensureAssetClassProfitShareSchema() {
	for _, statement := range assetClassProfitShareSchemaStatements() {
		if err := DB.Exec(statement.sql).Error; err != nil {
			slog.Error("Could not apply an asset-class profit-share schema rule",
				"rule", statement.name, "error", err)
		}
	}
}

func assetClassProfitShareSchemaStatements() []schemaStatement {
	return []schemaStatement{
		{"a profit-share proposal is pending, approved or rejected", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_assetclass_profitshare_status') THEN
        ALTER TABLE asset_class_profit_shares
            ADD CONSTRAINT ck_assetclass_profitshare_status
            CHECK (status IN ('PENDING','APPROVED','REJECTED'));
    END IF;
END $$`},
		{"a profit-share split is a percentage", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_assetclass_profitshare_pct') THEN
        ALTER TABLE asset_class_profit_shares
            ADD CONSTRAINT ck_assetclass_profitshare_pct
            CHECK (client_share_pct >= 0 AND client_share_pct <= 100);
    END IF;
END $$`},
		{"a profit-share proposal names its effective month", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_assetclass_profitshare_month') THEN
        ALTER TABLE asset_class_profit_shares
            ADD CONSTRAINT ck_assetclass_profitshare_month
            CHECK (effective_from ~ '^\d{4}-\d{2}$');
    END IF;
END $$`},
	}
}
