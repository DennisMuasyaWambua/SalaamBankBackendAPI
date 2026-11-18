package services

// What the price models cannot declare: the index that makes "the price for
// this security on this date" a single row, and the shape rules behind it.
//
// Same reasoning as ledger_schema.go. The price service is one way into these
// tables; a feed loader written in a hurry, or a psql session fixing a figure
// by hand, is another. The rule that matters most here — one active price per
// security, date and type — is the one a valuation silently depends on, so it
// belongs in the database rather than only in IngestPrices.

import "log/slog"

func ensurePriceSchema() {
	for _, statement := range priceSchemaStatements() {
		if err := DB.Exec(statement.sql).Error; err != nil {
			slog.Error("Could not apply a price schema rule",
				"rule", statement.name, "error", err)
		}
	}
}

func priceSchemaStatements() []schemaStatement {
	return []schemaStatement{
		// One active price per security, date and type. Partial, because the
		// superseded rows are deliberately kept and there may be any number
		// of them behind the live figure.
		//
		// Note the source is not in the key: two feeds disagreeing about the
		// same close is not two prices, it is a conflict, and the second one
		// in supersedes the first so there is always exactly one figure a
		// valuation can read.
		{"one active price per security, date and type", `
CREATE UNIQUE INDEX IF NOT EXISTS uq_price_active
    ON prices (security_id, price_date, price_type)
    WHERE status = 'ACTIVE'`},

		// The chain is only meaningful one way round: a superseded row points
		// at its replacement, an active row points at nothing.
		{"only a superseded price names a replacement", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_price_supersede_shape') THEN
        ALTER TABLE prices
            ADD CONSTRAINT ck_price_supersede_shape
            CHECK ((status = 'SUPERSEDED') = (superseded_by_price_id IS NOT NULL));
    END IF;
END $$`},
		{"a price is not negative", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_price_unsigned') THEN
        ALTER TABLE prices ADD CONSTRAINT ck_price_unsigned CHECK (price >= 0);
    END IF;
END $$`},
		// A hand-typed price is the one kind that carries authority from
		// outside the feed, so the row has to name the request that granted
		// it. Without this a MANUAL_OVERRIDE could be inserted with no
		// approval behind it, which is the whole thing the override flow
		// exists to prevent.
		{"an override price names its approval", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_price_override_has_request') THEN
        ALTER TABLE prices
            ADD CONSTRAINT ck_price_override_has_request
            CHECK (source <> 'MANUAL_OVERRIDE' OR override_request_id IS NOT NULL);
    END IF;
END $$`},

		// The separation, in the database as well as the service. An approved
		// or rejected override decided by the person who asked for it is the
		// one state this table must never be able to hold.
		{"an override is not decided by its requester", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_override_maker_not_checker') THEN
        ALTER TABLE price_override_requests
            ADD CONSTRAINT ck_override_maker_not_checker
            CHECK (decided_by_user_id IS NULL
                   OR decided_by_user_id <> requested_by_user_id);
    END IF;
END $$`},
		{"a decided override records who and when", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_override_decision_shape') THEN
        ALTER TABLE price_override_requests
            ADD CONSTRAINT ck_override_decision_shape
            CHECK ((state = 'PENDING')
                   = (decided_by_user_id IS NULL AND decided_at IS NULL));
    END IF;
END $$`},
		// The reason is the record an inspector reads. Enforced in the
		// service with a readable message; repeated here for the path that
		// did not go through it.
		{"an override carries a reason", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_override_reason_length') THEN
        ALTER TABLE price_override_requests
            ADD CONSTRAINT ck_override_reason_length CHECK (length(reason) >= 20);
    END IF;
END $$`},

		// One override awaiting a decision per price. Two people asking for
		// different figures for the same close, both pending, would make the
		// approval order decide the valuation.
		{"one pending override per price", `
CREATE UNIQUE INDEX IF NOT EXISTS uq_override_one_pending
    ON price_override_requests (security_id, price_date, price_type)
    WHERE state = 'PENDING'`},

		{"a benchmark level is not negative", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_benchmark_level_unsigned') THEN
        ALTER TABLE benchmark_levels
            ADD CONSTRAINT ck_benchmark_level_unsigned CHECK (level >= 0);
    END IF;
END $$`},
		{"a staleness window is a sane number of days", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_staleness_window') THEN
        ALTER TABLE price_staleness_rules
            ADD CONSTRAINT ck_staleness_window
            CHECK (max_age_business_days BETWEEN 0 AND 400
                   AND severity IN ('HARD','SOFT'));
    END IF;
END $$`},
	}
}
