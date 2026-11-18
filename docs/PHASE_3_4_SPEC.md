# Phase 3 & Phase 4 — Implementation Specification

**Scope.** Phase 3 (Transactions, Client Cash Flows, Positions & Cash, Income & Corporate Actions)
and Phase 4 (Prices & Benchmarks, Valuation with accrued profit, event forecasting, Day Lock) of the
Salaam Investment Bank discretionary portfolio management platform.

**Authority documents.**
- `Related docs/Discretionary_PMS_Developer_Guide.docx` — business and functional guide (§4 core data
  objects, §5 operating cycle, §6 rules and calculations, §7 build order).
- Capital Markets (Conduct of Business) (Market Intermediaries) Regulations, 2011 — regs 4, 8, 12,
  13, 14, 16, 26, 27, 28–31, 33–36.
- Capital Markets (Licensing Requirements) (General) Regulations, 2025 — regs 39, 40, 42.
- `docs/GAP_ANALYSIS.md` — assessed delta between the guide and the system as built.
- `CLAUDE.md` — platform working rules (service-owned business logic, no SQL migration files,
  reversal-not-rewrite, thresholds as data, `defaultsRevision` discipline).

**Target stack.** Go 1.27 · chi v5 · GORM + pgx · PostgreSQL 17 · `github.com/shopspring/decimal`
(new dependency) · Africa/Nairobi as the single business timezone.

---

## 1. Deliverables Summary

### 1.1 Functional deliverables

| ID | Deliverable | Guide ref | Regulatory driver |
|---|---|---|---|
| D1 | Immutable double-entry ledger: `transactions_ledger` + `transaction_lines`, balanced in base currency, insert-only | §4, §6 data integrity | CoB reg 33–36 |
| D2 | Reversal mechanics: mirrored contra posting referencing the original; original never rewritten | §6 | CoB reg 34 |
| D3 | Client cash flows with structured source of funds and segregated trust-account mapping | §3 Client Cash Flows | CoB reg 26, 28–30 |
| D4 | Trade capture with dual dates: trade date drives positions, settlement date drives cash | §4 closing note | CoB reg 33 |
| D5 | Position and cash derivation (trade-date and settlement-date basis), plus idempotent materialisation | §4 Holding | — |
| D6 | Expected-income forecasting (profit distributions, dividends, maturities) and automated matching against custodian/bank receipts | §6 income and corporate events | CoB reg 31 |
| D7 | Price ingestion, per-asset-class staleness detection, maker-checker price override with reason and evidence | §6 valuation, §3 Prices & Benchmarks | CoB reg 33 |
| D8 | Valuation engine: NAV, AUM, unit price, accrued profit by day-count convention, FX translation, revaluation journals | §6 valuation | CoB reg 35 |
| D9 | Daily management-fee accrual resolved against the mandate version in force on each day | §6 fees | CoB reg 8 |
| D10 | Day-close orchestration with hard gates and locked-day write rejection; reopen only under approval | §5 operating cycle | CoB reg 33 |
| D11 | Mandate rules as data, pre-trade simulation (PASS/WARN/BLOCK) and post-trade passive breach detection | §6 mandate checks | CoB reg 4, Licensing reg 39 |
| D12 | Structured audit log with old and new values, hash-chained, 7-year retention | §6 data integrity | CoB reg 33–36 |
| D13 | Idempotent write API with `Idempotency-Key` semantics on every financial mutation | — | operational |

### 1.2 Prerequisite objects not present in the current baseline

The brief assumes Phase 1 and Phase 2 complete. Three Phase 1/2 objects on which Phase 3 and 4
hard-depend do not exist in the repository and are therefore specified and delivered **inside this
scope** (§2.2):

| Missing object | Blocks |
|---|---|
| `securities` / `issuers` master (today `Order.InstrumentID` is free text `varchar(100)`) | D4, D6, D7, D8, D11 — every one |
| `holiday_calendars` + business-day arithmetic | settlement-date derivation, "next trading day", staleness windows |
| `settlement_rules` reference data | D4 |

Complaints and conflicts registers (CoB regs 12, 16) remain outstanding but do not block Phase 3/4;
they are tracked in `docs/GAP_ANALYSIS.md` §3.8–3.9 and excluded here.

### 1.3 Naming reconciliation

The platform is Shariah-compliant and the codebase forbids the words "interest rate" and "accrued
interest" (`internal/models/risk_and_funds.go:412`). The canonical enum therefore uses profit
vocabulary. Mapping:

| Guide / brief term | Canonical identifier |
|---|---|
| Accrued interest | `accrued_profit`, `PROFIT_ACCRUAL` |
| Coupon accrual / coupon payment | `PROFIT_ACCRUAL` / `PROFIT_DISTRIBUTION` |
| Interest rate, day-count on interest | `profit_rate_pct`, `day_count_convention` |
| Dividend | `DIVIDEND` (unchanged) |

### 1.4 Documented deviations from the brief

1. **`PRICE_OVERRIDE_APPROVAL` is not a ledger transaction.** A price override has no financial
   effect, so it cannot produce balanced debit and credit lines; admitting it to
   `transactions_ledger` would defeat the `sum(debits) = sum(credits)` constraint that protects every
   other row. The authority record is `price_override_requests`; the approval is written to
   `audit_log` as event type `PRICE_OVERRIDE_APPROVAL`, preserving the name where it belongs.
2. **Decimal types.** New tables use `NUMERIC(26,8)` / `NUMERIC(20,8)` as instructed. Go has no
   native decimal, so `github.com/shopspring/decimal` is introduced with a `money.Amount`
   (value + currency) wrapper implementing `driver.Valuer` and `sql.Scanner`. The legacy `float64` +
   `round2` convention documented in `CLAUDE.md` remains in force for pre-existing tables; the two
   meet only at the posting adapter (§4.9), which is covered by exact-conversion tests.
3. **DDL delivery.** The repository has no SQL migration files by design. GORM `AutoMigrate` cannot
   express deferred constraint triggers, partial unique indexes, domains, table privileges or
   partitions. The DDL in §2 is therefore applied by an idempotent `ensureLedgerSchema()` step in
   `services/initialization.go`, ordered after `AutoMigrate` and safe to re-run on every boot.
4. **Settlement cycles are data, not constants.** `settlement_rules` is seeded with T+3 for Nairobi
   Securities Exchange equities and T+1 for government and corporate bonds. The brief's T+2
   illustration corresponds to a `settlement_rules` row, not to code; confirm the live values with
   the business owner before cutover (§7.4 open item).
5. **Partitioning deferred.** §8.2 specifies the partitioning design but recommends an unpartitioned
   v1 with yearly cold-storage archival, applying partitioning once `transaction_lines` exceeds
   50 million rows. Rationale: single-tenant Kenyan fund manager volumes, and partitioning the
   ledger forces the partition key into every primary and foreign key.

### 1.5 Invariants enforced by the delivery

| # | Invariant | Enforcement |
|---|---|---|
| I1 | Every posted transaction balances in base currency | deferred constraint trigger (§2.4) + service check |
| I2 | A posted transaction is never updated or deleted | privileges revoked + immutability trigger (§2.4) |
| I3 | A correction exists only as a reversal plus a new posting | `reversal_of_transaction_id`, one reversal per original (partial unique index) |
| I4 | Maker ≠ checker on every approval | `CHECK (checker_user_id <> maker_user_id)` + service identity gate |
| I5 | Holdings, cash, NAV and AUM are derived, never written by hand | no write endpoint; materialised tables carry `derived_at` + `source_watermark` and are rebuildable |
| I6 | No financial write lands on or before a locked business date | `day_locks` + BEFORE INSERT trigger on `transaction_lines` |
| I7 | Every amount carries an ISO currency code | `NOT NULL` + `ccy` domain regex |
| I8 | Every mutation of a non-ledger table records actor, time, old value, new value | `audit_log` with hash chain |

---

## 2. Data Model

PostgreSQL 13+ syntax; verified against PostgreSQL 17 feature set.

### 2.1 Domains, helper types and reference seeds

```sql
CREATE DOMAIN money_amount AS NUMERIC(26,8);
CREATE DOMAIN quantity     AS NUMERIC(20,8);
CREATE DOMAIN rate_8       AS NUMERIC(20,8);
CREATE DOMAIN ccy          AS CHAR(3) CHECK (VALUE ~ '^[A-Z]{3}$');

-- Business calendar ------------------------------------------------------
CREATE TABLE holiday_calendars (
    code          VARCHAR(20) PRIMARY KEY,          -- 'KE', 'XNAI'
    name          VARCHAR(120) NOT NULL,
    timezone      VARCHAR(40)  NOT NULL DEFAULT 'Africa/Nairobi',
    weekend_mask  SMALLINT     NOT NULL DEFAULT 96, -- bitmask Sat+Sun
    active        BOOLEAN      NOT NULL DEFAULT TRUE
);

CREATE TABLE holiday_dates (
    calendar_code VARCHAR(20) NOT NULL REFERENCES holiday_calendars(code),
    holiday_date  DATE        NOT NULL,
    description   VARCHAR(160) NOT NULL,
    PRIMARY KEY (calendar_code, holiday_date)
);

CREATE TABLE day_count_conventions (
    code        VARCHAR(12) PRIMARY KEY,   -- ACT_365, ACT_360, D30_360, ACT_ACT
    description VARCHAR(160) NOT NULL
);
INSERT INTO day_count_conventions VALUES
 ('ACT_365','Actual days over 365'),
 ('ACT_360','Actual days over 360'),
 ('D30_360','30/360 US bond basis'),
 ('ACT_ACT','Actual over actual, ISDA');

CREATE TABLE settlement_rules (
    id                  BIGSERIAL PRIMARY KEY,
    asset_class_code    VARCHAR(20) NOT NULL,
    market_code         VARCHAR(20) NOT NULL DEFAULT 'XNAI',
    settlement_days     SMALLINT    NOT NULL CHECK (settlement_days BETWEEN 0 AND 10),
    calendar_code       VARCHAR(20) NOT NULL REFERENCES holiday_calendars(code),
    effective_from      DATE        NOT NULL,
    effective_to        DATE,
    UNIQUE (asset_class_code, market_code, effective_from)
);
INSERT INTO settlement_rules (asset_class_code, market_code, settlement_days, calendar_code, effective_from) VALUES
 ('EQUITY','XNAI',3,'KE','2020-01-01'),
 ('SUKUK','XNAI',1,'KE','2020-01-01'),
 ('TBILL','CBK',1,'KE','2020-01-01'),
 ('TBOND','CBK',1,'KE','2020-01-01'),
 ('FD','OTC',0,'KE','2020-01-01'),
 ('UNIT_TRUST','OTC',2,'KE','2020-01-01'),
 ('PROPERTY','OTC',0,'KE','2020-01-01');

CREATE TABLE price_staleness_rules (
    asset_class_code     VARCHAR(20) PRIMARY KEY,
    max_age_business_days SMALLINT   NOT NULL CHECK (max_age_business_days >= 0),
    severity             VARCHAR(8)  NOT NULL CHECK (severity IN ('HARD','SOFT')),
    carry_forward_allowed BOOLEAN    NOT NULL DEFAULT TRUE
);
INSERT INTO price_staleness_rules VALUES
 ('EQUITY',3,'HARD',TRUE),
 ('SUKUK',5,'HARD',TRUE),
 ('TBILL',5,'HARD',TRUE),
 ('TBOND',5,'HARD',TRUE),
 ('UNIT_TRUST',7,'SOFT',TRUE),
 ('FD',0,'SOFT',FALSE),      -- valued on schedule, not on a price
 ('PROPERTY',365,'SOFT',TRUE); -- valued on an independent valuation report
```

### 2.2 Prerequisite masters (§1.2)

```sql
CREATE TABLE issuers (
    id                 UUID PRIMARY KEY,
    name               VARCHAR(200) NOT NULL UNIQUE,
    lei                VARCHAR(20),
    country_code       CHAR(2)      NOT NULL DEFAULT 'KE',
    sector             VARCHAR(80),
    -- Licensing Regs 2025 reg 39: investment in a related company is capped
    -- at 10% of assets under management. The flag is the measure's input.
    is_related_party   BOOLEAN      NOT NULL DEFAULT FALSE,
    related_party_note TEXT,
    active             BOOLEAN      NOT NULL DEFAULT TRUE,
    created_at         TIMESTAMPTZ  NOT NULL DEFAULT now(),
    updated_at         TIMESTAMPTZ  NOT NULL DEFAULT now()
);

CREATE TABLE securities (
    id                   UUID PRIMARY KEY,
    code                 VARCHAR(40)  NOT NULL UNIQUE,  -- internal code
    isin                 VARCHAR(12)  UNIQUE,
    name                 VARCHAR(240) NOT NULL,
    issuer_id            UUID         NOT NULL REFERENCES issuers(id),
    asset_class_code     VARCHAR(20)  NOT NULL,
    instrument_type      VARCHAR(10)  NOT NULL,         -- CA FD UT SK EQ PR
    market_code          VARCHAR(20)  NOT NULL DEFAULT 'XNAI',
    currency             ccy          NOT NULL,
    -- Dated / income-bearing instruments
    face_value           money_amount,
    profit_rate_pct      rate_8,
    distribution_frequency SMALLINT CHECK (distribution_frequency IN (0,1,2,4,12)),
    first_distribution_date DATE,
    last_distribution_date  DATE,
    maturity_date        DATE,
    day_count_convention VARCHAR(12) REFERENCES day_count_conventions(code),
    price_quotation      VARCHAR(12) NOT NULL DEFAULT 'UNIT'
                         CHECK (price_quotation IN ('UNIT','PCT_PAR','YIELD')),
    withholding_rate_pct rate_8 NOT NULL DEFAULT 0,
    -- IFRS classification drives whether transaction costs capitalise
    ifrs_classification  VARCHAR(16) NOT NULL DEFAULT 'FVTPL'
                         CHECK (ifrs_classification IN ('FVTPL','FVOCI','AMORTISED_COST')),
    shariah_status       VARCHAR(16) NOT NULL DEFAULT 'APPROVED'
                         CHECK (shariah_status IN ('APPROVED','UNDER_REVIEW','EXCLUDED')),
    -- A security must not be traded unless approved in the universe (guide §4)
    universe_status      VARCHAR(16) NOT NULL DEFAULT 'PENDING'
                         CHECK (universe_status IN ('PENDING','APPROVED','SUSPENDED','RETIRED')),
    approved_by_user_id  BIGINT,
    approved_at          TIMESTAMPTZ,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT securities_dated_fields CHECK (
        (distribution_frequency IS NULL OR distribution_frequency = 0)
        OR (day_count_convention IS NOT NULL AND face_value IS NOT NULL)
    )
);
CREATE INDEX idx_securities_issuer  ON securities(issuer_id);
CREATE INDEX idx_securities_class   ON securities(asset_class_code) WHERE universe_status = 'APPROVED';
CREATE INDEX idx_securities_matures ON securities(maturity_date) WHERE maturity_date IS NOT NULL;
```

### 2.3 Chart of accounts and portfolio cash accounts

The firm's existing 4-digit chart (`ledger_accounts`, `services/accounting.go`) is the **FIRM** set
and is untouched. The client/portfolio ledger is a separate scope so client money can never be
reported as the firm's own asset (CoB regs 28–31).

