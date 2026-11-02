# Gap Analysis — Discretionary PMS Developer Guide vs. the current system

**Source document:** `Related docs/Discretionary_PMS_Developer_Guide.docx` — "Discretionary Portfolio
Management System: business and functional guide for the build" (10 sections: what the system does,
business flow, navigation, core data objects, operating cycle, rules and calculations, build order,
working arrangements, glossary, sources).

**Assessed against:** this repository at `main` (`8757a2e`), plus the sibling frontend
`../FundManagementFrontend`.

**Date of assessment:** 2 November 2026.

---

## 1. The shape of the gap

The guide assumes one architecture, stated plainly in its §1 and §4: a per-client **investment book
of record** in which *transactions are the only input*, where holdings, cash and valuations are
**derived and never entered**, closed and **locked daily**, with a **rule engine** testing each
portfolio's own mandate before and after every trade.

The system as built is a **placement and fund book**:

- `Portfolio.AUM` and `Portfolio.CashBalance` (`internal/models/models.go:504`) are stored columns
  mutated as events happen, not sums over transactions.
- Holdings are typed in or imported per fund valuation (`models.FundHolding`,
  `internal/models/risk_and_funds.go:532`; `AddHoldingHandler`, `ImportHoldingsHandler`).
- Valuation is an undated, unlocked `POST /api/valuation/run` that totals the book and reports four
  pass/fail controls (`internal/services/reconciliation.go:106`).
- Mandate limits live as a **firm-level Board register** measured periodically
  (`internal/services/risk_appetite.go`), not as per-portfolio rules tested per order.

The consequence is lopsided coverage. The **front office and compliance half** of the guide —
onboarding, KYC, AML, screening, agreements, policy versioning — is built beyond what the guide
asks for. The **middle and back office half** — positions, prices, daily close, the compliance
engine, performance, fees — is largely absent, and some of it cannot be added without reworking how
positions are held.

---

## 2. Already covered

| Guide expectation | Where it lives |
|---|---|
| Users, roles, permissions, maker-checker throughout | `services/rbac.go`, `auth.RequirePermission`, route-level gating |
| Audit trail across every module | `models.AuditLog`, `services/audit.go`, `GET /api/audit` |
| Client record: KYC, AML rating, risk profile, documents, portfolios | `models/aml_risk.go`, `services/kyc.go`, `services/onboarding_flow.go` — **exceeds** the guide: risk-factor rules as data, KYC exceptions, screening evidence, periodic KYC monitor |
| No service before a signed client agreement (Conduct of Business reg 13) | `services/onboarding_flow.go:808` refuses activation until `AgreementRecordedAt` is set |
| Mandate/policy versioned, never edited in place | `models.IPSDocument` + `IPSAllocationRule`, publish/supersede chain |
| Portfolio linked to its own custody account; custodian register | `Portfolio.CustodianID`, `models.Custodian` (deactivated, never deleted) |
| A posted transaction is reversed, never deleted or overwritten | `Transaction.ReversalOfID`, `services.ReverseTransaction` |
| Daily client cash reconciliation against the custodian | `models/custodian_cash_statement.go`, upload + line-by-line compare, missing lines counted as exceptions in their own right |
| Accounting records on IFRS: chart of accounts, journals, trial balance, P&L, balance sheet | `services/accounting.go`, `services/accounting_reports.go` |
| Every amount carries a currency; rates stored per published date | `Transaction.Currency/FXRate/BaseAmount`, `models.ExchangeRate` (CBK indicative mean, stored not re-fetched) |
| Monthly CMA capital adequacy return, preparer ≠ approver | `services/cma_reports.go` (RBCA), `handlers/cma_report_export.go` |
| Rules held as data rather than code | `risk_appetite.go` limits read through `LimitOr`, AML factor rules, asset-class bands |
| Dashboard | `services/dashboard.go` — the guide schedules this last (P8); it already exists |

---

## 3. Missing outright

Ordered roughly by how much else depends on them.

### 3.1 Security and issuer master

There is no `Security` model. `Order.InstrumentID` is a free-text `varchar(100)` ISIN
(`models/models.go:384`) and `FundHolding.SecurityCode` is typed per valuation line. The guide's
rule — *must not be traded unless approved in the investment universe* — has nothing to enforce
against, and everything in §4 that hangs off a security (prices, coupons, maturity, issuer, asset
class) hangs off nothing. `models.AssetClass` is a register of **classes**, not instruments.

### 3.2 Price master

No `Price` table, no price source, no stale-price exception list, no override with reason and
approver. A price exists only as a number typed onto a holding line
(`FundHolding.MarketPrice`). `models.ExchangeRate` is exactly the right precedent — store every
price actually used, by security and date, with its source — and nothing equivalent exists for
securities.

### 3.3 Daily close and day lock

The guide calls the daily close the heart of the system, and names one rule as carrying most of the
discipline: **a day cannot be locked while it has open reconciliation breaks or unreviewed
breaches.** There is no valuation date, no lock, no re-open-with-approval, and no concept of a
locked day being read-only.

