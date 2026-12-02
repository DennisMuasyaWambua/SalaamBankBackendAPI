package services

// Giving every journal line posted before the journal engine the dimensions
// a line posted through it carries: client, portfolio, custodian, order,
// category, and the amount in the journal's own currency.
//
// Every transaction posted before the engine was one debit and one credit,
// so each of its two lines takes the transaction's own client, portfolio,
// order, currency and amount — except the receiving side of a transfer,
// which belongs to the counter portfolio and its client. The custodian is
// the portfolio's. The category is read off the transaction's type exactly
// as legacyLineCategory reads it for a capture today.
//
// Only lines with no native currency are touched. The engine always writes
// one, so that is what marks a line as written before it — and the last
// statement sets it, so a second run finds nothing left to do. Nothing is
// inserted or deleted, and no amount on the ledger changes; the period lock
// guards inserts only, so this runs whatever days are locked.

import "log/slog"

func backfillJournalLineDimensions() {
	statements := []struct{ name, sql string }{
		{"is_opening on opening transactions", `
UPDATE transactions SET is_opening = true
 WHERE is_opening = false
   AND (txn_type = 'OPENING_BALANCE'
        OR (txn_type = 'RECEIPT' AND narration LIKE 'Opening cash balance for %'))`},

		{"transaction dimensions", `
UPDATE journal_entries je
   SET client_id    = t.client_id,
       portfolio_id = t.portfolio_id,
       order_id     = t.order_id
  FROM transactions t
 WHERE je.transaction_id = t.id
   AND COALESCE(je.native_currency, '') = ''`},

		{"transfer receiving side", `
UPDATE journal_entries je
   SET portfolio_id = t.counter_portfolio_id,
       client_id    = p.client_id
  FROM transactions t
  JOIN portfolios p ON p.id = t.counter_portfolio_id
 WHERE je.transaction_id = t.id
   AND t.txn_type = 'TRANSFER'
   AND je.side = 'CREDIT'
   AND COALESCE(je.native_currency, '') = ''`},

		{"custodian", `
UPDATE journal_entries je
   SET custodian_id = p.custodian_id
  FROM portfolios p
 WHERE je.portfolio_id = p.id
   AND p.custodian_id IS NOT NULL
   AND je.custodian_id IS NULL
   AND COALESCE(je.native_currency, '') = ''`},

		{"category", `
UPDATE journal_entries je
   SET category = CASE
         WHEN t.txn_type = 'RECEIPT' AND t.narration LIKE 'Opening cash balance for %' THEN 'opening'
         WHEN t.txn_type = 'RECEIPT' THEN 'receipt'
         WHEN t.txn_type = 'INVESTMENT'
              AND COALESCE(o.debit_account, t.debit_account) IN ('1110', '1120', '1130', '1140') THEN 'proceeds'
         WHEN t.txn_type = 'INVESTMENT' THEN 'investment'
         WHEN t.txn_type = 'PROFIT_RECEIVED' THEN 'proceeds'
         WHEN t.txn_type = 'FEE' THEN 'fee'
         WHEN t.txn_type = 'WITHDRAWAL' THEN 'withdrawal'
         WHEN t.txn_type = 'TRANSFER' THEN 'transfer'
         WHEN t.txn_type = 'OPENING_BALANCE' THEN 'opening'
         WHEN t.txn_type = 'JOURNAL' AND da.type = 'INCOME' AND ca.parent_code = '2100' THEN 'alloc'
         WHEN t.txn_type = 'JOURNAL' AND o.id IS NOT NULL
              AND ca.type = 'INCOME' AND da.parent_code = '2100' THEN 'alloc'
         ELSE '' END
  FROM transactions t
  LEFT JOIN transactions o ON o.id = t.reversal_of_id
  LEFT JOIN ledger_accounts da ON da.code = t.debit_account
  LEFT JOIN ledger_accounts ca ON ca.code = t.credit_account
 WHERE je.transaction_id = t.id
   AND COALESCE(je.native_currency, '') = ''`},

		// Last, because it is the marker the statements above test for.
		{"native amount", `
UPDATE journal_entries je
   SET native_amount   = t.amount,
       native_currency = COALESCE(NULLIF(t.currency, ''), 'USD'),
       fx_rate         = CASE WHEN t.fx_rate > 0 THEN t.fx_rate ELSE 1 END
  FROM transactions t
 WHERE je.transaction_id = t.id
   AND COALESCE(je.native_currency, '') = ''`},
	}

	for _, statement := range statements {
		result := DB.Exec(statement.sql)
		if result.Error != nil {
			slog.Error("Could not backfill journal line dimensions", "step", statement.name, "error", result.Error)
			return
		}
		if result.RowsAffected > 0 {
			slog.Info("Backfilled journal line dimensions", "step", statement.name, "rows", result.RowsAffected)
		}
	}
}