```sql
CREATE TABLE ledger_account_defs (
    code           VARCHAR(10) PRIMARY KEY,
    name           VARCHAR(160) NOT NULL,
    ledger_scope   VARCHAR(20) NOT NULL CHECK (ledger_scope IN ('CLIENT_PORTFOLIO','FIRM')),
    account_type   VARCHAR(12) NOT NULL CHECK (account_type IN ('ASSET','LIABILITY','EQUITY','INCOME','EXPENSE')),
    normal_balance CHAR(2)     NOT NULL CHECK (normal_balance IN ('DR','CR')),
    -- Derivation keys off the role, never the code, so the chart can be
    -- renumbered without rewriting a single query.
    account_role   VARCHAR(28) NOT NULL CHECK (account_role IN (
        'CASH','HOLDING','RECEIVABLE_SETTLEMENT','PAYABLE_SETTLEMENT',
        'ACCRUED_INCOME','WITHHOLDING_TAX','INCOME','EXPENSE',
        'CLIENT_CAPITAL','ACCUMULATED_INCOME','REVALUATION','FX_PNL','REALISED_PNL')),
    requires_security BOOLEAN NOT NULL DEFAULT FALSE,
    active         BOOLEAN NOT NULL DEFAULT TRUE
);

INSERT INTO ledger_account_defs (code,name,ledger_scope,account_type,normal_balance,account_role,requires_security) VALUES
 ('C1010','Client Trust Cash — Settled','CLIENT_PORTFOLIO','ASSET','DR','CASH',FALSE),
 ('C1020','Unsettled Sales Receivable','CLIENT_PORTFOLIO','ASSET','DR','RECEIVABLE_SETTLEMENT',FALSE),
 ('C1030','Investments at Cost','CLIENT_PORTFOLIO','ASSET','DR','HOLDING',TRUE),
 ('C1035','Investment Revaluation Carrying Adjustment','CLIENT_PORTFOLIO','ASSET','DR','REVALUATION',TRUE),
 ('C1040','Accrued Profit Receivable','CLIENT_PORTFOLIO','ASSET','DR','ACCRUED_INCOME',TRUE),
 ('C1045','Withholding Tax Recoverable','CLIENT_PORTFOLIO','ASSET','DR','WITHHOLDING_TAX',FALSE),
 ('C1050','Dividend Income Receivable','CLIENT_PORTFOLIO','ASSET','DR','ACCRUED_INCOME',TRUE),
 ('C2010','Unsettled Purchases Payable','CLIENT_PORTFOLIO','LIABILITY','CR','PAYABLE_SETTLEMENT',FALSE),
 ('C2020','Management Fee Payable','CLIENT_PORTFOLIO','LIABILITY','CR','PAYABLE_SETTLEMENT',FALSE),
 ('C2040','Client Withdrawals Payable','CLIENT_PORTFOLIO','LIABILITY','CR','PAYABLE_SETTLEMENT',FALSE),
 ('C3010','Client Capital — Contributions','CLIENT_PORTFOLIO','EQUITY','CR','CLIENT_CAPITAL',FALSE),
 ('C3020','Client Capital — Withdrawals','CLIENT_PORTFOLIO','EQUITY','DR','CLIENT_CAPITAL',FALSE),
 ('C3030','Accumulated Income','CLIENT_PORTFOLIO','EQUITY','CR','ACCUMULATED_INCOME',FALSE),
 ('C3040','Unrealised Revaluation Reserve','CLIENT_PORTFOLIO','EQUITY','CR','REVALUATION',FALSE),
 ('C4010','Profit Income — Sukuk and Deposits','CLIENT_PORTFOLIO','INCOME','CR','INCOME',TRUE),
 ('C4020','Dividend Income','CLIENT_PORTFOLIO','INCOME','CR','INCOME',TRUE),
 ('C4030','Realised Gain on Disposal','CLIENT_PORTFOLIO','INCOME','CR','REALISED_PNL',TRUE),
 ('C4040','Foreign Exchange Gain','CLIENT_PORTFOLIO','INCOME','CR','FX_PNL',FALSE),
 ('C5010','Management Fee Expense','CLIENT_PORTFOLIO','EXPENSE','DR','EXPENSE',FALSE),
 ('C5020','Transaction Costs','CLIENT_PORTFOLIO','EXPENSE','DR','EXPENSE',TRUE),
 ('C5030','Realised Loss on Disposal','CLIENT_PORTFOLIO','EXPENSE','DR','REALISED_PNL',TRUE),
 ('C5040','Foreign Exchange Loss','CLIENT_PORTFOLIO','EXPENSE','DR','FX_PNL',FALSE),
 ('C5050','Custody and Bank Charges','CLIENT_PORTFOLIO','EXPENSE','DR','EXPENSE',FALSE);

-- Identity of the segregated trust account a portfolio's cash sits in.
-- Holds NO balance: the balance is derived from the ledger (I5).
CREATE TABLE portfolio_cash_accounts (
    id                  UUID PRIMARY KEY,
    portfolio_id        UUID        NOT NULL,
    currency            ccy         NOT NULL,
    account_kind        VARCHAR(16) NOT NULL CHECK (account_kind IN ('TRUST','CUSTODY','SETTLEMENT')),
    bank_name           VARCHAR(160) NOT NULL,
    custodian_id        UUID,
    account_number_enc  BYTEA       NOT NULL,          -- encrypted at rest
    account_number_last4 CHAR(4)    NOT NULL,
    is_segregated_trust BOOLEAN     NOT NULL DEFAULT TRUE,
    is_primary          BOOLEAN     NOT NULL DEFAULT FALSE,
    opened_on           DATE        NOT NULL,
    closed_on           DATE,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT trust_required CHECK (account_kind <> 'TRUST' OR is_segregated_trust)
);
CREATE UNIQUE INDEX uq_pca_primary ON portfolio_cash_accounts(portfolio_id, currency)
    WHERE is_primary AND closed_on IS NULL;
CREATE INDEX idx_pca_portfolio ON portfolio_cash_accounts(portfolio_id);
```

### 2.4 The ledger

```sql
CREATE TABLE transactions_ledger (
    id                        UUID PRIMARY KEY,
    reference                 VARCHAR(40) NOT NULL UNIQUE,  -- TXN0000001234
    transaction_type          VARCHAR(28) NOT NULL CHECK (transaction_type IN (
        'CASH_DEPOSIT','CASH_WITHDRAWAL','TRADE_BUY','TRADE_SELL','TRADE_SETTLEMENT',
        'PROFIT_ACCRUAL','PROFIT_DISTRIBUTION','DIVIDEND','CORPORATE_ACTION',
        'MATURITY','FEE_ACCRUAL','FEE_SETTLEMENT','FX_CONVERSION','REVALUATION',
        'TRANSFER_IN','TRANSFER_OUT','REVERSAL','OPENING_BALANCE')),
    portfolio_id              UUID        NOT NULL,
    counter_portfolio_id      UUID,                          -- transfers only
    security_id               UUID REFERENCES securities(id), -- header hint; lines are authoritative
    order_id                  UUID,                          -- trades: the order that caused it
    base_currency             ccy         NOT NULL,
    trade_date                DATE        NOT NULL,
    settlement_date           DATE        NOT NULL,
    narration                 TEXT        NOT NULL,
    -- Immutable capture of exactly what was approved.
    payload                   JSONB       NOT NULL,
    payload_sha256            CHAR(64)    NOT NULL,
    status                    VARCHAR(12) NOT NULL DEFAULT 'POSTED'
                              CHECK (status IN ('POSTED','REVERSED')),
    reversal_of_transaction_id UUID REFERENCES transactions_ledger(id),
    reversed                  BOOLEAN     NOT NULL DEFAULT FALSE,
    reversed_by_transaction_id UUID REFERENCES transactions_ledger(id),
    source_system             VARCHAR(24) NOT NULL DEFAULT 'MANUAL',
    idempotency_key           VARCHAR(80),
    approval_id               UUID        NOT NULL,
    entered_by_user_id        BIGINT      NOT NULL,
    approved_by_user_id       BIGINT      NOT NULL,
    posted_at                 TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT settle_not_before_trade CHECK (settlement_date >= trade_date),
    CONSTRAINT maker_not_checker       CHECK (approved_by_user_id <> entered_by_user_id),
    CONSTRAINT reversal_shape CHECK (
        (transaction_type = 'REVERSAL') = (reversal_of_transaction_id IS NOT NULL))
);
CREATE UNIQUE INDEX uq_txn_one_reversal ON transactions_ledger(reversal_of_transaction_id)
    WHERE reversal_of_transaction_id IS NOT NULL;
CREATE UNIQUE INDEX uq_txn_idem ON transactions_ledger(idempotency_key)
    WHERE idempotency_key IS NOT NULL;
CREATE INDEX idx_txn_portfolio_trade ON transactions_ledger(portfolio_id, trade_date);
CREATE INDEX idx_txn_type_trade      ON transactions_ledger(transaction_type, trade_date);
CREATE INDEX idx_txn_order           ON transactions_ledger(order_id) WHERE order_id IS NOT NULL;

CREATE TABLE transaction_lines (
    id                UUID PRIMARY KEY,
    transaction_id    UUID        NOT NULL REFERENCES transactions_ledger(id),
    line_no           SMALLINT    NOT NULL,
    account_code      VARCHAR(10) NOT NULL REFERENCES ledger_account_defs(code),
    account_role      VARCHAR(28) NOT NULL,       -- denormalised from the def for query speed
    portfolio_id      UUID        NOT NULL,
    security_id       UUID REFERENCES securities(id),
    cash_account_id   UUID REFERENCES portfolio_cash_accounts(id),
    side              VARCHAR(6)  NOT NULL CHECK (side IN ('DEBIT','CREDIT')),
    -- The date on which this line affects its account's balance. Holding and
    -- income lines take the trade date; cash lines take the settlement date.
    value_date        DATE        NOT NULL,
    currency          ccy         NOT NULL,
    amount            money_amount NOT NULL CHECK (amount >= 0),
    fx_rate           rate_8      NOT NULL DEFAULT 1 CHECK (fx_rate > 0),
    base_amount       money_amount NOT NULL CHECK (base_amount >= 0),
    quantity          quantity    NOT NULL DEFAULT 0,   -- signed: + acquire, - dispose
    unit_price        rate_8,
    -- Monotonic ordering key for deterministic cost-basis replay.
    sequence_no       BIGSERIAL   NOT NULL,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (transaction_id, line_no),
    CONSTRAINT qty_only_on_holding CHECK (quantity = 0 OR account_role IN ('HOLDING')),
    CONSTRAINT security_when_required CHECK (
        account_role NOT IN ('HOLDING','ACCRUED_INCOME') OR security_id IS NOT NULL)
);
CREATE INDEX idx_tl_pos  ON transaction_lines(portfolio_id, security_id, value_date)
    WHERE account_role = 'HOLDING';
CREATE INDEX idx_tl_cash ON transaction_lines(portfolio_id, currency, value_date)
    WHERE account_role = 'CASH';
CREATE INDEX idx_tl_role ON transaction_lines(account_role, value_date);
CREATE INDEX idx_tl_txn  ON transaction_lines(transaction_id);
```

**I1 — balance in base currency, checked at commit:**

```sql
CREATE OR REPLACE FUNCTION assert_transaction_balanced() RETURNS TRIGGER AS $$
DECLARE dr money_amount; cr money_amount; n INT;
BEGIN
    SELECT COALESCE(SUM(CASE WHEN side='DEBIT'  THEN base_amount END),0),
           COALESCE(SUM(CASE WHEN side='CREDIT' THEN base_amount END),0),
           COUNT(*)
      INTO dr, cr, n
      FROM transaction_lines WHERE transaction_id = NEW.transaction_id;
    IF n < 2 THEN
        RAISE EXCEPTION 'E_UNBALANCED: transaction % has % line(s)', NEW.transaction_id, n;
    END IF;
    IF dr <> cr THEN
        RAISE EXCEPTION 'E_UNBALANCED: transaction % debits % <> credits %',
            NEW.transaction_id, dr, cr;
    END IF;
    -- Single-currency events must also balance per currency; an FX_CONVERSION
    -- deliberately does not, which is the whole point of the event.
    IF (SELECT transaction_type FROM transactions_ledger WHERE id = NEW.transaction_id)
         <> 'FX_CONVERSION'
       AND EXISTS (
          SELECT 1 FROM transaction_lines WHERE transaction_id = NEW.transaction_id
          GROUP BY currency
          HAVING SUM(CASE WHEN side='DEBIT' THEN amount ELSE -amount END) <> 0)
    THEN
        RAISE EXCEPTION 'E_UNBALANCED_CURRENCY: transaction %', NEW.transaction_id;
    END IF;
    RETURN NULL;
END $$ LANGUAGE plpgsql;

CREATE CONSTRAINT TRIGGER trg_txn_balanced
    AFTER INSERT ON transaction_lines
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION assert_transaction_balanced();
```

**I2 — immutability.** Primary control is privilege, trigger is the backstop:

```sql
REVOKE UPDATE, DELETE, TRUNCATE ON transactions_ledger, transaction_lines, audit_log FROM fms_app;
GRANT  SELECT, INSERT ON transactions_ledger, transaction_lines, audit_log TO fms_app;
-- the single permitted mutation: flagging an original as reversed
GRANT UPDATE (reversed, reversed_by_transaction_id, status) ON transactions_ledger TO fms_app;

CREATE OR REPLACE FUNCTION guard_ledger_update() RETURNS TRIGGER AS $$
BEGIN
    IF (to_jsonb(OLD) - 'reversed' - 'reversed_by_transaction_id' - 'status')
     <> (to_jsonb(NEW) - 'reversed' - 'reversed_by_transaction_id' - 'status') THEN
        RAISE EXCEPTION 'E_IMMUTABLE_ENTITY: transactions_ledger % is immutable', OLD.id;
    END IF;
    IF OLD.reversed AND NOT NEW.reversed THEN
        RAISE EXCEPTION 'E_IMMUTABLE_ENTITY: reversal cannot be undone';
    END IF;
    RETURN NEW;
END $$ LANGUAGE plpgsql;
CREATE TRIGGER trg_ledger_guard BEFORE UPDATE ON transactions_ledger
    FOR EACH ROW EXECUTE FUNCTION guard_ledger_update();
CREATE RULE no_delete_ledger AS ON DELETE TO transactions_ledger DO INSTEAD NOTHING;
CREATE RULE no_delete_lines  AS ON DELETE TO transaction_lines  DO INSTEAD NOTHING;
```

**I6 — locked-day rejection:**

```sql
CREATE OR REPLACE FUNCTION guard_day_lock() RETURNS TRIGGER AS $$
DECLARE locked DATE;
BEGIN
    SELECT MAX(business_date) INTO locked FROM day_locks WHERE status = 'LOCKED';
    IF locked IS NOT NULL AND NEW.value_date <= locked THEN
        RAISE EXCEPTION 'E_DAY_LOCKED: value_date % is on or before the locked date %',
            NEW.value_date, locked;
    END IF;
    RETURN NEW;
END $$ LANGUAGE plpgsql;
CREATE TRIGGER trg_lines_day_lock BEFORE INSERT ON transaction_lines
    FOR EACH ROW EXECUTE FUNCTION guard_day_lock();
```

### 2.5 Pre-posting staging and approvals

```sql
CREATE TABLE transaction_drafts (
    id                UUID PRIMARY KEY,
    reference         VARCHAR(40) NOT NULL UNIQUE,
    transaction_type  VARCHAR(28) NOT NULL,
    portfolio_id      UUID        NOT NULL,
    payload           JSONB       NOT NULL,
    payload_sha256    CHAR(64)    NOT NULL,
    state             VARCHAR(16) NOT NULL DEFAULT 'DRAFT'
                      CHECK (state IN ('DRAFT','PENDING_APPROVAL','APPROVED','REJECTED','POSTED','WITHDRAWN')),
    posted_transaction_id UUID REFERENCES transactions_ledger(id),
    version           INT         NOT NULL DEFAULT 1,
    created_by_user_id BIGINT     NOT NULL,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Every pre-posting edit is retained; nothing about what was approved is lost.
CREATE TABLE transaction_draft_versions (
    draft_id       UUID NOT NULL REFERENCES transaction_drafts(id),
    version        INT  NOT NULL,
    payload        JSONB NOT NULL,
    payload_sha256 CHAR(64) NOT NULL,
    edited_by_user_id BIGINT NOT NULL,
    edited_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (draft_id, version)
);

CREATE TABLE approvals (
    id               UUID PRIMARY KEY,
    entity_type      VARCHAR(40) NOT NULL,  -- TRANSACTION_DRAFT, PRICE_OVERRIDE, DAY_REOPEN, ...
    entity_id        UUID        NOT NULL,
    state            VARCHAR(16) NOT NULL DEFAULT 'PENDING'
                     CHECK (state IN ('PENDING','APPROVED','REJECTED','WITHDRAWN')),
    required_permission VARCHAR(60) NOT NULL,
    maker_user_id    BIGINT      NOT NULL,
    maker_comment    TEXT,
    checker_user_id  BIGINT,
    checker_comment  TEXT,
    decided_at       TIMESTAMPTZ,
    metadata         JSONB       NOT NULL DEFAULT '{}'::jsonb,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT maker_checker_distinct CHECK (checker_user_id IS NULL OR checker_user_id <> maker_user_id),
    CONSTRAINT decided_has_checker    CHECK (state IN ('PENDING','WITHDRAWN') OR checker_user_id IS NOT NULL)
);
CREATE UNIQUE INDEX uq_approval_open ON approvals(entity_type, entity_id) WHERE state = 'PENDING';
CREATE INDEX idx_approvals_queue ON approvals(state, required_permission, created_at);
```

### 2.6 Client cash flows and source of funds

```sql
CREATE TABLE client_cash_flows (
    id                 UUID PRIMARY KEY,
    portfolio_id       UUID        NOT NULL,
    client_id          UUID        NOT NULL,
    direction          VARCHAR(12) NOT NULL CHECK (direction IN ('DEPOSIT','WITHDRAWAL')),
    currency           ccy         NOT NULL,
    amount             money_amount NOT NULL CHECK (amount > 0),
    value_date         DATE        NOT NULL,
    cash_account_id    UUID        NOT NULL REFERENCES portfolio_cash_accounts(id),
    -- CoB reg 26: source of funds captured with each investment.
    source_of_funds_category VARCHAR(28) NOT NULL CHECK (source_of_funds_category IN (
        'SALARY','BUSINESS_INCOME','INVESTMENT_INCOME','INHERITANCE_GIFT',
        'SHAREHOLDERS_FUNDS','LOAN_BORROWING','ASSET_DISPOSAL','PENSION_CONTRIBUTION','OTHER')),
    source_of_funds_description TEXT NOT NULL,
    source_document_id UUID,                   -- documents table
    bank_reference     VARCHAR(80),
    aml_check_id       UUID,
    aml_outcome        VARCHAR(12) CHECK (aml_outcome IN ('CLEARED','ESCALATED','BLOCKED')),
    transaction_id     UUID REFERENCES transactions_ledger(id),
    created_by_user_id BIGINT      NOT NULL,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT sof_described CHECK (length(btrim(source_of_funds_description)) >= 10),
    CONSTRAINT sof_evidence  CHECK (source_of_funds_category <> 'OTHER' OR source_document_id IS NOT NULL)
);
CREATE INDEX idx_ccf_portfolio ON client_cash_flows(portfolio_id, value_date);
```