The nearest existing mechanism is `FundValuation` moving to `FINAL` for one fund on one date, after
which it is never edited (`services/funds.go` finalise). Right bones, wrong grain: per fund,
manually assembled, not a firm-wide dated close.

### 3.4 Mandate rule engine, pre/post-trade checks and breach log

Absent in every part:

- No rule model (rule type, limit, measure, hard vs. soft).
- No pre-trade simulation of the portfolio *after* the proposed order.
- No post-trade daily sweep, and therefore no **passive breach** (a limit broken by price movement
  or client flows rather than by a trade).
- No `Breach` record with cause, owner and resolution note; no "must not be closed without a
  resolution note".
- No notifiable-breach flag driving the 24-hour CMA alert (reg 27).

`CheckOrder` (`services/orders.go:824`) is only the checker **stage** of maker-checker — it tests no
limits at all. Band breaches today are free-text `Warnings` strings on allocation versions
(`PortfolioAllocationVersion.Warnings`) and fund valuations, deliberately warnings rather than
refusals.

### 3.5 Suitability record per discretionary transaction (reg 4)

Suitability is assessed once, at onboarding (`services/eligibility.go`). Nothing records a
suitability result against the client's risk profile **per trade**, which is what the regulation and
the guide both require.

### 3.6 Contract notes (reg 14)

No model, no generation from a transaction, no delivery log, no "must not be issued later than the
next trading day" rule. Zero coverage of a hard regulatory deadline.

### 3.7 Settlement tracking and the two dates

`Order.PlacementDate` is labelled, literally, "Trade / Settlement Date"
(`services/order_capture.go:97`) — one field serving both. `Transaction` carries only `TxnDate`
(`models/models.go:711`). The guide's core rule cannot be expressed:

> Holdings and valuations are based on trade date, while cash availability is based on settlement
> date.

### 3.8 Complaints register (reg 16)

Nothing — no hits anywhere in the codebase. The guide wants owners, progress updates at least every
three months, timers, and escalation to the CMA within 24 hours for complaints unresolved after
three months.

### 3.9 Conflicts of interest register (reg 12)

Nothing. Identification, how each conflict is managed, and disclosure are all unmodelled.

### 3.10 Performance and attribution

No time-weighted return, no money-weighted return, no benchmark level series — `Fund.Benchmark` is a
label string (`models/risk_and_funds.go:459`). `services/profit_report.go` reports profit in money
per period, which is not a return and cannot be compared to a benchmark.

### 3.11 Models and rebalancing

No model portfolios, no drift-to-model per client, no rebalancing across many portfolios at once.

### 3.12 Block orders and allocation

`Order.PortfolioID` is `not null` — one order is one portfolio. No block capture, no post-execution
allocation across portfolios.

### 3.13 Fee engine

No fee terms on the mandate, no fee base (average or closing value), no rate tiers, no fee run →
approval → fee statement (reg 8). What exists is a per-order profit-share split for fixed deposits
and private financing, plus generic accounts-receivable invoicing (`services/billing.go`). The
guide's rule *must not use a rate that is not in the mandate* has no mandate field to read.

### 3.14 Accounting period close

No period lock anywhere in `services/accounting.go`. Period statements are computed on the fly;
nothing prevents posting into a closed month.

### 3.15 Reference data and calendars

Only custodians are a register. Banks, brokers and counterparties are free text on the order
(`Order.Counterparty`). There is no holiday calendar, so "next trading day" and settlement-date
arithmetic have no business-day source.

### 3.16 Seven-year retention (regs 33–36)

Not expressed anywhere — no retention policy, no retention metadata, no archival path.

### 3.17 CMA returns calendar

The RBCA capital adequacy return is built. The **calendar** is not: monthly within 15 days,
quarterly within 15 days, half-yearly within 30 days, annual within 3 months, each with a due date,
an owner, sign-off and submission tracking (Licensing Regs 2025 reg 40). Management accounts and the
portfolio report are not modelled as returns at all.

---

## 4. Present, but shaped differently

These need rework rather than addition.

