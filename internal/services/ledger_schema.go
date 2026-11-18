package services

// The ledger's invariants, enforced by the database rather than only by the
// service that writes to it.
//
// AutoMigrate builds the columns and the ordinary indexes; it cannot express
// a deferred constraint trigger, a partial unique index, or a rule that
// refuses a DELETE. Those are applied here, after the tables exist, by
// statements that are safe to run on every boot — the house rule, since this
// repository keeps no migration files.
//
// Why the database and not just the service: the service is one way into
// these tables. A support script, a psql session, a future job written in a
// hurry — none of those go through PostTransaction, and the one rule the
// whole ledger rests on should not depend on everybody remembering to.

import (
	"log/slog"

	"gorm.io/gorm"
)

// ensureLedgerSchema applies everything the models cannot declare. Each
// statement is idempotent; the whole thing is a no-op on the second run.
func ensureLedgerSchema() {
	for _, statement := range ledgerSchemaStatements() {
		if err := DB.Exec(statement.sql).Error; err != nil {
			slog.Error("Could not apply a ledger schema rule",
				"rule", statement.name, "error", err)
		}
	}
}

type schemaStatement struct {
	name string
	sql  string
}

func ledgerSchemaStatements() []schemaStatement {
	return []schemaStatement{
		{"ledger reference sequence",
			`CREATE SEQUENCE IF NOT EXISTS ledger_reference_seq START 1`},
		{"ledger draft reference sequence",
			`CREATE SEQUENCE IF NOT EXISTS ledger_draft_reference_seq START 1`},
		{"cash flow reference sequence",
			`CREATE SEQUENCE IF NOT EXISTS cash_flow_reference_seq START 1`},

		// I1: every posted transaction balances in base currency.
		//
		// A CONSTRAINT TRIGGER deferred to COMMIT, because the lines of one
		// entry arrive as separate rows: checked per statement it would fire
		// on the first line and fail every time. Deferring it to the end of
		// the transaction is what lets it see the whole entry.
		{"balance check function", `
CREATE OR REPLACE FUNCTION ledger_assert_balanced() RETURNS TRIGGER AS $$
DECLARE
    debits   numeric(26,8);
    credits  numeric(26,8);
    legs     integer;
    kind     text;
    unbalanced_currency text;
BEGIN
    SELECT COALESCE(SUM(CASE WHEN side = 'DEBIT'  THEN base_amount END), 0),
           COALESCE(SUM(CASE WHEN side = 'CREDIT' THEN base_amount END), 0),
           COUNT(*)
      INTO debits, credits, legs
      FROM transaction_lines
     WHERE transaction_id = NEW.transaction_id;

    -- Nothing to check: the entry was rolled back in the same transaction.
    IF legs = 0 THEN
        RETURN NULL;
    END IF;
    IF legs < 2 THEN
        RAISE EXCEPTION 'E_UNBALANCED: transaction % has only % line(s)',
            NEW.transaction_id, legs;
    END IF;
    IF debits <> credits THEN
        RAISE EXCEPTION 'E_UNBALANCED: transaction % has debits % against credits %',
            NEW.transaction_id, debits, credits;
    END IF;

    SELECT transaction_type INTO kind
      FROM ledger_transactions WHERE id = NEW.transaction_id;

    -- A single-currency event must also balance within its currency. An FX
    -- conversion deliberately does not, which is the point of one.
    IF kind IS DISTINCT FROM 'FX_CONVERSION' THEN
        SELECT currency INTO unbalanced_currency
          FROM transaction_lines
         WHERE transaction_id = NEW.transaction_id
         GROUP BY currency
        HAVING SUM(CASE WHEN side = 'DEBIT' THEN amount ELSE -amount END) <> 0
         LIMIT 1;
        IF unbalanced_currency IS NOT NULL THEN
            RAISE EXCEPTION 'E_UNBALANCED_CURRENCY: transaction % does not balance in %',
                NEW.transaction_id, unbalanced_currency;
        END IF;
    END IF;
    RETURN NULL;
END $$ LANGUAGE plpgsql`},

		{"balance trigger", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgname = 'trg_ledger_balanced') THEN
        CREATE CONSTRAINT TRIGGER trg_ledger_balanced
            AFTER INSERT ON transaction_lines
            DEFERRABLE INITIALLY DEFERRED
            FOR EACH ROW EXECUTE FUNCTION ledger_assert_balanced();
    END IF;
END $$`},

		// I2: a posted entry is never rewritten.
		//
		// Exactly three columns may move, and only in one direction: the
		// reversal flags, set when a contra is posted against the entry.
		// Everything else raises, including an attempt to un-reverse.
		{"immutability function", `
CREATE OR REPLACE FUNCTION ledger_guard_update() RETURNS TRIGGER AS $$
BEGIN
    IF (to_jsonb(OLD) - 'reversed' - 'reversed_by_transaction_id' - 'status')
     <> (to_jsonb(NEW) - 'reversed' - 'reversed_by_transaction_id' - 'status') THEN
        RAISE EXCEPTION 'E_IMMUTABLE: ledger entry % cannot be edited once posted', OLD.id;
    END IF;
    IF OLD.reversed AND NOT NEW.reversed THEN
        RAISE EXCEPTION 'E_IMMUTABLE: a reversal cannot be undone (entry %)', OLD.id;
    END IF;
    RETURN NEW;
END $$ LANGUAGE plpgsql`},

		{"immutability trigger", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgname = 'trg_ledger_guard_update') THEN
        CREATE TRIGGER trg_ledger_guard_update
            BEFORE UPDATE ON ledger_transactions
            FOR EACH ROW EXECUTE FUNCTION ledger_guard_update();
    END IF;
END $$`},

		// A line is never edited at all: there is no column on it a
		// correction could legitimately move.
		{"line immutability function", `
CREATE OR REPLACE FUNCTION ledger_guard_line_update() RETURNS TRIGGER AS $$
BEGIN
    RAISE EXCEPTION 'E_IMMUTABLE: ledger line % cannot be edited; reverse the entry instead', OLD.id;
END $$ LANGUAGE plpgsql`},

		{"line immutability trigger", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgname = 'trg_ledger_guard_line_update') THEN
        CREATE TRIGGER trg_ledger_guard_line_update
            BEFORE UPDATE ON transaction_lines
            FOR EACH ROW EXECUTE FUNCTION ledger_guard_line_update();
    END IF;
END $$`},

		// Deletes are refused outright on both tables. A rule rather than a
		// trigger, so the statement succeeds and affects nothing rather than
		// erroring — which is what a cascade from some future parent table
		// would need in order not to take the ledger down with it.
		{"no deletes from the ledger", `
CREATE OR REPLACE RULE ledger_no_delete AS
    ON DELETE TO ledger_transactions DO INSTEAD NOTHING`},
		{"no deletes from ledger lines", `
CREATE OR REPLACE RULE ledger_line_no_delete AS
    ON DELETE TO transaction_lines DO INSTEAD NOTHING`},

		// I3: one reversal per entry, ever. A partial unique index, because
		// the column is null on everything that is not a reversal.
		{"one reversal per entry", `
CREATE UNIQUE INDEX IF NOT EXISTS uq_ledger_one_reversal
    ON ledger_transactions (reversal_of_transaction_id)
    WHERE reversal_of_transaction_id IS NOT NULL`},

		// An idempotency key is claimed once. Partial, since most entries
		// carry none.
		{"idempotency key is unique", `
CREATE UNIQUE INDEX IF NOT EXISTS uq_ledger_idempotency
    ON ledger_transactions (idempotency_key)
    WHERE idempotency_key IS NOT NULL`},

		// Shape rules the service also applies, repeated here because the
		// service is not the only way in.
		{"amounts are unsigned", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_line_amount_unsigned') THEN
        ALTER TABLE transaction_lines
            ADD CONSTRAINT ck_line_amount_unsigned
            CHECK (amount >= 0 AND base_amount >= 0);
    END IF;
END $$`},
		{"a side is a debit or a credit", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_line_side') THEN
        ALTER TABLE transaction_lines
            ADD CONSTRAINT ck_line_side CHECK (side IN ('DEBIT','CREDIT'));
    END IF;
END $$`},
		{"settlement is not before the trade", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_ledger_settle_after_trade') THEN
        ALTER TABLE ledger_transactions
            ADD CONSTRAINT ck_ledger_settle_after_trade
            CHECK (settlement_date >= trade_date);
    END IF;
END $$`},
		// The maker-checker separation, as a column constraint. The service
		// refuses it first with a readable message; this is what catches the
		// path that did not go through the service.
		{"maker is not the checker", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_ledger_maker_not_checker') THEN
        ALTER TABLE ledger_transactions
            ADD CONSTRAINT ck_ledger_maker_not_checker
            CHECK (approved_by_user_id <> entered_by_user_id);
    END IF;
END $$`},
		{"a reversal names what it reverses", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_ledger_reversal_shape') THEN
        ALTER TABLE ledger_transactions
            ADD CONSTRAINT ck_ledger_reversal_shape
            CHECK ((transaction_type = 'REVERSAL') = (reversal_of_transaction_id IS NOT NULL));
    END IF;
END $$`},
	}
}

// withLedgerTransaction runs a posting inside one database transaction with
// the balance trigger deferred, which is what lets the lines of an entry
// arrive as separate inserts and still be checked as a whole.
func withLedgerTransaction(work func(tx *gorm.DB) error) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`SET CONSTRAINTS ALL DEFERRED`).Error; err != nil {
			return err
		}
		return work(tx)
	})
}