### 2.7 Prices and overrides

```sql
CREATE TABLE prices (
    id            UUID PRIMARY KEY,
    security_id   UUID        NOT NULL REFERENCES securities(id),
    price_date    DATE        NOT NULL,
    price_type    VARCHAR(16) NOT NULL CHECK (price_type IN ('CLOSE','MID','CLEAN','DIRTY','NAV','VALUATION')),
    price         rate_8      NOT NULL CHECK (price >= 0),
    currency      ccy         NOT NULL,
    source        VARCHAR(24) NOT NULL CHECK (source IN ('FEED_NSE','FEED_CBK','CUSTODIAN','COUNTERPARTY','MANUAL_OVERRIDE','MODEL','INDEPENDENT_VALUER')),
    source_reference VARCHAR(120),
    status        VARCHAR(12) NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE','SUPERSEDED')),
    superseded_by_price_id UUID REFERENCES prices(id),
    override_request_id UUID,
    ingested_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    ingested_by_user_id BIGINT
);
-- One active price per security, date and type; history retained by superseding.
CREATE UNIQUE INDEX uq_price_active ON prices(security_id, price_date, price_type)
    WHERE status = 'ACTIVE';
CREATE INDEX idx_price_lookup ON prices(security_id, price_date DESC) WHERE status = 'ACTIVE';

CREATE TABLE price_override_requests (
    id              UUID PRIMARY KEY,
    security_id     UUID        NOT NULL REFERENCES securities(id),
    price_date      DATE        NOT NULL,
    price_type      VARCHAR(16) NOT NULL,
    previous_price  rate_8,
    previous_price_id UUID REFERENCES prices(id),
    proposed_price  rate_8      NOT NULL CHECK (proposed_price >= 0),
    currency        ccy         NOT NULL,
    reason_code     VARCHAR(24) NOT NULL CHECK (reason_code IN
        ('NO_FEED','STALE_FEED','FEED_ERROR','CORPORATE_ACTION_ADJUSTMENT','ILLIQUID','VALUER_REPORT')),
    reason          TEXT        NOT NULL,
    evidence_document_id UUID,
    state           VARCHAR(12) NOT NULL DEFAULT 'PENDING'
                    CHECK (state IN ('PENDING','APPROVED','REJECTED')),
    approval_id     UUID        NOT NULL REFERENCES approvals(id),
    resulting_price_id UUID REFERENCES prices(id),
    created_by_user_id BIGINT   NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT reason_length CHECK (length(btrim(reason)) >= 20)
);
CREATE UNIQUE INDEX uq_override_open ON price_override_requests(security_id, price_date, price_type)
    WHERE state = 'PENDING';

CREATE TABLE benchmarks (
    id       UUID PRIMARY KEY,
    code     VARCHAR(30) NOT NULL UNIQUE,
    name     VARCHAR(160) NOT NULL,
    currency ccy NOT NULL
);
CREATE TABLE benchmark_levels (
    benchmark_id UUID NOT NULL REFERENCES benchmarks(id),
    level_date   DATE NOT NULL,
    level        rate_8 NOT NULL,
    source       VARCHAR(24) NOT NULL,
    PRIMARY KEY (benchmark_id, level_date)
);
```

### 2.8 Income and corporate actions

```sql
CREATE TABLE corporate_action_events (
    id             UUID PRIMARY KEY,
    security_id    UUID        NOT NULL REFERENCES securities(id),
    event_type     VARCHAR(24) NOT NULL CHECK (event_type IN
        ('PROFIT_DISTRIBUTION','DIVIDEND','MATURITY','PARTIAL_REDEMPTION','BONUS','SPLIT','RIGHTS','CALL')),
    announced_on   DATE,
    ex_date        DATE,
    record_date    DATE,
    pay_date       DATE        NOT NULL,
    -- Per-unit or per-face-value terms; one of the two is always present.
    rate_per_unit  rate_8,
    rate_pct_of_face rate_8,
    currency       ccy         NOT NULL,
    withholding_rate_pct rate_8 NOT NULL DEFAULT 0,
    status         VARCHAR(16) NOT NULL DEFAULT 'FORECAST' CHECK (status IN
        ('FORECAST','CONFIRMED','PART_RECEIVED','RECEIVED','CANCELLED','OVERDUE')),
    source         VARCHAR(24) NOT NULL DEFAULT 'FORECAST_ENGINE',
    forecast_key   VARCHAR(120) NOT NULL,     -- idempotency key for the generator
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT terms_present CHECK (rate_per_unit IS NOT NULL OR rate_pct_of_face IS NOT NULL
                                    OR event_type IN ('SPLIT','BONUS','RIGHTS'))
);
CREATE UNIQUE INDEX uq_ca_forecast ON corporate_action_events(forecast_key);
CREATE INDEX idx_ca_pay ON corporate_action_events(pay_date, status);

-- One row per portfolio entitled to an event: the expectation the cash is matched against.
CREATE TABLE expected_income_items (
    id               UUID PRIMARY KEY,
    event_id         UUID        NOT NULL REFERENCES corporate_action_events(id),
    portfolio_id     UUID        NOT NULL,
    security_id      UUID        NOT NULL REFERENCES securities(id),
    entitled_quantity quantity   NOT NULL,
    gross_expected   money_amount NOT NULL,
    withholding_expected money_amount NOT NULL DEFAULT 0,
    net_expected     money_amount NOT NULL,
    currency         ccy         NOT NULL,
    pay_date         DATE        NOT NULL,
    status           VARCHAR(16) NOT NULL DEFAULT 'EXPECTED' CHECK (status IN
        ('EXPECTED','MATCHED','PART_MATCHED','WRITTEN_OFF','CANCELLED','OVERDUE')),
    matched_transaction_id UUID REFERENCES transactions_ledger(id),
    matched_amount   money_amount NOT NULL DEFAULT 0,
    match_variance   money_amount NOT NULL DEFAULT 0,
    UNIQUE (event_id, portfolio_id)
);
CREATE INDEX idx_eii_open ON expected_income_items(status, pay_date);

-- Running accrual state per holding, so each day posts only the delta (§4.6).
CREATE TABLE accrual_state (
    portfolio_id    UUID NOT NULL,
    security_id     UUID NOT NULL REFERENCES securities(id),
    period_start    DATE NOT NULL,
    period_end      DATE NOT NULL,
    accrued_to_date DATE NOT NULL,
    cumulative_posted money_amount NOT NULL DEFAULT 0,
    currency        ccy  NOT NULL,
    day_count_convention VARCHAR(12) NOT NULL REFERENCES day_count_conventions(code),
    PRIMARY KEY (portfolio_id, security_id, period_start)
);
```

### 2.9 Positions, valuations and the day lock

```sql
CREATE TABLE positions_materialized (
    portfolio_id     UUID        NOT NULL,
    security_id      UUID        NOT NULL REFERENCES securities(id),
    as_of            DATE        NOT NULL,
    basis            VARCHAR(12) NOT NULL CHECK (basis IN ('TRADE_DATE','SETTLEMENT_DATE')),
    quantity         quantity    NOT NULL,
    cost_base        money_amount NOT NULL,
    average_cost     rate_8      NOT NULL,
    currency         ccy         NOT NULL,
    price_id         UUID REFERENCES prices(id),
    market_price     rate_8,
    market_value     money_amount,
    market_value_base money_amount,
    accrued_profit   money_amount NOT NULL DEFAULT 0,
    fx_rate          rate_8      NOT NULL DEFAULT 1,
    unrealised_pnl   money_amount,
    derived_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    source_watermark BIGINT      NOT NULL,   -- max(transaction_lines.sequence_no) consumed
    PRIMARY KEY (portfolio_id, security_id, as_of, basis)
);
CREATE INDEX idx_posmat_asof ON positions_materialized(as_of, basis);

CREATE TABLE valuations (
    id                   UUID PRIMARY KEY,
    portfolio_id         UUID        NOT NULL,
    as_of                DATE        NOT NULL,
    base_currency        ccy         NOT NULL,
    status               VARCHAR(12) NOT NULL DEFAULT 'DRAFT'
                         CHECK (status IN ('DRAFT','FINAL','SUPERSEDED')),
    settled_cash         money_amount NOT NULL DEFAULT 0,
    unsettled_receivable money_amount NOT NULL DEFAULT 0,
    unsettled_payable    money_amount NOT NULL DEFAULT 0,
    investments_market_value money_amount NOT NULL DEFAULT 0,
    accrued_profit       money_amount NOT NULL DEFAULT 0,
    accrued_fees         money_amount NOT NULL DEFAULT 0,
    other_assets         money_amount NOT NULL DEFAULT 0,
    other_liabilities    money_amount NOT NULL DEFAULT 0,
    net_asset_value      money_amount NOT NULL DEFAULT 0,
    units_in_issue       quantity,
    nav_per_unit         rate_8,
    price_exception_count INT        NOT NULL DEFAULT 0,
    engine_version       VARCHAR(16) NOT NULL,
    inputs_sha256        CHAR(64)    NOT NULL,   -- reproducibility (guide §1)
    revaluation_transaction_id UUID REFERENCES transactions_ledger(id),
    computed_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    finalised_by_user_id BIGINT,
    finalised_at         TIMESTAMPTZ
);
CREATE UNIQUE INDEX uq_valuation_final ON valuations(portfolio_id, as_of) WHERE status <> 'SUPERSEDED';

CREATE TABLE valuation_lines (
    valuation_id   UUID NOT NULL REFERENCES valuations(id),
    security_id    UUID NOT NULL REFERENCES securities(id),
    quantity       quantity NOT NULL,
    price_id       UUID REFERENCES prices(id),
    market_price   rate_8,
    price_age_days SMALLINT NOT NULL DEFAULT 0,
    price_stale    BOOLEAN  NOT NULL DEFAULT FALSE,
    market_value   money_amount NOT NULL,
    accrued_profit money_amount NOT NULL DEFAULT 0,
    currency       ccy NOT NULL,
    fx_rate        rate_8 NOT NULL DEFAULT 1,
    market_value_base money_amount NOT NULL,
    PRIMARY KEY (valuation_id, security_id)
);

CREATE TABLE day_locks (
    business_date   DATE        PRIMARY KEY,
    status          VARCHAR(16) NOT NULL DEFAULT 'OPEN'
                    CHECK (status IN ('OPEN','PREFLIGHT_FAILED','LOCKED','REOPENED')),
    preflight_at    TIMESTAMPTZ,
    locked_by_user_id BIGINT,
    locked_at       TIMESTAMPTZ,
    reopened_by_user_id BIGINT,
    reopened_at     TIMESTAMPTZ,
    reopen_reason   TEXT,
    reopen_approval_id UUID REFERENCES approvals(id),
    portfolios_valued INT      NOT NULL DEFAULT 0,
    aum_base        money_amount,
    CONSTRAINT reopen_justified CHECK (status <> 'REOPENED' OR
        (reopen_approval_id IS NOT NULL AND length(btrim(reopen_reason)) >= 20)),
    CONSTRAINT locked_attributed CHECK (status <> 'LOCKED' OR locked_by_user_id IS NOT NULL)
);

CREATE TABLE day_close_gate_results (
    business_date DATE        NOT NULL REFERENCES day_locks(business_date),
    attempt_no    INT         NOT NULL,
    gate_code     VARCHAR(32) NOT NULL,
    severity      VARCHAR(8)  NOT NULL CHECK (severity IN ('HARD','SOFT')),
    passed        BOOLEAN     NOT NULL,
    detail        TEXT        NOT NULL,
    item_count    INT         NOT NULL DEFAULT 0,
    evaluated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (business_date, attempt_no, gate_code)
);
```

### 2.10 Reconciliation

```sql
CREATE TABLE bank_statements (
    id              UUID PRIMARY KEY,
    cash_account_id UUID        NOT NULL REFERENCES portfolio_cash_accounts(id),
    statement_date  DATE        NOT NULL,
    opening_balance money_amount NOT NULL,
    closing_balance money_amount NOT NULL,
    currency        ccy         NOT NULL,
    file_document_id UUID,
    file_sha256     CHAR(64),
    source          VARCHAR(16) NOT NULL CHECK (source IN ('UPLOAD','API','CUSTODIAN')),
    uploaded_by_user_id BIGINT  NOT NULL,
    uploaded_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (cash_account_id, statement_date)
);

CREATE TABLE bank_statement_lines (
    id            UUID PRIMARY KEY,
    statement_id  UUID        NOT NULL REFERENCES bank_statements(id),
    line_no       INT         NOT NULL,
    value_date    DATE        NOT NULL,
    description   TEXT        NOT NULL,
    reference     VARCHAR(120),
    amount        money_amount NOT NULL,     -- signed
    currency      ccy         NOT NULL,
    matched_transaction_id UUID REFERENCES transactions_ledger(id),
    matched_expected_income_id UUID REFERENCES expected_income_items(id),
    match_state   VARCHAR(16) NOT NULL DEFAULT 'UNMATCHED'
                  CHECK (match_state IN ('UNMATCHED','AUTO_MATCHED','MANUAL_MATCHED','DISPUTED')),
    UNIQUE (statement_id, line_no)
);

CREATE TABLE reconciliations (
    id              UUID PRIMARY KEY,
    recon_type      VARCHAR(16) NOT NULL CHECK (recon_type IN ('CASH_DAILY','SECURITIES_MONTHLY')),
    scope_ref       UUID,                    -- cash account or custodian
    as_of           DATE        NOT NULL,
    status          VARCHAR(16) NOT NULL DEFAULT 'OPEN'
                    CHECK (status IN ('OPEN','COMPLETE','SIGNED_OFF')),
    matched_count   INT         NOT NULL DEFAULT 0,
    break_count     INT         NOT NULL DEFAULT 0,
    internal_total  money_amount NOT NULL DEFAULT 0,
    external_total  money_amount NOT NULL DEFAULT 0,
    prepared_by_user_id BIGINT  NOT NULL,
    -- CoB regs 28-30: the reconciler must not be the payment approver.
    signed_off_by_user_id BIGINT,
    signed_off_at   TIMESTAMPTZ,
    CONSTRAINT recon_segregation CHECK (signed_off_by_user_id IS NULL
        OR signed_off_by_user_id <> prepared_by_user_id),
    UNIQUE (recon_type, scope_ref, as_of)
);

CREATE TABLE reconciliation_breaks (
    id             UUID PRIMARY KEY,
    reconciliation_id UUID     NOT NULL REFERENCES reconciliations(id),
    portfolio_id   UUID,
    security_id    UUID REFERENCES securities(id),
    break_type     VARCHAR(28) NOT NULL CHECK (break_type IN
        ('AMOUNT_MISMATCH','MISSING_INTERNAL','MISSING_EXTERNAL','TIMING','QUANTITY_MISMATCH','UNKNOWN_REFERENCE')),
    internal_value money_amount,
    external_value money_amount,
    difference     money_amount NOT NULL,
    currency       ccy         NOT NULL,
    owner_user_id  BIGINT      NOT NULL,
    status         VARCHAR(16) NOT NULL DEFAULT 'OPEN'
                   CHECK (status IN ('OPEN','INVESTIGATING','RESOLVED','WRITTEN_OFF')),
    resolution_note TEXT,
    resolved_by_user_id BIGINT,
    resolved_at    TIMESTAMPTZ,
    age_business_days INT      NOT NULL DEFAULT 0,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT resolution_required CHECK (status NOT IN ('RESOLVED','WRITTEN_OFF')
        OR (length(btrim(coalesce(resolution_note,''))) >= 10 AND resolved_by_user_id IS NOT NULL))
);
CREATE INDEX idx_breaks_open ON reconciliation_breaks(status) WHERE status IN ('OPEN','INVESTIGATING');
```

### 2.11 Mandate rules, fee terms and pre-trade checks

