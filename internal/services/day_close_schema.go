package services

// The day lock's teeth, and the shape rules behind the reconciliation and
// mandate registers. Sprint 7.
//
// The trigger below is the point of this file. A service check can be
// bypassed by anything that does not call the service — a support script, a
// psql session, a job written next year — and the one rule a locked day rests
// on is that nothing lands on it afterwards. So it is enforced where it
// cannot be gone round.

import "log/slog"

func ensureDayCloseSchema() {
	for _, statement := range dayCloseSchemaStatements() {
		if err := DB.Exec(statement.sql).Error; err != nil {
			slog.Error("Could not apply a day-close schema rule",
				"rule", statement.name, "error", err)
		}
	}
}

func dayCloseSchemaStatements() []schemaStatement {
	return []schemaStatement{
		/* ---- The write guard -------------------------------------------- */

		// Refuses any line dated on or before the latest locked day.
		//
		// Reads the lock table on every insert, which sounds expensive and is
		// not: it is one indexed max() over a table with one row per business
		// day, and a posting already does far more work than that. The
		// alternative — caching the locked date in the application — would
		// mean a trigger that trusts something outside the database, which is
		// the thing this trigger exists not to do.
		{"day lock guard function", `
CREATE OR REPLACE FUNCTION assert_day_not_locked() RETURNS TRIGGER AS $$
DECLARE
    locked_through DATE;
BEGIN
    SELECT MAX(business_date) INTO locked_through
      FROM day_locks WHERE status = 'LOCKED';

    IF locked_through IS NOT NULL AND NEW.value_date <= locked_through THEN
        RAISE EXCEPTION
            'E_DAY_LOCKED: % is on or before %, which is locked',
            NEW.value_date, locked_through
            USING ERRCODE = 'raise_exception';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql`},
		{"lines refuse a locked date", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgname = 'trg_lines_day_lock') THEN
        CREATE TRIGGER trg_lines_day_lock
            BEFORE INSERT ON transaction_lines
            FOR EACH ROW EXECUTE FUNCTION assert_day_not_locked();
    END IF;
END $$`},

		/* ---- The lock itself -------------------------------------------- */

		// A locked day names who locked it. A lock with no name on it is not
		// a control.
		{"a locked day is attributed", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_day_locked_attributed') THEN
        ALTER TABLE day_locks
            ADD CONSTRAINT ck_day_locked_attributed
            CHECK (status <> 'LOCKED'
                   OR (locked_by_user_id IS NOT NULL AND locked_at IS NOT NULL));
    END IF;
END $$`},
		// A reopened day carries the approval and the reason that justified
		// it. This is the constraint that makes the reopening auditable
		// rather than merely logged.
		{"a reopened day is justified", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_day_reopen_justified') THEN
        ALTER TABLE day_locks
            ADD CONSTRAINT ck_day_reopen_justified
            CHECK (status <> 'REOPENED'
                   OR (reopen_request_id IS NOT NULL
                       AND length(btrim(coalesce(reopen_reason,''))) >= 20
                       AND reopened_by_user_id IS NOT NULL));
    END IF;
END $$`},
		{"a reopen request carries a reason", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_reopen_reason_length') THEN
        ALTER TABLE day_reopen_requests
            ADD CONSTRAINT ck_reopen_reason_length CHECK (length(btrim(reason)) >= 20);
    END IF;
END $$`},
		{"a reopen is not approved by its requester", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_reopen_maker_not_checker') THEN
        ALTER TABLE day_reopen_requests
            ADD CONSTRAINT ck_reopen_maker_not_checker
            CHECK (decided_by_user_id IS NULL
                   OR decided_by_user_id <> requested_by_user_id);
    END IF;
END $$`},
		// One request awaiting a decision per day. Two pending reopenings of
		// the same date would let the approval order decide which reason went
		// on the record.
		{"one pending reopen per day", `
CREATE UNIQUE INDEX IF NOT EXISTS uq_reopen_one_pending
    ON day_reopen_requests (business_date)
    WHERE state = 'PENDING'`},
		{"a gate result says which way it went", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_gate_severity') THEN
        ALTER TABLE day_close_gate_results
            ADD CONSTRAINT ck_gate_severity
            CHECK (severity IN ('HARD','SOFT') AND length(btrim(detail)) > 0);
    END IF;
END $$`},

		/* ---- Reconciliation --------------------------------------------- */

		// Conduct of Business regs 28 to 30, as a constraint. A trust
		// reconciliation signed by whoever prepared it is not evidence of
		// anything, and this is the state the table must not be able to hold.
		{"a reconciliation is not signed off by its preparer", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_recon_segregation') THEN
        ALTER TABLE reconciliations
            ADD CONSTRAINT ck_recon_segregation
            CHECK (signed_off_by_user_id IS NULL
                   OR signed_off_by_user_id <> prepared_by_user_id);
    END IF;
END $$`},
		{"a signed-off reconciliation records when", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_recon_signoff_shape') THEN
        ALTER TABLE reconciliations
            ADD CONSTRAINT ck_recon_signoff_shape
            CHECK ((status = 'SIGNED_OFF')
                   = (signed_off_by_user_id IS NOT NULL AND signed_off_at IS NOT NULL));
    END IF;
END $$`},
		// Closing a break needs a written resolution and a name. "Fixed"
		// explains nothing to whoever reads the file next year, which is why
		// the service asks for ten characters and this asks again.
		{"a closed break carries its resolution", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_break_resolution_required') THEN
        ALTER TABLE reconciliation_breaks
            ADD CONSTRAINT ck_break_resolution_required
            CHECK (status NOT IN ('RESOLVED','WRITTEN_OFF')
                   OR (length(btrim(coalesce(resolution_note,''))) >= 10
                       AND resolved_by_user_id IS NOT NULL));
    END IF;
END $$`},
		// The index the day-close gate reads. Partial, because the open
		// breaks are the only ones anybody queries for.
		{"open breaks are indexed", `
CREATE INDEX IF NOT EXISTS idx_breaks_open
    ON reconciliation_breaks (status)
    WHERE status IN ('OPEN','INVESTIGATING')`},
		{"a statement line is signed, not unsigned", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_statement_line_matched_shape') THEN
        ALTER TABLE bank_statement_lines
            ADD CONSTRAINT ck_statement_line_matched_shape
            CHECK (match_state <> 'UNMATCHED'
                   OR (matched_transaction_id IS NULL
                       AND matched_expected_income_id IS NULL));
    END IF;
END $$`},

		/* ---- Mandate rules ---------------------------------------------- */

		{"a mandate rule names its scope", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_mandate_rule_scope') THEN
        ALTER TABLE mandate_rules
            ADD CONSTRAINT ck_mandate_rule_scope
            CHECK ((scope = 'FIRM'      AND portfolio_id IS NULL AND fund_id IS NULL)
                OR (scope = 'FUND'      AND portfolio_id IS NULL AND fund_id IS NOT NULL)
                OR (scope = 'PORTFOLIO' AND portfolio_id IS NOT NULL AND fund_id IS NULL));
    END IF;
END $$`},
		// A rule with no threshold and no limit code to read one from cannot
		// be evaluated, and a rule that cannot be evaluated is a rule nobody
		// is actually applying.
		{"a mandate rule has something to test against", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_mandate_rule_threshold') THEN
        ALTER TABLE mandate_rules
            ADD CONSTRAINT ck_mandate_rule_threshold
            CHECK (rule_type = 'RESTRICTED_LIST'
                OR (limit_code IS NOT NULL AND limit_code <> '')
                OR (operator = 'BETWEEN' AND threshold_min IS NOT NULL
                    AND threshold_max IS NOT NULL)
                OR (operator <> 'BETWEEN'
                    AND (threshold_min IS NOT NULL OR threshold_max IS NOT NULL)));
    END IF;
END $$`},
		{"a mandate rule's period runs forwards", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_mandate_rule_period') THEN
        ALTER TABLE mandate_rules
            ADD CONSTRAINT ck_mandate_rule_period
            CHECK (effective_to IS NULL OR effective_to >= effective_from);
    END IF;
END $$`},
		// A rule can be evaluated pre-trade, post-trade or both, but a rule
		// that is neither is dead weight pretending to be a control.
		{"a mandate rule applies somewhere", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_mandate_rule_applies') THEN
        ALTER TABLE mandate_rules
            ADD CONSTRAINT ck_mandate_rule_applies
            CHECK (applies_pre_trade OR applies_post_trade);
    END IF;
END $$`},
		// One breach per rule, portfolio and date: a sweep run twice must not
		// raise the same breach twice.
		{"one breach per rule and date", `
CREATE UNIQUE INDEX IF NOT EXISTS uq_breach_rule_date
    ON mandate_breaches (mandate_rule_id, as_of, COALESCE(portfolio_id, '-'))`},
		{"a reviewed breach records who and why", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_breach_review_shape') THEN
        ALTER TABLE mandate_breaches
            ADD CONSTRAINT ck_breach_review_shape
            CHECK (status = 'OPEN'
                   OR (reviewed_by_user_id IS NOT NULL
                       AND length(btrim(coalesce(review_note,''))) >= 10));
    END IF;
END $$`},
	}
}