| Guide rule | Current state | What it implies |
|---|---|---|
| Holdings **must not** be entered manually; computed from transactions (§4) | `AddHoldingHandler`, `AddHoldingsHandler`, `ImportHoldingsHandler`; `Portfolio.AUM`/`CashBalance` are mutated balances | The largest structural divergence. Most of §4–§6 depends on closing it: positions become a projection over transactions, and the stored columns become reads |
| Money stored as a decimal type, **never floating point**; rounding agreed per field (§6) | DB columns are `decimal`, Go carries `float64` with `round2` at each step — documented as deliberate in `CLAUDE.md` | The guide names this as a known failure mode. Needs a written, owner-signed decision rather than an implicit deviation |
| Every change records who, when, **old value and new value** (§6) | `AuditLog.Detail` is free text; no structured before/after | Add old/new columns, or a structured change payload, before the seven-year retention promise means anything |
| Client cash reconciled by someone **other than the payment approver** (regs 28–30) | Daily cash reconciliation exists; no segregation enforced between reconciler and payment approver | The two-level pattern (route gates by permission, service gates by identity) already exists everywhere else — apply it here |
| Client securities segregated and reconciled **monthly**, including with the custodian (reg 31) | Partially implied by `FundHolding.StatedPctOfMarketValue` and `Source: CUSTODIAN`; no rec run, no breaks list, no sign-off | A securities reconciliation to match the cash one |
| One mandate version per portfolio at a time: objective, benchmark, bands, restrictions, fee terms | `IPSMandate` (`models/models.go:554`) is three percentages and a review date, unversioned; the versioned `IPSDocument` is FIRM- or FUND-scoped | Either promote `IPSMandate` to a versioned per-portfolio record, or allow `IPSDocument` to be portfolio-scoped and carry limits, restrictions and fee terms |
| Income and corporate events **forecast** then matched as cash arrives (§6) | Fixed-deposit profit schedules, sukuk detail and the maturity ladder forecast well (`profit_accrual.go`, `fixed_deposit_profit.go`) | Generalise to an expected-event model (coupon, dividend, maturity) matched against arriving cash |
| Source of funds captured **with each investment** (reg 26) | Captured once on the AML profile (`models/aml_risk.go:266`) | Add it to the deposit/cash-flow capture |
| Client reports: statements, valuation **and performance** | Statements, holdings and profit reports exist (`handlers/funds_export*.go`, `services/pdf/`) | Performance-vs-benchmark reporting follows from §3.10 |
| Breaches: a day cannot be locked with unreviewed breaches | Risk-appetite measurements carry `BREACH` status and log a warning (`risk_appetite.go:605`) | Firm-level breach status exists; portfolio-level breach records and the gating rule do not |

---

## 5. Reverse gap — what the guide omits

The guide never mentions several substantial, working parts of this system:

- **Investment property**, tenants, leases and rent collection (`models.Property`, `Lease`,
  `services/property.go`, `rent_schedule.go`).
- **Private financing facilities** with repayment schedules and profit splits
  (`services/private_financing.go`, `private_credit_universe.go`).
- **Shariah compliance screening** and the Shariah review approval module
  (`services/screening.go`).
- **The Board risk-appetite register** with versioning, guard rails and measurements
  (`services/risk_appetite.go`).
- **Fixed-deposit rollovers, rate changes and reverse-rollovers**.

Either the guide is scoped to a narrower discretionary product than SIBK actually runs, or it was
written without these in view. This must be settled before the build order in §7 is agreed, because
those phases assume a much smaller asset universe than the live one — and a security master
(§3.1) designed without property or private credit in mind will not fit it.

---

## 6. Suggested order

Reconciling the guide's phases with what already exists:

1. **Security and issuer master, then the price master** (guide P1 and P4). Unblocks valuation,
   compliance, performance and contract notes. Follow the `ExchangeRate` pattern: store every price
   used, by security and date, with its source.
2. **Two dates on every transaction** (trade and settlement), and **positions derived from
   transactions**, with `AUM`/`CashBalance` becoming reads rather than stored state (P3).
3. **Dated valuation and the day lock** (P4), generalising `FundValuation`'s finalise into a
   firm-wide close gated on open breaks and unreviewed breaches.
4. **Mandate rules as data, plus the pre/post-trade engine and breach log** (P6). The
   limits-as-data pattern in `risk_appetite.go` transfers cleanly down to portfolio level.
5. **Contract notes and settlement tracking** (P6) — small effort, hardest regulatory deadline.
6. **Complaints and conflicts registers** (P2) — small, self-contained, currently a straight
   compliance exposure.
7. **Fee engine from mandate terms**, then **performance (TWR and MWR)**, then the **CMA returns
   calendar** (P7).

Items 5 and 6 are independent of the architectural work in 1–4 and can run in parallel.

Cross-cutting, and best done alongside item 2 while transactions are being reworked: structured
old/new values on the audit trail, the reconciler ≠ payment-approver separation, source of funds per
deposit, and a written decision on decimal money.

---

## 7. Open questions for the business

1. Does the discretionary product described in the guide **replace** or **sit alongside** property,
   private financing and the fund/placement book that the system runs today?
2. Money as decimal versus the current `float64` + `round2`: accept the deviation in writing, or
   schedule the migration?
3. Who are the named owners the guide's §8 asks for — one each for KYC, valuation and fees?
4. Which of the guide's worked-example spreadsheets exist today? Valuation and fees cannot be
   signed off against "matches the business spreadsheet to the cent" without them.
5. The guide dates the Licensing Regulations 2025 to 11 December 2025 with twelve months to comply.
   What is the firm's own compliance deadline, and which of §3's gaps fall inside it?