```sql
CREATE TABLE mandate_rules (
    id                  UUID PRIMARY KEY,
    mandate_version_id  UUID        NOT NULL,     -- IPS document version
    scope               VARCHAR(12) NOT NULL CHECK (scope IN ('PORTFOLIO','FUND','FIRM')),
    rule_type           VARCHAR(32) NOT NULL CHECK (rule_type IN (
        'ASSET_CLASS_BAND','SINGLE_SECURITY_CAP','ISSUER_CAP','RELATED_PARTY_CAP',
        'COUNTERPARTY_CAP','CURRENCY_CAP','MIN_CASH','MAX_TENOR_MONTHS',
        'RESTRICTED_LIST','CREDIT_RATING_FLOOR','LIQUIDITY_FLOOR')),
    measure             VARCHAR(32) NOT NULL CHECK (measure IN (
        'PCT_OF_PORTFOLIO_NAV','PCT_OF_FIRM_AUM','ABSOLUTE_BASE_CCY','MONTHS','BOOLEAN')),
    scope_key           VARCHAR(80),              -- asset class code, issuer id, currency...
    operator            VARCHAR(6)  NOT NULL CHECK (operator IN ('LTE','GTE','EQ','BETWEEN','NOT_IN')),
    threshold_min       rate_8,
    threshold_max       rate_8,
    severity            VARCHAR(8)  NOT NULL CHECK (severity IN ('HARD','SOFT')),
    window              VARCHAR(12) NOT NULL DEFAULT 'POINT_IN_TIME'
                        CHECK (window IN ('POINT_IN_TIME','ROLLING_5D','ROLLING_30D','MONTH_END')),
    applies_pre_trade   BOOLEAN     NOT NULL DEFAULT TRUE,
    applies_post_trade  BOOLEAN     NOT NULL DEFAULT TRUE,
    source_clause       VARCHAR(60),              -- IPS clause or regulation reference
    effective_from      DATE        NOT NULL,
    effective_to        DATE,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT threshold_shape CHECK (
        (operator = 'BETWEEN' AND threshold_min IS NOT NULL AND threshold_max IS NOT NULL)
        OR (operator <> 'BETWEEN' AND (threshold_min IS NOT NULL OR threshold_max IS NOT NULL
            OR rule_type IN ('RESTRICTED_LIST'))))
);
CREATE INDEX idx_mandate_rules_lookup ON mandate_rules(mandate_version_id, effective_from);

-- Licensing Regs 2025 reg 39, seeded as a firm-scoped rule.
INSERT INTO mandate_rules (id, mandate_version_id, scope, rule_type, measure, operator,
                           threshold_max, severity, source_clause, effective_from)
VALUES (gen_random_uuid(), '00000000-0000-0000-0000-000000000000', 'FIRM',
        'RELATED_PARTY_CAP','PCT_OF_FIRM_AUM','LTE', 10.0, 'HARD',
        'Licensing Regs 2025 reg 39', '2025-12-11');

CREATE TABLE mandate_fee_terms (
    id                 UUID PRIMARY KEY,
    mandate_version_id UUID        NOT NULL,
    fee_type           VARCHAR(16) NOT NULL CHECK (fee_type IN ('MANAGEMENT','PERFORMANCE','ADMIN')),
    fee_base           VARCHAR(16) NOT NULL CHECK (fee_base IN ('CLOSING_NAV','AVERAGE_DAILY_NAV','COMMITTED_CAPITAL')),
    annual_rate_bps    INT,
    day_count_convention VARCHAR(12) NOT NULL REFERENCES day_count_conventions(code),
    accrual_frequency  VARCHAR(12) NOT NULL DEFAULT 'DAILY' CHECK (accrual_frequency IN ('DAILY','MONTHLY')),
    invoice_frequency  VARCHAR(12) NOT NULL DEFAULT 'MONTHLY',
    hurdle_rate_bps    INT,
    high_water_mark    BOOLEAN     NOT NULL DEFAULT FALSE,
    effective_from     DATE        NOT NULL,
    effective_to       DATE
);

CREATE TABLE mandate_fee_tiers (
    fee_terms_id  UUID NOT NULL REFERENCES mandate_fee_terms(id),
    tier_no       SMALLINT NOT NULL,
    lower_bound   money_amount NOT NULL,
    upper_bound   money_amount,
    rate_bps      INT NOT NULL,
    PRIMARY KEY (fee_terms_id, tier_no)
);

-- CoB reg 4: the suitability and limit record for each discretionary transaction.
CREATE TABLE pre_trade_checks (
    id                 UUID PRIMARY KEY,
    order_id           UUID,
    portfolio_id       UUID        NOT NULL,
    security_id        UUID        NOT NULL REFERENCES securities(id),
    side               VARCHAR(6)  NOT NULL CHECK (side IN ('BUY','SELL')),
    quantity           quantity    NOT NULL,
    estimated_price    rate_8      NOT NULL,
    mandate_version_id UUID        NOT NULL,
    risk_profile_code  VARCHAR(20) NOT NULL,
    suitability_outcome VARCHAR(8) NOT NULL CHECK (suitability_outcome IN ('PASS','WARN','BLOCK')),
    overall_outcome    VARCHAR(8)  NOT NULL CHECK (overall_outcome IN ('PASS','WARN','BLOCK')),
    snapshot_sha256    CHAR(64)    NOT NULL,
    results            JSONB       NOT NULL,
    checked_by_user_id BIGINT      NOT NULL,
    checked_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_ptc_order ON pre_trade_checks(order_id);

CREATE TABLE mandate_breaches (
    id                 UUID PRIMARY KEY,
    portfolio_id       UUID        NOT NULL,
    mandate_rule_id    UUID        NOT NULL REFERENCES mandate_rules(id),
    detected_on        DATE        NOT NULL,
    breach_kind        VARCHAR(8)  NOT NULL CHECK (breach_kind IN ('ACTIVE','PASSIVE')),
    measured_value     rate_8      NOT NULL,
    threshold_value    rate_8      NOT NULL,
    severity           VARCHAR(8)  NOT NULL,
    cause              TEXT,
    owner_user_id      BIGINT      NOT NULL,
    status             VARCHAR(16) NOT NULL DEFAULT 'OPEN'
                       CHECK (status IN ('OPEN','REVIEWED','RESOLVED','ACCEPTED')),
    reviewed_by_user_id BIGINT,
    reviewed_at        TIMESTAMPTZ,
    resolution_note    TEXT,
    resolved_at        TIMESTAMPTZ,
    -- CoB reg 27: material breaches notified to the CMA within 24 hours.
    notifiable         BOOLEAN     NOT NULL DEFAULT FALSE,
    notified_at        TIMESTAMPTZ,
    CONSTRAINT breach_resolution CHECK (status <> 'RESOLVED'
        OR length(btrim(coalesce(resolution_note,''))) >= 10),
    UNIQUE (portfolio_id, mandate_rule_id, detected_on)
);
CREATE INDEX idx_breach_unreviewed ON mandate_breaches(status, detected_on) WHERE status = 'OPEN';
```

### 2.12 Audit log and idempotency

```sql
CREATE TABLE audit_log (
    id            BIGSERIAL PRIMARY KEY,
    occurred_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    actor_user_id BIGINT,
    actor_name    VARCHAR(160) NOT NULL,
    actor_ip      INET,
    request_id    UUID,
    module        VARCHAR(40)  NOT NULL,
    entity_type   VARCHAR(60)  NOT NULL,
    entity_id     VARCHAR(80)  NOT NULL,
    action        VARCHAR(40)  NOT NULL,   -- CREATE UPDATE APPROVE REJECT REVERSE LOCK REOPEN
                                           -- PRICE_OVERRIDE_APPROVAL ...
    field_name    VARCHAR(80),
    old_value     JSONB,
    new_value     JSONB,
    comment       TEXT,
    -- Tamper evidence across the 7-year retention window.
    prev_hash     CHAR(64),
    row_hash      CHAR(64) NOT NULL,
    retain_until  DATE NOT NULL
);
CREATE INDEX idx_audit_entity ON audit_log(entity_type, entity_id, occurred_at DESC);
CREATE INDEX idx_audit_actor  ON audit_log(actor_user_id, occurred_at DESC);
CREATE INDEX idx_audit_retain ON audit_log(retain_until);

CREATE TABLE api_idempotency_keys (
    key            VARCHAR(80) PRIMARY KEY,
    endpoint       VARCHAR(120) NOT NULL,
    actor_user_id  BIGINT      NOT NULL,
    request_sha256 CHAR(64)    NOT NULL,
    response_status INT,
    response_body  JSONB,
    state          VARCHAR(12) NOT NULL DEFAULT 'IN_FLIGHT'
                   CHECK (state IN ('IN_FLIGHT','COMPLETED','FAILED')),
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    completed_at   TIMESTAMPTZ,
    expires_at     TIMESTAMPTZ NOT NULL DEFAULT now() + INTERVAL '90 days'
);
```

### 2.13 New permission codes

Added to `services/rbac.go`; `defaultsRevision` (currently `2026-10-26`) **must** be bumped or
existing deployments never receive them.

```
ledger:read            ledger:write           ledger:post            ledger:reverse
cashflows:write        prices:read            prices:write           prices:override
prices:override_approve                       corporate_actions:read corporate_actions:write
valuation:run          valuation:finalise     dayclose:preflight     dayclose:lock
dayclose:reopen        recon:prepare          recon:signoff          mandate_rules:write
breaches:review        securities:read        securities:write       securities:approve
```

---

## 3. API Specification

Base path `/api/v2`. All endpoints require `Authorization: Bearer <JWT>` and pass
`auth.Authenticate` then `auth.RequirePermission(...)`. Identity-level gates (maker ≠ checker)
live in the service, per `CLAUDE.md`.

### 3.1 Conventions

- **Idempotency.** Every `POST` that creates financial state requires `Idempotency-Key`
  (≤80 chars, client-generated UUIDv4). Replay with an identical body returns the stored response
  and `Idempotency-Replayed: true`. Replay with a different body returns `409 E_IDEMPOTENCY_CONFLICT`.
- **Dates.** `date` fields are `YYYY-MM-DD` in Africa/Nairobi. Timestamps are RFC 3339 UTC.
- **Money.** Serialised as JSON **strings** to preserve scale: `{"amount":"4339125.00","currency":"KES"}`.
  Quantities likewise.
- **Errors.** `{"error":{"code":"E_DAY_LOCKED","message":"...","details":{...}}}`.
- **Pagination.** `?limit=` (≤200, default 50) `&cursor=`; responses carry `next_cursor`.

### 3.2 Error codes

| Code | HTTP | Meaning |
|---|---|---|
| `E_VALIDATION` | 400 | schema or field-rule violation |
| `E_MISSING_SOURCE_OF_FUNDS` | 400 | CoB reg 26 not satisfied |
| `E_SETTLEMENT_BEFORE_TRADE` | 400 | settlement_date < trade_date |
| `E_UNBALANCED` | 422 | debits ≠ credits in base currency |
| `E_UNBALANCED_CURRENCY` | 422 | per-currency imbalance on a non-FX event |
| `E_SECURITY_NOT_APPROVED` | 422 | `universe_status <> 'APPROVED'` |
| `E_STALE_PRICE` | 422 | hard staleness rule breached and no override |
| `E_INSUFFICIENT_SETTLED_CASH` | 422 | withdrawal exceeds settled cash |
| `E_MANDATE_HARD_BREACH` | 422 | pre-trade simulation returned BLOCK |
| `E_SEGREGATION_VIOLATION` | 409 | maker attempted to approve own item |
| `E_DAY_LOCKED` | 409 | write on or before a locked business date |
| `E_DAY_CLOSE_BLOCKED` | 409 | one or more hard gates failed |
| `E_IDEMPOTENCY_CONFLICT` | 409 | key reused with a different body |
| `E_ALREADY_REVERSED` | 409 | original already has a reversal |
| `E_IMMUTABLE_ENTITY` | 409 | attempt to mutate a posted transaction |
| `E_APPROVAL_REQUIRED` | 409 | action needs an approved request |
| `E_FORBIDDEN` | 403 | permission or portfolio assignment missing |

### 3.3 Transactions and drafts

| Method | Path | Permission | Notes |
|---|---|---|---|
| `POST` | `/transactions/drafts` | `ledger:write` | creates a DRAFT; validates shape, dates, universe, cash sufficiency |
| `PATCH` | `/transactions/drafts/{id}` | `ledger:write` | maker-only, DRAFT-only; bumps `version`, appends a `transaction_draft_versions` row |
| `POST` | `/transactions/drafts/{id}/submit` | `ledger:write` | DRAFT → PENDING_APPROVAL, opens an `approvals` row |
| `POST` | `/transactions/drafts/{id}/approve` | `ledger:post` | checker ≠ maker; posts the ledger entry atomically |
| `POST` | `/transactions/drafts/{id}/reject` | `ledger:post` | requires `checker_comment` ≥ 10 chars |
| `GET` | `/transactions` | `ledger:read` | filters: `portfolio_id, type, from, to, security_id, status` |
| `GET` | `/transactions/{id}` | `ledger:read` | header + lines + approval + reversal links |
| `POST` | `/transactions/{id}/reverse` | `ledger:reverse` | body: `reason` ≥ 20 chars; own maker-checker cycle |

**`POST /transactions/drafts` request schema (trade):**

```json
{
  "transaction_type": "TRADE_BUY",
  "portfolio_id": "f2c1…",
  "order_id": "a19b…",
  "security_id": "7d4e…",
  "trade_date": "2026-11-02",
  "settlement_date": null,
  "quantity": "100000.00000000",
  "unit_price": "42.75000000",
  "currency": "KES",
  "fx_rate": "1.00000000",
  "costs": [{ "kind": "COMMISSION", "amount": "64125.00", "currency": "KES" }],
  "narration": "NSE purchase per order ODR000412",
  "maker_comment": "Within equity band; pre-trade check PTC-9931 PASS"
}
```

Validation rules:

| Field | Rule | Error |
|---|---|---|
| `transaction_type` | in enum; must match the payload shape | `E_VALIDATION` |
| `security_id` | exists; `universe_status = 'APPROVED'`; `shariah_status = 'APPROVED'` | `E_SECURITY_NOT_APPROVED` |
| `trade_date` | business day on the security's calendar; `>` max locked date | `E_DAY_LOCKED` |
| `settlement_date` | omitted ⇒ derived from `settlement_rules`; supplied ⇒ `>= trade_date` and a business day | `E_SETTLEMENT_BEFORE_TRADE` |
| `quantity` | `> 0`; scale ≤ 8; for SELL, `<=` position on `trade_date` | `E_VALIDATION` |
| `unit_price` | `> 0`; scale ≤ 8 | `E_VALIDATION` |
| `currency` | equals `securities.currency` | `E_CURRENCY_MISMATCH` |
| `fx_rate` | required when `currency <> portfolio base`; must exist in `exchange_rates` for `trade_date` | `E_VALIDATION` |
| BUY | simulated settled cash on `settlement_date` ≥ consideration, else WARN (soft) | — |
| — | pre-trade mandate simulation must not return BLOCK | `E_MANDATE_HARD_BREACH` |

### 3.4 Client cash flows

| Method | Path | Permission |
|---|---|---|
| `POST` | `/portfolios/{id}/cash-flows` | `cashflows:write` |
| `GET` | `/portfolios/{id}/cash-flows` | `ledger:read` |

```json
{
  "direction": "DEPOSIT",
  "amount": "5000000.00",
  "currency": "KES",
  "value_date": "2026-11-02",
  "cash_account_id": "11aa…",
  "source_of_funds": {
    "category": "BUSINESS_INCOME",
    "description": "Proceeds of trading operations, Q3 2026 management accounts attached",
    "document_id": "9f0c…"
  },
  "bank_reference": "FT26306K7Q2X"
}
```

Rules: `cash_account_id` must belong to the portfolio, be `TRUST`, open on `value_date`, and
currency-matched; `source_of_funds.description` ≥ 10 chars (`E_MISSING_SOURCE_OF_FUNDS`);
withdrawals require settled cash ≥ amount on `value_date` (`E_INSUFFICIENT_SETTLED_CASH`); an AML
screen is invoked and `BLOCKED` prevents posting.

### 3.5 Positions and cash

| Method | Path | Query | Permission |
|---|---|---|---|
| `GET` | `/portfolios/{id}/positions` | `as_of`, `basis=TRADE_DATE\|SETTLEMENT_DATE`, `include_valuation=bool`, `source=DERIVED\|MATERIALIZED` | `portfolios:read` |
| `GET` | `/portfolios/{id}/cash` | `as_of` | `portfolios:read` |
| `GET` | `/portfolios/{id}/transactions` | `from`, `to` | `ledger:read` |

`GET /portfolios/{id}/cash` response:

```json
{
  "as_of": "2026-10-31",
  "balances": [{
      "currency": "KES",
      "settled_cash": "3418220.15",
      "unsettled_receivable": "2783610.00",
      "unsettled_payable": "4339125.00",
      "projected_cash": "1862705.15"
  }],
  "source": "DERIVED",
  "watermark": 884213
}
```

### 3.6 Prices

| Method | Path | Permission | Notes |
|---|---|---|---|
| `POST` | `/prices:bulk` | `prices:write` | ≤5,000 rows; per-row result; feed sources only |
| `GET` | `/prices` | `prices:read` | `security_id`, `from`, `to`, `price_type` |
| `GET` | `/prices/exceptions` | `prices:read` | `as_of`; missing and stale per `price_staleness_rules` |
| `POST` | `/price-overrides` | `prices:override` | creates request + approval; never writes a price |
| `POST` | `/price-overrides/{id}/approve` | `prices:override_approve` | checker ≠ maker; supersedes prior ACTIVE, inserts new ACTIVE, writes `audit_log` `PRICE_OVERRIDE_APPROVAL` |
| `POST` | `/price-overrides/{id}/reject` | `prices:override_approve` | |

### 3.7 Corporate actions and income

| Method | Path | Permission |
|---|---|---|
| `POST` | `/corporate-actions/forecast:run` | `corporate_actions:write` |
| `GET` | `/corporate-actions` | `corporate_actions:read` |
| `POST` | `/corporate-actions/{id}/confirm` | `corporate_actions:write` |
| `GET` | `/expected-income` | `corporate_actions:read` |
| `POST` | `/expected-income/{id}/match` | `corporate_actions:write` |
| `POST` | `/bank-statements` | `recon:prepare` |
| `POST` | `/reconciliations/{id}/signoff` | `recon:signoff` |
| `PATCH` | `/reconciliation-breaks/{id}` | `recon:prepare` |

