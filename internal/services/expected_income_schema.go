package services

// What AutoMigrate cannot say about the expected-income register.
//
// The column was declared NOT NULL when a forecast could only hang off a
// security. It now hangs off an order instead on every row this system
// actually writes — the placement book was never mapped onto the security
// master — so the constraint has to come off. GORM will not relax a NOT
// NULL on its own, and the project keeps no SQL migration files, so it is
// stated here and re-applied on every boot: dropping a constraint that is
// already gone is a no-op, which is what makes that safe.

import "log/slog"

func ensureExpectedIncomeSchema() {
	for _, statement := range expectedIncomeSchemaStatements() {
		if err := DB.Exec(statement.sql).Error; err != nil {
			slog.Error("Could not apply an expected-income schema rule",
				"rule", statement.name, "error", err)
		}
	}
}

func expectedIncomeSchemaStatements() []schemaStatement {
	return []schemaStatement{
		{"a forecast may hang off an order instead of a security", `
ALTER TABLE IF EXISTS expected_income_items
    ALTER COLUMN security_id DROP NOT NULL`},
		// One of the two, never neither: a row that names nothing cannot be
		// matched to a receipt, and would sit in the overdue gate forever.
		{"a forecast names a security or an order", `
DO $$ BEGIN
    IF to_regclass('public.expected_income_items') IS NOT NULL
       AND NOT EXISTS (SELECT 1 FROM pg_constraint
                        WHERE conname = 'expected_income_items_source_present') THEN
        ALTER TABLE expected_income_items
            ADD CONSTRAINT expected_income_items_source_present
            CHECK (security_id IS NOT NULL OR order_id IS NOT NULL);
    END IF;
END $$`},
	}
}
