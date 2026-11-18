package services

// What the pre-trade models cannot declare: the reference sequence and the
// shape rules a check or a suitability cell depends on. Sprint 8 of
// docs/PHASE_3_4_SPEC.md.

import "log/slog"

func ensurePreTradeSchema() {
	for _, statement := range preTradeSchemaStatements() {
		if err := DB.Exec(statement.sql).Error; err != nil {
			slog.Error("Could not apply a pre-trade schema rule",
				"rule", statement.name, "error", err)
		}
	}
}

func preTradeSchemaStatements() []schemaStatement {
	return []schemaStatement{
		{"pre-trade check reference sequence",
			`CREATE SEQUENCE IF NOT EXISTS pre_trade_check_seq START 1`},
		{"a pre-trade check carries its inputs hash", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_pretrade_inputs_hash') THEN
        ALTER TABLE pre_trade_checks
            ADD CONSTRAINT ck_pretrade_inputs_hash CHECK (length(snapshot_sha256) = 64);
    END IF;
END $$`},
		{"a pre-trade check names a real side", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_pretrade_side') THEN
        ALTER TABLE pre_trade_checks
            ADD CONSTRAINT ck_pretrade_side CHECK (side IN ('BUY','SELL'));
    END IF;
END $$`},
		{"a pre-trade check's outcomes are one of three", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_pretrade_outcomes') THEN
        ALTER TABLE pre_trade_checks
            ADD CONSTRAINT ck_pretrade_outcomes
            CHECK (suitability_outcome IN ('PASS','WARN','BLOCK')
                   AND overall_outcome IN ('PASS','WARN','BLOCK'));
    END IF;
END $$`},
		{"a suitability cell is one of three", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_suitability_outcome') THEN
        ALTER TABLE suitability_rules
            ADD CONSTRAINT ck_suitability_outcome CHECK (outcome IN ('PASS','WARN','BLOCK'));
    END IF;
END $$`},
	}
}