### 3.8 Valuation and day close

| Method | Path | Permission | Notes |
|---|---|---|---|
| `POST` | `/valuations:run` | `valuation:run` | `{as_of, portfolio_ids?, dry_run?}`; idempotent per `(portfolio, as_of)` |
| `GET` | `/valuations` | `portfolios:read` | `portfolio_id`, `as_of` |
| `GET` | `/valuations/{id}` | `portfolios:read` | header + lines + inputs hash |
| `POST` | `/day-close/{date}/preflight` | `dayclose:preflight` | returns every gate with pass/fail and counts |
| `POST` | `/day-close/{date}/lock` | `dayclose:lock` | `E_DAY_CLOSE_BLOCKED` if any HARD gate fails |
| `POST` | `/day-close/{date}/reopen` | `dayclose:reopen` | needs approved `DAY_REOPEN` request + reason ≥ 20 chars |
| `GET` | `/day-close` | `dayclose:preflight` | lock calendar |

**Preflight response:**

```json
{
  "business_date": "2026-10-31",
  "attempt_no": 3,
  "can_lock": false,
  "gates": [
    {"code":"RECON_BREAKS_OPEN",    "severity":"HARD","passed":false,"item_count":2,
     "detail":"2 open cash breaks on CBA-TRUST-001"},
    {"code":"BREACHES_UNREVIEWED",  "severity":"HARD","passed":false,"item_count":1,
     "detail":"Equity band 31.40% vs 30.00% on P-001"},
    {"code":"APPROVALS_PENDING",    "severity":"HARD","passed":false,"item_count":1,
     "detail":"1 draft awaiting approval with trade_date <= 2026-10-31"},
    {"code":"PRICES_STALE",         "severity":"HARD","passed":false,"item_count":1,
     "detail":"KQ.NSE last priced 2026-10-24 (4 business days, limit 3)"},
    {"code":"VALUATIONS_COMPLETE",  "severity":"HARD","passed":true, "item_count":14,"detail":"14 of 14"},
    {"code":"TRIAL_BALANCE_BALANCED","severity":"HARD","passed":true,"item_count":0,"detail":"0.00 difference"},
    {"code":"EXPECTED_INCOME_OVERDUE","severity":"SOFT","passed":false,"item_count":1,
     "detail":"1 distribution unmatched 6 business days after pay date"}
  ]
}
```

### 3.9 Pre-trade simulation

`POST /compliance/pre-trade-check` — permission `orders:write`.

```json
{ "portfolio_id":"f2c1…", "security_id":"7d4e…", "side":"BUY",
  "quantity":"100000", "estimated_price":"42.75", "trade_date":"2026-11-02" }
```

```json
{ "check_id":"PTC-9931", "overall_outcome":"WARN", "suitability_outcome":"PASS",
  "snapshot_sha256":"9c1f…", "as_of":"2026-10-31",
  "results":[
    {"rule_id":"…","rule_type":"ASSET_CLASS_BAND","scope_key":"EQUITY","severity":"HARD",
     "measure":"PCT_OF_PORTFOLIO_NAV","before":"26.8100","after":"29.4200",
     "threshold_max":"30.0000","outcome":"PASS"},
    {"rule_id":"…","rule_type":"ISSUER_CAP","scope_key":"issuer:3b2a…","severity":"SOFT",
     "before":"9.1000","after":"11.3000","threshold_max":"10.0000","outcome":"WARN"},
    {"rule_id":"…","rule_type":"RELATED_PARTY_CAP","scope":"FIRM","severity":"HARD",
     "before":"6.4400","after":"6.4400","threshold_max":"10.0000","outcome":"PASS"}]}
```

---

## 4. Core Business Logic

Go skeletons follow repository convention: `internal/services` owns all business rules and DB
access; handlers bind and serialise; `services.Error` carries the HTTP status.

### 4.1 Money type

```go
// internal/money/money.go
type Amount struct {
    Value    decimal.Decimal
    Currency string
}

const (
    CalcScale    = 8 // every intermediate step
    PresentScale = 2 // persisted and presented monetary values
)

// Round applies bankers rounding (half to even) at the presentation scale.
func (a Amount) Round() Amount {
    return Amount{Value: a.Value.RoundBank(PresentScale), Currency: a.Currency}
}

func (a Amount) Value_() (driver.Value, error) { return a.Value.StringFixed(CalcScale), nil }
```

Rounding policy, applied without exception:

| Quantity | Scale | Rule |
|---|---|---|
| Intermediate arithmetic | 8 | no rounding until the step completes |
| Persisted monetary amount | 2 | `RoundBank` |
| Quantity | 8 | `RoundBank` |
| Price, FX rate | 8 | `RoundBank` |
| Percentage measures | 4 | `RoundBank` |
| Accrual series | 2 | cumulative method (§4.6) — the series, not the day, is rounded |
| Cost relief on disposal | 2 | proportional to cost, never `avg_cost × qty` |
| Any fraction of an amount | 8 | multiply first, divide last (`ProRate`); never round the fraction before applying it |

### 4.2 Posting engine

```go
// PostTransaction writes one balanced, immutable ledger entry. Called only by
// the approve path: nothing reaches the ledger without a checker.
func PostTransaction(actor *models.User, draft *models.TransactionDraft) (*models.LedgerTransaction, error) {
    if draft.CreatedByUserID == actor.ID {
        return nil, Forbidden("Whoever captured this transaction cannot also post it")
    }
    if draft.State != DraftPendingApproval {
        return nil, Conflict("This draft is not awaiting approval")
    }

    lines, err := buildLines(draft) // type-specific; see 4.3
    if err != nil {
        return nil, err
    }
    if err := assertBalanced(lines); err != nil { // belt to the trigger's braces
        return nil, err
    }

    var posted *models.LedgerTransaction
    err = DB.Transaction(func(tx *gorm.DB) error {
        // Serialise against a concurrent day-close for every date touched.
        for _, d := range distinctValueDates(lines) {
            if err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtext($1))`,
                "dayclose:"+d).Error; err != nil {
                return err
            }
        }
        if err := assertDatesOpen(tx, lines); err != nil {
            return err
        }

        header := models.LedgerTransaction{
            ID: uuid.NewString(), Reference: nextReference(tx, "TXN"),
            TransactionType: draft.TransactionType, PortfolioID: draft.PortfolioID,
            TradeDate: draft.TradeDate, SettlementDate: draft.SettlementDate,
            BaseCurrency: draft.BaseCurrency, Payload: draft.Payload,
            PayloadSHA256: draft.PayloadSHA256, Status: LedgerPosted,
            ApprovalID: draft.ApprovalID, EnteredByUserID: draft.CreatedByUserID,
            ApprovedByUserID: actor.ID, IdempotencyKey: draft.IdempotencyKey,
        }
        if err := tx.Create(&header).Error; err != nil {
            return err
        }
        for i := range lines {
            lines[i].TransactionID = header.ID
            lines[i].LineNo = int16(i + 1)
        }
        if err := tx.Create(&lines).Error; err != nil { // deferred trigger fires at COMMIT
            return err
        }
        if err := tx.Model(draft).Updates(map[string]any{
            "state": DraftPosted, "posted_transaction_id": header.ID}).Error; err != nil {
            return err
        }
        posted = &header
        return nil
    })
    if err != nil {
        return nil, err
    }

    RecordAudit(actor, AuditModuleLedger, "Posted transaction", posted.Reference,
        auditDiff(nil, posted))
    enqueueMaterialisation(posted.PortfolioID, earliestValueDate(lines))
    return posted, nil
}
```

### 4.3 Line builders (the double-entry rules)

| Event | Debit | Credit | `value_date` |
|---|---|---|---|
| `CASH_DEPOSIT` | C1010 Trust Cash | C3010 Client Capital — Contributions | settlement |
| `CASH_WITHDRAWAL` | C3020 Client Capital — Withdrawals | C1010 Trust Cash | settlement |
| `TRADE_BUY` | C1030 Investments at Cost (qty +); C5020 Costs *(FVTPL)* | C2010 Unsettled Purchases Payable | trade |
| `TRADE_SELL` | C1020 Unsettled Sales Receivable; C5020 Costs; C5030 Realised Loss *(if any)* | C1030 Investments at Cost (qty −); C4030 Realised Gain *(if any)* | trade |
| `TRADE_SETTLEMENT` (buy) | C2010 Payable | C1010 Trust Cash | settlement |
| `TRADE_SETTLEMENT` (sell) | C1010 Trust Cash | C1020 Receivable | settlement |
| `PROFIT_ACCRUAL` | C1040 Accrued Profit Receivable | C4010 Profit Income | accrual date |
| `PROFIT_DISTRIBUTION` | C1010 Trust Cash (net); C1045 WHT Recoverable | C1040 Accrued Profit Receivable | pay date |
| `DIVIDEND` | C1050 Dividend Receivable → C1010 on receipt | C4020 Dividend Income | ex date / pay date |
| `MATURITY` | C1010 Trust Cash | C1030 Investments at Cost (qty −); C4010 residual profit | maturity |
| `FEE_ACCRUAL` | C5010 Management Fee Expense | C2020 Management Fee Payable | accrual date |
| `FEE_SETTLEMENT` | C2020 Management Fee Payable | C1010 Trust Cash | payment |
| `FX_CONVERSION` | C1010 Cash (target ccy) | C1010 Cash (source ccy); C4040 FX Gain *or* Dr C5040 FX Loss | settlement |
| `REVALUATION` | C1035 Carrying Adjustment *(or Cr)* | C3040 Unrealised Revaluation Reserve *(or Dr)* | valuation date |
| `REVERSAL` | exact mirror of the original | exact mirror | original's `value_date` |

Transaction costs capitalise into C1030 when `securities.ifrs_classification <> 'FVTPL'`
(IFRS 9; CoB reg 35).

### 4.4 Reversal

```go
func ReverseTransaction(actor *models.User, id, reason string) (*models.LedgerTransaction, error) {
    if len(strings.TrimSpace(reason)) < 20 {
        return nil, BadRequest("State in at least 20 characters why this entry is being reversed")
    }
    original, lines, err := loadPosted(id)
    if err != nil {
        return nil, err
    }
    if original.Reversed {
        return nil, Conflict("This transaction has already been reversed")
    }
    if original.EnteredByUserID == actor.ID {
        return nil, Forbidden("Whoever captured the entry cannot also reverse it")
    }
    // A reversal carries the original's value_dates, so a locked period must be
    // reopened under approval, or the correction dated in the open period.
    if err := assertDatesOpenFor(lines); err != nil {
        return nil, Conflict(err.Error() +
            " — reopen the day under approval, or post a current-dated correction")
    }

    mirrored := make([]models.TransactionLine, 0, len(lines))
    for _, l := range lines {
        m := l
        m.ID, m.Side = uuid.NewString(), flip(l.Side)
        m.Quantity = l.Quantity.Neg()
        mirrored = append(mirrored, m)
    }
    // ... create REVERSAL header with ReversalOfTransactionID = original.ID,
    // insert mirrored lines, then the single permitted UPDATE on the original:
    //   reversed = true, reversed_by_transaction_id = reversal.ID, status = 'REVERSED'
}
```

### 4.5 Derivation queries

```sql
-- Holdings, trade-date basis, as at :as_of
SELECT l.portfolio_id,
       l.security_id,
       SUM(l.quantity)                                           AS quantity,
       SUM(CASE WHEN l.side='DEBIT' THEN l.base_amount
                ELSE -l.base_amount END)                          AS cost_base
FROM   transaction_lines l
JOIN   transactions_ledger t ON t.id = l.transaction_id
WHERE  l.account_role = 'HOLDING'
  AND  l.portfolio_id = :portfolio_id
  AND  l.value_date  <= :as_of
  AND  t.status IN ('POSTED','REVERSED')   -- reversals carry their own contra lines
GROUP BY 1,2
HAVING SUM(l.quantity) <> 0;

-- Cash: settled, and the two pending-settlement legs, by currency
SELECT currency,
       SUM(CASE WHEN account_role='CASH'
                THEN CASE WHEN side='DEBIT' THEN amount ELSE -amount END ELSE 0 END) AS settled_cash,
       SUM(CASE WHEN account_role='RECEIVABLE_SETTLEMENT'
                THEN CASE WHEN side='DEBIT' THEN amount ELSE -amount END ELSE 0 END) AS unsettled_receivable,
       SUM(CASE WHEN account_role='PAYABLE_SETTLEMENT'
                THEN CASE WHEN side='CREDIT' THEN amount ELSE -amount END ELSE 0 END) AS unsettled_payable
FROM   transaction_lines
WHERE  portfolio_id = :portfolio_id AND value_date <= :as_of
GROUP BY currency;
```

Weighted-average cost, replayed deterministically by `(value_date, sequence_no)`:

```go
// Proportional relief keeps cost and quantity exactly consistent; avg × qty drifts.
func replayCostBasis(lines []models.TransactionLine) (qty, cost decimal.Decimal) {
    for _, l := range lines { // ORDER BY value_date, sequence_no
        if l.Quantity.IsPositive() {
            qty, cost = qty.Add(l.Quantity), cost.Add(l.BaseAmount)
            continue
        }
        sold := l.Quantity.Abs()
        relieved := cost.Mul(sold).Div(qty).RoundBank(2) // proportional, not avg × qty
        qty, cost = qty.Sub(sold), cost.Sub(relieved)
    }
    return qty, cost
}
```

**Materialisation is a cache, never a source.** `RebuildPositions(asOf, basis)` upserts
`positions_materialized` inside one transaction, stamping `source_watermark =
max(sequence_no)`. `VerifyMaterialisation(asOf)` re-runs the derivation and asserts equality; any
divergence raises a `POSITIONS_DIVERGENT` hard gate on day close.

### 4.6 Accruals

```go
// YearFraction returns the day count as a numerator over a denominator
// rather than as a decimal, so the division can be deferred until after the
// principal has been applied — see the note in AccrueProfit.
type Fraction struct{ Numerator, Denominator money.Numeric }

func YearFraction(convention string, from, to time.Time) Fraction {
    switch convention {
    case "ACT_365":
        return Fraction{days(from, to), money.NumericFromInt(365)}
    case "ACT_360":
        return Fraction{days(from, to), money.NumericFromInt(360)}
    case "D30_360":
        d1, d2 := from.Day(), to.Day()
        if d1 > 30 { d1 = 30 }
        if d2 == 31 && d1 >= 30 { d2 = 30 }
        n := 360*(to.Year()-from.Year()) + 30*(int(to.Month())-int(from.Month())) + (d2 - d1)
        return Fraction{money.NumericFromInt(int64(n)), money.NumericFromInt(360)}
    }
    return Fraction{}
}

