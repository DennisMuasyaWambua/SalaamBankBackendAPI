package services

// The main ledger's rules that the models cannot declare, applied after the
// tables exist by statements that are safe to run on every boot.

import "log/slog"

func ensureJournalSchema() {
	for _, statement := range journalSchemaStatements() {
		if err := DB.Exec(statement.sql).Error; err != nil {
			slog.Error("Could not apply a journal schema rule", "rule", statement.name, "error", err)
		}
	}
}

func journalSchemaStatements() []schemaStatement {
	return []schemaStatement{
		// Journal numbers come from a sequence. Seeded past the highest
		// number already used, and only ever moved forward.
		{"journal number sequence", `CREATE SEQUENCE IF NOT EXISTS journal_entry_no_seq START 1`},
		{"journal number sequence seeded", `
DO $$
DECLARE
    highest BIGINT;
    current_value BIGINT;
BEGIN
    SELECT MAX(CAST(SUBSTRING(entry_no FROM 4) AS BIGINT)) INTO highest
      FROM journal_entries WHERE entry_no ~ '^JE-[0-9]+$';
    SELECT CASE WHEN is_called THEN last_value ELSE last_value - 1 END INTO current_value
      FROM journal_entry_no_seq;
    IF highest IS NOT NULL AND highest > current_value THEN
        PERFORM setval('journal_entry_no_seq', highest, true);
    END IF;
END $$`},

		// The period lock. A posted line dated on or before the latest locked
		// business day is refused — the same rule the service applies in
		// assertJournalDateOpen, enforced where a support script or a psql
		// session cannot get round it.
		{"journal day lock guard function", `
CREATE OR REPLACE FUNCTION assert_journal_day_not_locked() RETURNS TRIGGER AS $$
DECLARE
    locked_through DATE;
BEGIN
    SELECT MAX(business_date) INTO locked_through
      FROM day_locks WHERE status = 'LOCKED';

    IF locked_through IS NOT NULL AND NEW.entry_date <= locked_through THEN
        RAISE EXCEPTION
            'E_DAY_LOCKED: % is on or before %, which is locked',
            NEW.entry_date, locked_through
            USING ERRCODE = 'raise_exception';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql`},
		{"journal entries refuse a locked date", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgname = 'trg_journal_entries_day_lock') THEN
        CREATE TRIGGER trg_journal_entries_day_lock
            BEFORE INSERT ON journal_entries
            FOR EACH ROW EXECUTE FUNCTION assert_journal_day_not_locked();
    END IF;
END $$`},
	}
}