// AccrueProfit posts the DIFFERENCE between the rounded cumulative accrual and
// what has already been posted. A per-day rounded amount drifts; the cumulative
// method is exact at every date, and the final period absorbs the residual —
// the same rule services/fixed_deposit_profit.go already applies.
func AccrueProfit(asOf time.Time, state *models.AccrualState, sec models.Security) (money.Amount, error) {
    base := sec.FaceValue // or the placement principal
    rate := sec.ProfitRatePct.Div(decimal.NewFromInt(100))
    frac := YearFraction(state.DayCountConvention, state.PeriodStart, asOf)

    // Multiply first, divide last. Working the fraction out as a decimal and
    // then scaling by it rounds the fraction to the calculation scale before
    // it meets the principal, and the principal multiplies those lost digits
    // back up into cents: 6,250,000 x (31/365) comes out 2 cents high that
    // way. money.Amount.ProRate makes the safe form the easy one, and
    // internal/money pins all three forms against each other in
    // TestCumulativeAccrualSeriesHasNoResidual.
    cumulative, err := base.Scale(rate).ProRate(frac.Numerator, frac.Denominator)
    if err != nil {
        return money.Amount{}, err
    }
    cumulative = cumulative.Money()
    delta, err := cumulative.Sub(state.CumulativePosted)
    if err != nil {
        return money.Amount{}, err
    }
    if delta.IsZero() {
        return money.Zero(state.Currency), nil
    }
    // Dr C1040 Accrued Profit Receivable / Cr C4010 Profit Income for delta
    return money.Amount{Value: delta, Currency: state.Currency}, nil
}
```

### 4.7 Price override

```go
func ApprovePriceOverride(actor *models.User, requestID string, comment string) (*models.Price, error) {
    req, approval, err := loadOverride(requestID)
    if err != nil { return nil, err }
    if approval.MakerUserID == actor.ID {
        return nil, Forbidden("Whoever requested the override cannot also approve it")
    }
    if req.State != OverridePending { return nil, Conflict("This override is not pending") }
    if err := assertDateOpen(req.PriceDate); err != nil { return nil, err }

    var created models.Price
    err = DB.Transaction(func(tx *gorm.DB) error {
        var prior models.Price
        hasPrior := tx.Where("security_id = ? AND price_date = ? AND price_type = ? AND status = 'ACTIVE'",
            req.SecurityID, req.PriceDate, req.PriceType).First(&prior).Error == nil

        created = models.Price{ID: uuid.NewString(), SecurityID: req.SecurityID,
            PriceDate: req.PriceDate, PriceType: req.PriceType, Price: req.ProposedPrice,
            Currency: req.Currency, Source: PriceSourceManualOverride, Status: PriceActive,
            OverrideRequestID: &req.ID, IngestedByUserID: &actor.ID}

        if hasPrior { // supersede, never overwrite
            if err := tx.Model(&prior).Updates(map[string]any{
                "status": PriceSuperseded, "superseded_by_price_id": created.ID}).Error; err != nil {
                return err
            }
        }
        if err := tx.Create(&created).Error; err != nil { return err }
        return tx.Model(approval).Updates(map[string]any{
            "state": ApprovalApproved, "checker_user_id": actor.ID,
            "checker_comment": comment, "decided_at": time.Now()}).Error
    })
    if err != nil { return nil, err }

    RecordAuditField(actor, AuditModulePrices, "PRICE_OVERRIDE_APPROVAL",
        "security:"+req.SecurityID+"@"+req.PriceDate, "price",
        req.PreviousPrice, req.ProposedPrice, req.Reason)
    invalidateValuations(req.SecurityID, req.PriceDate) // affected valuations → SUPERSEDED
    return &created, nil
}
```

### 4.8 Valuation and day close

```go
func RunValuation(asOf time.Time, portfolioID string) (*models.Valuation, error) {
    positions, err := DerivePositions(portfolioID, asOf, BasisTradeDate)
    if err != nil { return nil, err }

    val := models.Valuation{ID: uuid.NewString(), PortfolioID: portfolioID, AsOf: asOf,
        EngineVersion: ValuationEngineVersion}
    inputs := newInputHasher()

    for _, p := range positions {
        price, age, err := LatestActivePrice(p.SecurityID, asOf)   // carry-forward within the rule
        if err != nil { return nil, err }
        stale := IsStale(p.AssetClassCode, age)
        if stale && StalenessSeverity(p.AssetClassCode) == SeverityHard {
            val.PriceExceptionCount++
        }
        fx := FXRateOn(p.Currency, val.BaseCurrency, asOf)   // models.ExchangeRate
        mv := p.Quantity.Mul(price.Price)
        if p.PriceQuotation == QuotationPctPar {
            mv = p.FaceValue.Mul(price.Price).Div(decimal.NewFromInt(100))
        }
        accrued := AccruedProfitAt(p, asOf)

        line := models.ValuationLine{ValuationID: val.ID, SecurityID: p.SecurityID,
            Quantity: p.Quantity, PriceID: &price.ID, MarketPrice: price.Price,
            PriceAgeDays: age, PriceStale: stale, MarketValue: mv.RoundBank(2),
            AccruedProfit: accrued.RoundBank(2), Currency: p.Currency, FXRate: fx,
            MarketValueBase: mv.Mul(fx).RoundBank(2)}
        val.InvestmentsMarketValue = val.InvestmentsMarketValue.Add(line.MarketValueBase)
        val.AccruedProfit = val.AccruedProfit.Add(accrued.Mul(fx).RoundBank(2))
        inputs.add(p.SecurityID, p.Quantity, price.ID, fx)
        // append line
    }

    cash, _ := DeriveCash(portfolioID, asOf)
    val.SettledCash, val.UnsettledReceivable, val.UnsettledPayable =
        cash.Settled, cash.Receivable, cash.Payable
    val.AccruedFees = AccruedFeePayable(portfolioID, asOf)

    val.NetAssetValue = val.SettledCash.
        Add(val.InvestmentsMarketValue).Add(val.AccruedProfit).
        Add(val.UnsettledReceivable).Sub(val.UnsettledPayable).
        Add(val.OtherAssets).Sub(val.AccruedFees).Sub(val.OtherLiabilities).RoundBank(2)
    if units := UnitsInIssue(portfolioID, asOf); units.IsPositive() {
        val.UnitsInIssue = &units
        nav := val.NetAssetValue.Div(units).RoundBank(6)
        val.NavPerUnit = &nav
    }
    val.InputsSHA256 = inputs.sum()
    // Supersede any existing valuation for (portfolio, as_of); insert; post the
    // REVALUATION delta journal under idempotency key "reval:<portfolio>:<as_of>".
    return &val, nil
}
```

```go
var dayCloseGates = []Gate{
    {Code: "APPROVALS_PENDING",       Severity: Hard, Check: noPendingApprovalsOnOrBefore},
    {Code: "RECON_BREAKS_OPEN",       Severity: Hard, Check: noOpenBreaks},
    {Code: "BREACHES_UNREVIEWED",     Severity: Hard, Check: noUnreviewedBreaches},
    {Code: "PRICES_STALE",            Severity: Hard, Check: noHardStalePrices},
    {Code: "VALUATIONS_COMPLETE",     Severity: Hard, Check: everyActivePortfolioValued},
    {Code: "TRIAL_BALANCE_BALANCED",  Severity: Hard, Check: ledgerBalances},
    {Code: "POSITIONS_DIVERGENT",     Severity: Hard, Check: materialisationAgrees},
    {Code: "EXPECTED_INCOME_OVERDUE", Severity: Soft, Check: noOverdueExpectedIncome},
    {Code: "FX_RATES_PRESENT",        Severity: Hard, Check: everyCurrencyHasARate},
}

func LockDay(actor *models.User, date time.Time) (*models.DayLock, error) {
    return withSerializable(func(tx *gorm.DB) (*models.DayLock, error) {
        if err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtext($1))`,
            "dayclose:"+date.Format(dateLayout)).Error; err != nil { return nil, err }
        results := runGates(tx, date)
        persistGateResults(tx, date, results)
        if failed := hardFailures(results); len(failed) > 0 {
            return nil, ConflictWithDetails("E_DAY_CLOSE_BLOCKED",
                "The day cannot be locked while hard gates fail", failed)
        }
        if prior := previousBusinessDay(date); !isLocked(tx, prior) {
            return nil, Conflict("The preceding business day is not locked")
        }
        // ... status = LOCKED, locked_by, locked_at, aum_base, portfolios_valued
        // ... audit LOCK with the gate summary as new_value
    })
}
```

### 4.9 Legacy boundary

`services/ledger_adapter.go` is the only place the new ledger meets the existing `float64` tables:

1. `ProjectLegacyBalances(portfolioID)` writes `Portfolio.AUM` and `CashBalance` from derived
   values, so the existing dashboard, statements and CMA report keep working unchanged.
2. `BackfillLedgerFromOrders()` converts approved historical orders and `transactions` rows into
   ledger entries. Idempotent, keyed on `source_system='BACKFILL'` plus the source row id, and safe
   to re-run on every boot per the house rule.
3. `CompareDerivedToLegacy(asOf)` extends `RunReconciliation` with a third column — derived
   position against stored balance against order-implied position — and is the objective cutover
   gate: zero exceptions for 20 consecutive business days before readers are switched.

---

## 5. Validation & Compliance Rules

### 5.1 Rule evaluation semantics

```
measure(snapshot, rule) -> decimal
PCT_OF_PORTFOLIO_NAV : 100 * subjectValue(scope_key) / snapshot.NAV
PCT_OF_FIRM_AUM      : 100 * subjectValueAcrossFirm(scope_key) / snapshot.FirmAUM
ABSOLUTE_BASE_CCY    : subjectValue(scope_key)
MONTHS               : tenorMonths(security.maturity_date, trade_date)
BOOLEAN              : 1 if membership test holds, else 0

outcome(rule, value):
    satisfied = operator(value, threshold_min, threshold_max)
    if satisfied                     -> PASS
    if rule.severity == 'HARD'       -> BLOCK
    else                             -> WARN
```

Determinism: the evaluator is pure over `(snapshot, rules, delta)`. The snapshot is hashed into
`pre_trade_checks.snapshot_sha256`; identical inputs always yield an identical result set, which is
the testable form of the guide's traceability principle.

### 5.2 Related-party cap — Licensing Regs 2025 reg 39

```sql
-- Firm-scoped measure, evaluated on the simulated post-trade state.
WITH firm AS (
  SELECT SUM(net_asset_value) AS aum
  FROM   valuations
  WHERE  as_of = :as_of AND status = 'FINAL'
), related AS (
  SELECT SUM(pm.market_value_base) AS exposure
  FROM   positions_materialized pm
  JOIN   securities s ON s.id = pm.security_id
  JOIN   issuers    i ON i.id = s.issuer_id
  WHERE  pm.as_of = :as_of AND pm.basis = 'TRADE_DATE' AND i.is_related_party
)
SELECT ROUND(100 * (COALESCE(related.exposure,0) + :proposed_delta_base)
             / NULLIF(firm.aum + :proposed_nav_delta, 0), 4) AS pct_of_aum
FROM firm, related;
```

`pct_of_aum > 10.0000` ⇒ HARD ⇒ `BLOCK` pre-trade, `mandate_breaches` row with
`notifiable = true` post-trade (CoB reg 27 — 24-hour notification).

### 5.3 Allocation bands

For each `ASSET_CLASS_BAND` rule with `operator='BETWEEN'`: measure the class's share of simulated
NAV. Below `threshold_min` or above `threshold_max` ⇒ severity applies. Drift from
`strategic_target_pct` is never a breach (consistent with `services/allocations.go:128`); it is
reported as drift only.

### 5.4 Pre-trade simulation algorithm

```
PreTradeCheck(portfolio, security, side, qty, price, trade_date):
 1. assert security.universe_status = APPROVED and shariah_status = APPROVED
      else BLOCK E_SECURITY_NOT_APPROVED
 2. mandate := mandateVersionEffectiveOn(portfolio, trade_date)
      else BLOCK  (no mandate in force on the trade date)
 3. snapshot := positions + cash as at lastLockedBusinessDay(), plus every
    POSTED transaction after it  (intraday truth, locked-day stability)
 4. price_src := LatestActivePrice(security, trade_date)
      stale AND staleness.severity = HARD -> BLOCK E_STALE_PRICE
 5. delta := { qty: ±qty, consideration: qty*price + estimatedCosts,
               cash: -consideration (BUY) | +netProceeds (SELL),
               issuer, asset_class, currency, tenor }
 6. simulated := apply(snapshot, delta); recompute NAV, class weights,
    issuer and related-party exposures, cash floor, tenor
 7. suitability := suitabilityMatrix(client.risk_profile, security.asset_class,
                                     security.instrument_type)
 8. results := [evaluate(rule, simulated) for rule in rules(mandate, FIRM) if rule.applies_pre_trade]
 9. overall := BLOCK if any BLOCK else WARN if any WARN else PASS
10. persist pre_trade_checks (results, snapshot_sha256, suitability) -- CoB reg 4
11. return overall, results
```

The post-trade sweep runs step 8 against the closed valuation for every active portfolio and writes
`mandate_breaches` with `breach_kind='PASSIVE'` where no transaction on that date touched the
measured scope, `'ACTIVE'` otherwise.

### 5.5 Field validation matrix (extract)

| Entity | Rule | Error |
|---|---|---|
| `transaction_lines` | `amount >= 0`; direction expressed by `side`, never by sign | `E_VALIDATION` |
| `transaction_lines` | `base_amount = round_bank(amount × fx_rate, 2)` | `E_VALIDATION` |
| `transactions_ledger` | `settlement_date` is a business day on the security's calendar | `E_VALIDATION` |
| `client_cash_flows` | withdrawal ≤ settled cash on `value_date` | `E_INSUFFICIENT_SETTLED_CASH` |
| `client_cash_flows` | source-of-funds category and ≥10-char description present | `E_MISSING_SOURCE_OF_FUNDS` |
| `prices` | one ACTIVE row per `(security, date, type)` | DB unique index |
| `price_override_requests` | `reason` ≥ 20 chars; `reason_code` in enum | `E_VALIDATION` |
| `approvals` | `checker_user_id <> maker_user_id` | `E_SEGREGATION_VIOLATION` |
| `reconciliations` | `signed_off_by <> prepared_by` | `E_SEGREGATION_VIOLATION` |
| `mandate_breaches` | no RESOLVED without a resolution note | DB check |
| `day_locks` | no REOPENED without approval id and reason | DB check |

---

## 6. Unit Tests & Worked Examples

All figures are exact. Portfolio **P-001**, base currency KES, custodian trust account
`CBA-TRUST-001`. Security **EQ-KQ** (equity, NSE, FVTPL, T+3), **SK-SIBK-01** (sukuk, face
KES 50,000,000.00, profit rate 12.50% p.a., semi-annual, ACT/365), **SK-USD-02** (USD sukuk, quoted
percent of par). Illustrative commission 1.50% of consideration; illustrative withholding 15%.

### WE-1 — Equity purchase, trade date vs settlement date
*Test:* `TestPostTradeBuy_SplitsTradeAndSettlementDates`

| Input | Value |
|---|---|
| Quantity | 100,000.00000000 |
| Unit price | 42.75000000 |
| Trade date | 2026-11-02 (Mon) |
| Settlement date | 2026-11-05 (Thu) — T+3 from `settlement_rules` |

Gross consideration = 100,000 × 42.75 = **4,275,000.00**
Commission = 4,275,000.00 × 0.015 = **64,125.00**
Settlement amount = **4,339,125.00**

Trade-date posting (`TRADE_BUY`):

| Line | Account | Side | Amount | Qty | `value_date` |
|---|---|---|---|---|---|
| 1 | C1030 Investments at Cost | DEBIT | 4,275,000.00 | +100,000.00000000 | 2026-11-02 |
| 2 | C5020 Transaction Costs | DEBIT | 64,125.00 | 0 | 2026-11-02 |
| 3 | C2010 Unsettled Purchases Payable | CREDIT | 4,339,125.00 | 0 | 2026-11-02 |

Debits 4,339,125.00 = credits 4,339,125.00. ✔ I1

Settlement posting (`TRADE_SETTLEMENT`):

| Line | Account | Side | Amount | `value_date` |
|---|---|---|---|---|
| 1 | C2010 Unsettled Purchases Payable | DEBIT | 4,339,125.00 | 2026-11-05 |
| 2 | C1010 Trust Cash | CREDIT | 4,339,125.00 | 2026-11-05 |

Assertions: position as at 2026-11-02 = 100,000; settled cash unchanged on 2026-11-02 through
2026-11-04; `unsettled_payable` = 4,339,125.00 over the same window; settled cash falls on
2026-11-05. Cost base = 4,275,000.00 (costs expensed, FVTPL).

### WE-2 — Sale with proportional cost relief
*Test:* `TestPostTradeSell_ProportionalCostRelief`

Opening lots: 100,000 @ 42.75 (cost 4,275,000.00) and 50,000 @ 45.20 (cost 2,260,000.00).
Holding 150,000; cost base 6,535,000.00; average cost 43.56666667.

Sell 60,000 @ 47.10 on 2026-11-10:
Gross proceeds = **2,826,000.00**; commission = 42,390.00; net receivable = **2,783,610.00**
Cost relieved = 6,535,000.00 × 60,000 ÷ 150,000 = **2,614,000.00** (exact, proportional)
Realised gain = 2,826,000.00 − 2,614,000.00 = **212,000.00**

| Line | Account | Side | Amount | Qty |
|---|---|---|---|---|
| 1 | C1020 Unsettled Sales Receivable | DEBIT | 2,783,610.00 | 0 |
| 2 | C5020 Transaction Costs | DEBIT | 42,390.00 | 0 |
| 3 | C1030 Investments at Cost | CREDIT | 2,614,000.00 | −60,000.00000000 |
| 4 | C4030 Realised Gain on Disposal | CREDIT | 212,000.00 | 0 |

Debits 2,826,000.00 = credits 2,826,000.00. ✔
Residual holding 90,000; cost base 3,921,000.00; average cost unchanged at 43.56666667.
*Negative test:* `avg_cost × qty` = 43.56666667 × 60,000 = 2,614,000.0002 — asserted **not** to be
the posted figure.

### WE-3 — Reversal
*Test:* `TestReverseTransaction_MirrorsAndLeavesOriginalIntact`

Reversal of WE-1 (price captured as 42.75 instead of 42.57):

| Line | Account | Side | Amount | Qty | `value_date` |
|---|---|---|---|---|---|
| 1 | C1030 Investments at Cost | CREDIT | 4,275,000.00 | −100,000.00000000 | 2026-11-02 |
| 2 | C5020 Transaction Costs | CREDIT | 64,125.00 | 0 | 2026-11-02 |
| 3 | C2010 Unsettled Purchases Payable | DEBIT | 4,339,125.00 | 0 | 2026-11-02 |

Assertions: original row byte-identical except `reversed=true`, `status='REVERSED'`,
`reversed_by_transaction_id` set; net position contribution 0.00; net cost contribution 0.00; trial
balance unchanged; a second reversal attempt returns `E_ALREADY_REVERSED`; an UPDATE against any
other column raises `E_IMMUTABLE_ENTITY`. Corrected posting at 42.57: consideration 4,257,000.00,
commission 63,855.00, settlement 4,320,855.00.

### WE-4 — Profit accrual (ACT/365) and distribution with withholding
*Tests:* `TestAccrualSeries_CumulativeMethodHasNoResidual`,
`TestProfitDistribution_ClearsAccrualExactly`

Sukuk SK-SIBK-01: face 50,000,000.00; 12.50% p.a.; ACT/365; last distribution 2026-09-30; next
2027-03-31. Annual profit = 50,000,000.00 × 0.125 = 6,250,000.00; daily rate = 6,250,000.00 ÷ 365
= 17,123.28767123.

| Accrual date | Days | Cumulative (exact) | Cumulative (2dp) | Delta posted |
|---|---|---|---|---|
| 2026-10-01 | 1 | 17,123.28767123 | 17,123.29 | 17,123.29 |
| 2026-10-02 | 2 | 34,246.57534247 | 34,246.58 | 17,123.29 |
| 2026-10-03 | 3 | 51,369.86301370 | 51,369.86 | **17,123.28** |
| 2026-10-31 | 31 | 530,821.91780822 | 530,821.92 | 17,123.29 |

Day 3 posts one cent less — the series self-corrects, and the cumulative figure is exact at every
date. A naive per-day post of 17,123.29 for 31 days gives 530,821.99, a **7-cent** overstatement;
the test asserts 530,821.92.

Distribution on 2027-03-31, period 2026-10-01 → 2027-03-31 = 182 days:
Gross = 6,250,000.00 × 182 ÷ 365 = **3,116,438.36** (exact 3,116,438.35616438)
Withholding 15% = 3,116,438.36 × 0.15 = 467,465.754 → **467,465.75** (half-to-even)
Net cash = **2,648,972.61**

| Line | Account | Side | Amount |
|---|---|---|---|
| 1 | C1010 Trust Cash | DEBIT | 2,648,972.61 |
| 2 | C1045 Withholding Tax Recoverable | DEBIT | 467,465.75 |
| 3 | C1040 Accrued Profit Receivable | CREDIT | 3,116,438.36 |

Assertion: C1040 balance for SK-SIBK-01 is exactly **0.00** after the distribution — the cumulative
method leaves no residual to write off.

### WE-5 — Stale price and override
*Tests:* `TestStalePriceBlocksDayClose`, `TestPriceOverrideRequiresDistinctChecker`

EQ-KQ last feed price 2026-10-24 at 45.80. As at 2026-10-31 the age is 5 business days against an
`EQUITY` limit of 3 ⇒ `PRICES_STALE` HARD gate fails, `POST /day-close/2026-10-31/lock` returns
`409 E_DAY_CLOSE_BLOCKED`.

Maker (user 7) submits override 46.50, `reason_code='STALE_FEED'`, 42-char reason, evidence
document attached. Same user approving ⇒ `409 E_SEGREGATION_VIOLATION`. Checker (user 12)
approves ⇒ prior price row `status='SUPERSEDED'`, new ACTIVE row `source='MANUAL_OVERRIDE'`,
`audit_log` row `action='PRICE_OVERRIDE_APPROVAL'`, `old_value={"price":"45.80"}`,
`new_value={"price":"46.50"}`.

Valuation effect on the 90,000-share residual holding from WE-2:
90,000 × (46.50 − 45.80) = **63,000.00** increase in market value.
Market value at override price = 90,000 × 46.50 = **4,185,000.00**.

### WE-6 — Multi-currency valuation and realised FX
*Test:* `TestFXConversion_BalancesInBaseAndBooksRealisedGain`

SK-USD-02: nominal USD 250,000.00, clean price 101.250 (percent of par) ⇒ market value
USD 250,000.00 × 101.250 ÷ 100 = **USD 253,125.00**. CBK indicative mean 2026-10-31 = 129.4550 ⇒
base value 253,125.00 × 129.4550 = 32,768,296.875 → **32,768,296.88** — an exact tie at the
third decimal, where half-to-even takes .88 because 8 is the even digit.

Conversion of USD 100,000.00 to KES at 129.4550, average acquisition rate 128.9000:

| Line | Account | Side | Amount | Ccy | FX | Base amount |
|---|---|---|---|---|---|---|
| 1 | C1010 Trust Cash (KES) | DEBIT | 12,945,500.00 | KES | 1.00000000 | 12,945,500.00 |
| 2 | C1010 Trust Cash (USD) | CREDIT | 100,000.00 | USD | 128.90000000 | 12,890,000.00 |
| 3 | C4040 Foreign Exchange Gain | CREDIT | 55,500.00 | KES | 1.00000000 | 55,500.00 |

Base debits 12,945,500.00 = base credits 12,945,500.00 ✔ I1. Per-currency balance deliberately
does not hold, which the balance trigger permits only for `FX_CONVERSION`
(`E_UNBALANCED_CURRENCY` otherwise). Realised gain = 100,000.00 × (129.4550 − 128.9000) =
**55,500.00**.

### WE-7 — NAV and management fee accrual
*Tests:* `TestNavComposition_ToTheCent`, `TestFeeAccrualUsesMandateVersionInForce`

P-001 as at 2026-10-31, base KES:

| Component | Amount |
|---|---|
| Settled cash (C1010) | 3,418,220.15 |
| EQ-KQ 90,000 @ 46.50 | 4,185,000.00 |
| SK-SIBK-01 face 50,000,000 @ 99.750 | 49,875,000.00 |
| SK-SIBK-01 accrued profit (WE-4) | 530,821.92 |
| SK-USD-02 base value (WE-6) | 32,768,296.88 |
| Unsettled sales receivable (WE-2) | 2,783,610.00 |
| Unsettled purchases payable (WE-1) | (4,339,125.00) |
| **NAV before fee accrual** | **89,221,823.95** |
| Management fee payable (below) | (115,000.00) |
| **Net asset value** | **89,106,823.95** |

Units in issue 1,000,000.000000 ⇒ NAV per unit = 89,106,823.95 ÷ 1,000,000 = **89.106824** (6dp).

Fee terms in force: MANAGEMENT, `AVERAGE_DAILY_NAV`, 125 bps, ACT/365, daily accrual.
Day's accrual = 89,221,823.95 × 0.0125 ÷ 365 = 3,055.54191609... → **3,055.54**
Opening payable 2026-10-30 = 111,944.46; closing = 111,944.46 + 3,055.54 = **115,000.00**

| Line | Account | Side | Amount |
|---|---|---|---|
| 1 | C5010 Management Fee Expense | DEBIT | 3,055.54 |
| 2 | C2020 Management Fee Payable | CREDIT | 3,055.54 |

*Negative test:* a fee terms row effective 2026-11-01 at 150 bps must **not** affect the
2026-10-31 accrual — the engine resolves terms per day (guide §6 fees).

### WE-8 — Day close blocked, then locked
*Tests:* `TestDayClosePreflightEnumeratesEveryGate`, `TestLockedDayRejectsBackdatedWrite`

Attempt 3 for 2026-10-31 returns the payload in §3.8: four HARD gates failing
(2 open breaks, 1 unreviewed passive breach at 31.40% against a 30.00% equity band, 1 pending
approval, 1 stale price) ⇒ `409 E_DAY_CLOSE_BLOCKED`, `day_locks.status='PREFLIGHT_FAILED'`, seven
`day_close_gate_results` rows at `attempt_no=3`.

After resolution, attempt 4 passes all HARD gates; `status='LOCKED'`, `locked_by_user_id` recorded,
`aum_base` stamped. Then:

- `POST /transactions/drafts` with `trade_date=2026-10-30` ⇒ `409 E_DAY_LOCKED`.
- Direct `INSERT` into `transaction_lines` with `value_date <= 2026-10-31` ⇒
  `E_DAY_LOCKED` from `trg_lines_day_lock` (asserted at the database level, not only the service).
- Reopen without an approved request ⇒ `409 E_APPROVAL_REQUIRED`; with one, `status='REOPENED'`,
  reason persisted, `audit_log` `action='REOPEN'`.
- Locking 2026-11-02 while 2026-10-31 is REOPENED ⇒ `409` (preceding day not locked).

### WE-9 — Expected income matching
*Test:* `TestExpectedIncomeAutoMatchWithinTolerance`

Forecast from the security master: SK-SIBK-01 pay date 2027-03-31, `forecast_key =
"SK-SIBK-01:PROFIT_DISTRIBUTION:2027-03-31"`. Re-running the generator produces no duplicate
(unique index). Entitlement for P-001: gross 3,116,438.36, withholding 467,465.75, net
2,648,972.61.

Custodian statement line 2027-03-31: "SUKUK PROFIT SIBK01" 2,648,972.61 ⇒ auto-matched (unique
candidate, variance 0.00, within the 0.50 tolerance). A receipt of 2,648,900.00 ⇒ variance 72.61,
outside tolerance ⇒ `PART_MATCHED` plus a `reconciliation_breaks` row owned by operations, which
then blocks day close until resolved.

### 6.1 Test inventory

| Suite | File | Cases |
|---|---|---|
| Posting and balance | `services/ledger_post_test.go` | balanced, unbalanced rejected, single-line rejected, per-currency rule, FX exemption |
| Dual dates | `services/ledger_dates_test.go` | WE-1, derived settlement from rules, non-business-day rejection |
| Cost basis | `services/cost_basis_test.go` | WE-2, proportional vs average, full disposal, oversell rejection, replay determinism under tied dates |
| Reversal | `services/ledger_reverse_test.go` | WE-3, double reversal, locked-period reversal, immutability trigger |
| Accruals | `services/accrual_test.go` | WE-4, all four conventions, leap year, 30/360 edge days (31st, Feb), period rollover residual |
| Prices | `services/prices_test.go` | WE-5, staleness per class, carry-forward, supersede chain, maker=checker rejection |
| Valuation | `services/valuation_test.go` | WE-7, percent-of-par quotation, FX translation, units, inputs hash stability, re-run idempotency |
| Fees | `services/fee_accrual_test.go` | WE-7 fee, tiering, mandate-version boundary, average vs closing base |
| Day close | `services/day_close_test.go` | WE-8, every gate, ordering, reopen, backdate rejection at DB level |
| Compliance | `services/pre_trade_test.go` | §5.4 steps, related-party 10% boundary at 9.9999/10.0000/10.0001, band BETWEEN, suitability matrix, determinism |
| Income | `services/expected_income_test.go` | WE-9, forecast idempotency, tolerance boundaries, overdue ageing |
| Cash flows | `services/cash_flows_test.go` | source-of-funds enforcement, trust-account validation, insufficient settled cash |
| Idempotency | `handlers/idempotency_test.go` | replay identical, replay divergent, in-flight collision |
| Legacy parity | `services/ledger_adapter_test.go` | derived vs stored vs order-implied on seeded history |

Property-based invariants (`testing/quick`, 10,000 cases each): for any generated transaction set —
(a) `Σ base debits = Σ base credits`; (b) `Σ quantity` over a security equals the derived position;
(c) cost base is never negative; (d) replaying lines in `(value_date, sequence_no)` order is
order-independent in result.

---

## 7. Acceptance Criteria & Checklist

### 7.1 Regulatory

| # | Regulation | Criterion | Evidence | Pass/Fail |
|---|---|---|---|---|
| A1 | CoB reg 26 | No deposit posts without a source-of-funds category, ≥10-char description, and a document where category is OTHER | `TestCashFlowRequiresSourceOfFunds`; API returns `E_MISSING_SOURCE_OF_FUNDS` | ☐ |
| A2 | CoB regs 28–30 | Client cash sits in an account flagged `TRUST`; reconciled daily; signer ≠ preparer | `recon_segregation` check; `TestReconSignoffSegregation` | ☐ |
| A3 | CoB reg 31 | Monthly securities reconciliation produces a breaks list and a sign-off record | `reconciliations.recon_type='SECURITIES_MONTHLY'` with `signed_off_at` | ☐ |
| A4 | CoB reg 33 | Records updated daily; no write lands on a locked date | `TestLockedDayRejectsBackdatedWrite` at service **and** trigger level | ☐ |
| A5 | CoB reg 34 | No posted transaction is ever updated or deleted; corrections are reversals | privileges revoked; `TestImmutability`; `no_delete_ledger` rule | ☐ |
| A6 | CoB reg 35 | IFRS treatment: transaction costs expensed for FVTPL, capitalised otherwise | `TestTransactionCostClassification` | ☐ |
| A7 | CoB regs 33–36 | Audit log carries actor, time, old and new value; retained 7 years; hash chain verifies | `TestAuditChainIntegrity`; retention job refuses early deletion | ☐ |
| A8 | CoB reg 4 | Every discretionary order carries a `pre_trade_checks` row with a suitability outcome | FK from order to check; `TestOrderRequiresPreTradeCheck` | ☐ |
| A9 | CoB reg 27 | A hard breach raises a notifiable alert within 24 hours | `mandate_breaches.notifiable`; notification test with a clock fixture | ☐ |
| A10 | Licensing reg 39 | Related-party exposure cannot exceed 10% of AUM pre-trade | `TestRelatedPartyCapBoundary` at 9.9999 / 10.0000 / 10.0001 | ☐ |
| A11 | Licensing reg 42 | Every portfolio maps to its own custody account before any holding exists | `portfolio_cash_accounts` precondition on first `TRADE_BUY` | ☐ |
| A12 | Licensing reg 40 | Locked daily data feeds the monthly return within 15 days | CMA return reads only `status='FINAL'` valuations | ☐ |

### 7.2 Functional

| # | Criterion | Pass/Fail |
|---|---|---|
| F1 | Positions and cash for three sample portfolios match the business spreadsheet to the cent, on both bases | ☐ |
| F2 | Valuations match the business spreadsheet to the cent for three sample portfolios across 10 consecutive days | ☐ |
| F3 | `VerifyMaterialisation` reports zero divergence for 20 consecutive business days | ☐ |
| F4 | `CompareDerivedToLegacy` reports zero exceptions for 20 consecutive business days (cutover gate) | ☐ |
| F5 | A day cannot be locked with any open break, unreviewed breach, pending approval, or hard-stale price | ☐ |
| F6 | A hard-limit order is blocked; a passive breach appears on the next close without any trade | ☐ |
| F7 | Re-running valuation, accrual, forecast and materialisation for a date changes nothing (idempotency) | ☐ |
| F8 | Every monetary figure on screen is reproducible from `transaction_lines` plus `prices` plus `exchange_rates` | ☐ |

### 7.3 Non-functional

| # | Target |
|---|---|
| N1 | Transaction posting p99 ≤ 250 ms at 50 concurrent writers |
| N2 | Full-book daily valuation (50 portfolios × 200 holdings) ≤ 120 s |
| N3 | Position query for one portfolio, one date ≤ 150 ms derived, ≤ 20 ms materialised |
| N4 | Day-close preflight ≤ 30 s |
| N5 | Zero unbalanced transactions in production (alert threshold 1) |

### 7.4 Open items requiring the business owner

1. Confirm settlement cycles per asset class and market (`settlement_rules` seed).
2. Confirm withholding rates per instrument and whether withholding is recoverable (C1045 asset) or
   an expense.
3. Confirm the fee base (`CLOSING_NAV` vs `AVERAGE_DAILY_NAV`) and tiering per mandate, with a
   worked example.
4. Confirm day-count convention per instrument type.
5. Confirm the related-party issuer list feeding `issuers.is_related_party`.
6. Confirm whether a stale price may carry forward for valuation and for how many business days per
   asset class.
7. Supply the three-to-five client sample pack (guide §8).

---

## 8. Operational & Deployment Notes

### 8.1 Schema delivery

`services/initialization.go` gains `ensureLedgerSchema()` after `AutoMigrate`, running ordered
idempotent DDL (`CREATE ... IF NOT EXISTS`, `CREATE OR REPLACE FUNCTION`, guarded `DO $$` blocks for
triggers, domains and privileges). Every statement is re-runnable on each boot, per `CLAUDE.md`.
GORM structs in `internal/models` mirror the DDL for query use; AutoMigrate must **not** own these
tables — add them to an explicit exclusion list to prevent column drift.

### 8.2 Retention and partitioning

- `audit_log.retain_until = occurred_at::date + 7 years`; the purge job deletes only rows past
  `retain_until` **and** fails loudly if any candidate is younger (defence against clock skew).
- Ledger rows are never deleted. Yearly `pg_dump` of ledger, audit and price tables to immutable
  object storage with object-lock, retained 7 years plus 1.
- Partitioning design, to be applied when `transaction_lines` exceeds 50 M rows: `RANGE` on
  `trade_date` by year on both ledger tables; primary keys become `(id, trade_date)`; the child FK
  becomes `(transaction_id, trade_date)`, which requires `trade_date` to be carried on
  `transaction_lines`. Add the column now, populated on insert, so the change is later a partition
  swap rather than a schema migration.
- Hash-chain verification job weekly: recompute `row_hash` over
  `(prev_hash, occurred_at, actor, entity, action, old_value, new_value)`; any mismatch pages.

### 8.3 Scheduled jobs (Africa/Nairobi)

| Time | Job | Idempotency key |
|---|---|---|
| 06:30 | Price feed ingest (NSE, CBK) | `prices:<source>:<date>` |
| 06:40 | FX rate scrape (existing `services/fx.go`) | `fx:<date>` |
| 06:45 | Corporate-action and maturity forecast | `forecast:<date>` |
| 07:00 | Stale-price exception report → operations | — |
| 17:30 | Expected-income matching against statements | `match:<date>` |
| 18:00 | Profit accrual sweep | `accrual:<portfolio>:<security>:<date>` |
| 18:15 | Management-fee accrual sweep | `fee:<portfolio>:<date>` |
| 18:30 | Valuation run, all active portfolios | `val:<portfolio>:<date>` |
| 19:00 | Position materialisation + `VerifyMaterialisation` | `posmat:<date>` |
| 19:10 | Post-trade mandate sweep → `mandate_breaches` | `breach:<portfolio>:<date>` |
| 19:20 | Day-close preflight (report only; locking stays manual) | — |
| 23:30 | Legacy parity comparison | — |
| Sun 02:00 | Audit hash-chain verification | — |

Jobs follow the existing KYC-monitor pattern in `cmd/main.go` and must be safe to run twice.

### 8.4 Observability

Metrics (Prometheus naming): `ledger_post_duration_seconds` (histogram),
`ledger_unbalanced_attempts_total`, `ledger_posted_total{type}`,
`valuation_duration_seconds{portfolio}`, `valuation_price_exceptions`,
`accrual_residual_cents` (gauge; alert on ≠ 0 at period end),
`positions_divergence_count` (alert on > 0), `recon_breaks_open{age_bucket}`,
`breaches_unreviewed`, `day_close_blocked_total{gate}`, `price_staleness_days{asset_class}`,
`idempotency_replays_total`, `materialisation_lag_seconds`.

Structured logs (zap) carry `request_id`, `actor_id`, `portfolio_id`, `transaction_reference`,
`business_date` on every ledger and valuation event.

Alerts: any unbalanced attempt; divergence > 0; a break open > 5 business days; a notifiable breach
not notified within 20 hours; valuation run exceeding 180 s; a locked day with a reopen older than
24 hours.

### 8.5 Rollout

1. Ship schema and endpoints dark behind `FEATURE_LEDGER_V2` (read paths unchanged).
2. Run `BackfillLedgerFromOrders`; investigate every parity exception.
3. Shadow period: both paths live, nightly parity, 20-day clean run required (F4).
4. Flip read paths portfolio by portfolio (`portfolios.ledger_source = 'DERIVED'`).
5. Demote `Portfolio.AUM`/`CashBalance` to projections written only by `ProjectLegacyBalances`.
6. Enable `trg_lines_day_lock` enforcement and begin daily locking.

Rollback: the feature flag restores legacy reads; the ledger tables are append-only and harmless if
unread.

---

## 9. Implementation Risks & Mitigations

| # | Risk | Impact | Mitigation |
|---|---|---|---|
| R1 | Race between a posting and a concurrent day close | A transaction lands on a date just locked | `pg_advisory_xact_lock("dayclose:<date>")` taken by both paths; `SERIALIZABLE` for the close; trigger as final backstop |
| R2 | Two valuation runs for the same date | Duplicate revaluation journals | Unique index on `(portfolio_id, as_of)` where not superseded; revaluation posts under a deterministic idempotency key |
| R3 | Price feed outage | No valuation, day cannot close | Carry-forward within the staleness window; stale exception report at 07:00; override path with maker-checker; `FD` and `PROPERTY` never depend on a feed |
| R4 | Rounding drift in long accrual series | Cents-level misstatement compounding | Cumulative accrual method (WE-4); `accrual_residual_cents` alert; proportional cost relief (WE-2) |
| R5 | Slow valuation as the book grows | Day close misses the operating window | Materialised positions; incremental revaluation of changed holdings only; covering indexes; N2 target with a load test in CI |
| R6 | Backfill produces wrong history | Parity never reaches zero; cutover stalls | Backfill is idempotent and re-runnable; exceptions triaged per portfolio; cutover is per portfolio, not global |
| R7 | `float64` legacy figures disagree with decimal figures at the cent | Reports disagree during the shadow period | Single adapter boundary; exact-conversion tests; parity tolerance is 0.00, not a band |
| R8 | Deferred constraint trigger masks a bug until COMMIT | Confusing failures under batch load | Service-side `assertBalanced` runs first and reports the offending line; the trigger is defence, not the primary check |
| R9 | Timezone or date-boundary errors | Transactions land on the wrong business day | All business dates are `DATE` in Africa/Nairobi; one `BusinessCalendar` service; no `time.Now()` inside business logic — an injected clock only |
| R10 | Mandate rule misconfiguration blocks all trading | Desk cannot operate | Rule changes are maker-checker and versioned; a dry-run endpoint replays the last 30 days of orders against a draft rule set before publication |
| R11 | Reopened day never re-locked | Regulatory record incomplete | Alert at 24 hours; the next day cannot lock while a prior day is REOPENED |
| R12 | Audit volume degrades write latency | Posting slows | Audit writes are in the same transaction but append-only and indexed narrowly; monthly partitioning of `audit_log` once it exceeds 100 M rows |

---

## 10. Implementation Timeline & Task Breakdown

Two-week sprints, one backend engineer plus a part-time reviewer. Effort in engineer-days.

### Sprint 1 — Foundations for Phase 3 (10 d)

| Task | Days |
|---|---|
| `money.Amount` + decimal dependency + rounding tests | 1.5 |
| `securities`, `issuers` DDL, GORM models, CRUD, universe approval with maker-checker | 2.5 |
| `holiday_calendars`, `holiday_dates`, `settlement_rules`, `BusinessCalendar` service | 1.5 |
| `ensureLedgerSchema()` harness, domains, privileges, AutoMigrate exclusion list | 2.0 |
| `audit_log` with old/new values and hash chain; `RecordAuditField` | 2.0 |
| Permission codes + `defaultsRevision` bump | 0.5 |

### Sprint 2 — The ledger (10 d)

| Task | Days |
|---|---|
| `transactions_ledger`, `transaction_lines`, balance trigger, immutability trigger/rules | 2.0 |
| `transaction_drafts` + versions + generalised `approvals` | 1.5 |
| `PostTransaction`, line builders for cash, trades, settlement bridge | 3.0 |
| `ReverseTransaction` + immutability tests (WE-3) | 1.5 |
| Idempotency middleware + `api_idempotency_keys` | 1.0 |
| WE-1, WE-2 test suites | 1.0 |

### Sprint 3 — Cash flows, positions and cash (10 d)

| Task | Days |
|---|---|
| `client_cash_flows` with source of funds, AML hook, trust-account validation | 2.0 |
| `portfolio_cash_accounts` + encryption at rest | 1.0 |
| Derivation queries, `DerivePositions`, `DeriveCash`, cost-basis replay | 2.5 |
| `positions_materialized` + rebuild + `VerifyMaterialisation` | 2.0 |
| Positions and cash endpoints | 1.0 |
| `BackfillLedgerFromOrders` + `CompareDerivedToLegacy` | 1.5 |

### Sprint 4 — Income and corporate actions (10 d)

| Task | Days |
|---|---|
| `corporate_action_events`, `expected_income_items`, forecast generator (idempotent) | 2.5 |
| `accrual_state` + `AccrueProfit` cumulative engine + all four conventions | 2.5 |
| `PROFIT_DISTRIBUTION`, `DIVIDEND`, `MATURITY` posting with withholding | 2.0 |
| `bank_statements`, statement lines, auto-matching with tolerance | 2.0 |
| WE-4, WE-9 suites | 1.0 |

**Phase 3 exit:** F1, A1, A2, A5, A11 pass; guide §7 criterion "positions for a test portfolio match
a spreadsheet prepared by the business" demonstrated.

### Sprint 5 — Prices (10 d)

| Task | Days |
|---|---|
| `prices`, supersede chain, bulk ingest endpoint, feed adapters (NSE, CBK) | 3.0 |
| `price_staleness_rules` + exception report + endpoint | 1.5 |
| `price_override_requests` + maker-checker + audit event | 2.5 |
| `benchmarks`, `benchmark_levels` ingest (Phase 7 dependency, built here) | 1.0 |
| WE-5 suite | 1.0 |
| FX integration with existing `exchange_rates` | 1.0 |

**As built — three deviations from this specification, each deliberate.**

*The feed adapters are parsers, not scrapers.* This document assumed an NSE
and a CBK endpoint to poll. The sources the firm actually has are files: the
NSE daily price list, CBK bond prices and the custodian's valuation statement
all arrive as delimited text by download or email. `prices_feeds.go` therefore
parses them — matching columns by name so an inserted column cannot shift a
price, and rejecting a file whose price column is gone rather than loading
whatever sat in that position. The FX service scrapes CBK because that
endpoint was found and pinned to a table id, and it still needs a plausibility
check on every figure because the table shape moves; guessing at an NSE
endpoint would take on that fragility without the verification. A feed that
quietly stops is worse than one somebody has to upload, and the staleness
report makes an upload nobody did visible — which is what it is for.
Registering a scraper later means adding a layout and calling `IngestPrices`.

*A self-approved override returns 403, not the 409 `E_SEGREGATION_VIOLATION`
specified.* Every other maker-checker gate in this system answers a maker
approving their own work with 403 Forbidden; one endpoint answering 409 would
make the status code mean something different here than everywhere else.

*The staleness windows sit under `prices:override_approve`, not
`prices:write`.* Widening a window is how a stale book stops looking stale, so
it belongs with the grant that signs off a hand-typed price rather than with
the one that loads the feed. The change is audited with its old and new values.

Also built here rather than in Sprint 6: `RateAsAt` and `ConvertToBaseAsAt`
(`fx_valuation.go`), the dated side of FX. `fx.go` answers "what is the rate
now", which is the right question for a screen and the wrong one for a
valuation — re-running last quarter at today's rate would move a figure
already reported. Note that the valuation base is KES, not the accounting
module's `baseCurrency` constant, which is USD for presentation only.

### Sprint 6 — Valuation (10 d)

| Task | Days |
|---|---|
| `valuations`, `valuation_lines`, `RunValuation`, inputs hash | 3.0 |
| Percent-of-par and yield quotation handling; accrued profit integration | 1.5 |
| `mandate_fee_terms`/tiers + daily fee accrual resolved per day | 2.0 |
| Revaluation journal with delta posting and idempotency | 1.5 |
| Unit price and `fund_unit_holders` integration | 1.0 |
| WE-6, WE-7 suites | 1.0 |

**As built — five deviations from this specification, each deliberate.**

*Fee terms are scoped and effective-dated, not hung off a `mandate_version_id`.*
This repository has no mandate-version table; its versioned mandate is
`IPSDocument`. So `mandate_fee_terms` carries a scope (FIRM, FUND, PORTFOLIO)
with `effective_from`/`effective_to`, resolved most-specific-first per day —
the same shape the IPS, the asset-class universe and the risk-appetite limits
already use. Effective dating is what the mandate version was for, and this
gets it without inventing a table nothing else would read.

*The revaluation journal is keyed on the valuation, not on `(portfolio, date)`.*
The specified key `reval:<portfolio>:<date>` holds only while there is one
valuation per date, and there is not: a corrected price supersedes a valuation
and the correction must be able to post its own delta for the same date.
Keying on the valuation gives idempotency where it is needed — one journal per
valuation however many times a store is retried — while leaving a genuine
correction postable. A true re-run never reaches the journal at all: the
inputs hash matches and the engine stops.

*C2020 Management Fee Payable moved from `PAYABLE_SETTLEMENT` to a new
`ACCRUED_EXPENSE` role.* Found while building the NAV: the cash derivation
reads `PAYABLE_SETTLEMENT` as money owed on an unsettled trade, so a fee
accrual landing there would both understate what a portfolio can spend and be
taken off NAV twice — once as an unsettled payable and again as accrued fees.
No fee had ever been accrued, so the account moved with no entries behind it;
`backfillFeePayableRole` catches up a deployment seeded before the change.

*The models are named `PortfolioValuation` / `PortfolioValuationLine`, and the
services `RunPortfolioValuation` / `FinalisePortfolioValuation`.* Three
different things in this book are called a valuation — the firm's control
totals in `reconciliation.go`, a property revaluation in `property.go`, and
the pooled fund's in `funds.go` — and all three already owned the short names.
The prefix is what stops a call site reaching the wrong one.

*Percent-of-par reads the position's quantity as the nominal held, not the
security's `face_value`.* The skeleton in §4.8 multiplies `p.FaceValue`, but a
derived position carries no face value and the ledger already holds the
nominal as the quantity — which is how both WE-6 (250,000 nominal) and WE-7
(50,000,000 face) are actually stated. `marketValueOf` therefore computes
`quantity × price ÷ 100`, dividing last.

Also built here rather than in Sprint 7: nothing. The day-close gate reads
`portfolio_valuations.hard_price_exceptions`, which is stamped on the header
by this engine so the gate needs no re-derivation when it lands.

### Sprint 7 — Day lock and compliance integration (10 d)

| Task | Days |
|---|---|
| `day_locks`, `day_close_gate_results`, gate framework, preflight endpoint | 2.5 |
| `LockDay`, `ReopenDay` with approval; locked-day trigger; advisory locking | 2.0 |
| `reconciliations`, `reconciliation_breaks` with owner and resolution; segregation check | 2.0 |
| `mandate_rules` + evaluator + post-trade sweep + `mandate_breaches` | 2.5 |
| WE-8 suite | 1.0 |

**As built — six deviations from this specification, each deliberate.**

*The reopen approval is its own table, not `approvals(id)`.* The repository's
`ApprovalRequest.reference_id` carries a foreign key to `orders`, and a
business date is not an order — the same reason a ledger draft got its own
approval record in Sprint 3. `day_reopen_requests` has the same shape: a
requester, an approver who cannot be the requester, a reason of at least
twenty characters, and a state. It is **consumed** when used, so one approval
cannot reopen a day twice; a second reopening costs a fresh one.

*Ten gates, not nine.* `PRECEDING_DAY_LOCKED` was added. Without it a day
could be locked while the one before it was still open, which would make
figures final whose own inputs could still move. It counts business days, so a
Monday does not wait for Sunday, and it passes for the first day ever closed.

*Each gate runs in its own savepoint.* Found while building the WE-8 suite:
the draft gate queried columns that do not exist on `transaction_drafts`
(`state`, not `status`, and no `trade_date` — a draft's dates live inside its
jsonb payload), and the resulting SQL error aborted the enclosing transaction,
so every later gate reported "current transaction is aborted" instead of its
own answer. The query is fixed, and `runGate` now wraps each check in a
savepoint: one bad query cannot cost the whole checklist, and a check that
could not be made is reported as a failure, which is the right reading.

*Gate severities live in code, not in a table.* Unlike a threshold — which
moves, and is data — whether an open reconciliation break should stop a day
being closed is a structural decision about what the lock means. Softening one
is a code change with a review, not a row somebody can edit at 18:29.

*Mandate rules are scoped and effective-dated, with `mandate_version_id`
optional.* This repository has no mandate-version table; its versioned mandate
is `IPSDocument`, and a rule can also come straight from a regulation — the
related-party cap is Licensing Regs 2025 reg 39 and belongs to no IPS
document. The scopes all apply **at once**, unlike the fee terms where the
most specific wins: a portfolio with its own equity cap is still subject to
the firm's related-party cap, and resolving to one would quietly drop the
other. Where a rule restates a Board limit it carries `limit_code` and reads
the figure from `risk_appetite` rather than copying it.

*`pg_advisory_xact_lock` on the date, not a serialisable transaction.* The
specification's `withSerializable` would make two people closing two
*different* days contend with each other. The advisory lock is keyed on the
date, is released by Postgres at commit or rollback, and so cannot leave a
date permanently unclosable if a session dies.

The write guard is the part worth pointing at. `trg_lines_day_lock` is a
BEFORE INSERT trigger on `transaction_lines` that raises `E_DAY_LOCKED` for
any line dated on or before the latest locked day — asserted in the WE-8 suite
by a direct `INSERT` with the service bypassed entirely, which is the only
test that proves the lock is a property of the database rather than a habit of
the application. `assertDatesOpen`, the placeholder left in `ledger.go` in
Sprint 3, now calls through to the service half of the same check so that a
caller gets a sentence they can act on.

### Sprint 8 — Pre-trade, hardening and cutover (10 d)

| Task | Days |
|---|---|
| `pre_trade_checks` + simulation algorithm + suitability matrix (CoB reg 4) | 2.5 |
| Related-party 10% firm-scope rule + boundary tests (Licensing reg 39) | 1.0 |
| Property-based invariant suite; load test against N1–N4 | 2.0 |
| Observability: metrics, alerts, dashboards | 1.5 |
| Retention jobs, backup and restore drill, hash-chain verifier | 1.5 |
| Shadow-run triage and per-portfolio cutover | 1.5 |

**Phase 4 exit:** F2–F8, A3, A4, A6–A10, A12 pass; guide §7 criteria "valuations match the business
spreadsheet to the cent for three sample portfolios" and "a day cannot be locked while breaks remain
open" demonstrated.

### Summary

| Phase | Sprints | Engineer-days | Elapsed |
|---|---|---|---|
| Phase 3 | 1–4 | 40 | 8 weeks |
| Phase 4 | 5–8 | 40 | 8 weeks |
| **Total** | **8** | **80** | **16 weeks** |

Critical path: Sprint 1 securities master → Sprint 2 ledger → Sprint 3 derivation → Sprint 6
valuation → Sprint 7 day lock. Sprints 4 and 5 are parallelisable with a second engineer, reducing
elapsed time to approximately 12 weeks. The 20-business-day parity requirement (F4) runs
concurrently from the end of Sprint 3 and must not be compressed.
