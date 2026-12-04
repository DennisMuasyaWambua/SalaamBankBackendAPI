# CLAUDE.md

## Codebase Overview

A Shariah-compliant fund and portfolio management backend for Salaam Investment Bank (Kenya): a single-tenant Go REST API covering client onboarding/KYC, AML/CFT/CPF risk scoring, compliance screening, financial-risk assessment, the Board's risk-appetite register, funds/portfolios/orders, double-entry accounting with a fixed-deposit profit engine and private financing, investment property, FX, reporting and an append-only audit trail — plus a second, decimal-based, insert-only client-portfolio ledger (Phase 3/4) with day-close, pre-trade, mandate-rule, security/price-master and fee-accrual subsystems now built on top of it.

**Stack:** Go 1.27 · chi v5 · GORM + pgx (PostgreSQL 17) · JWT + Microsoft Entra OAuth2 · zap · hand-rolled SMTP · local-disk document store · fpdf/maroto (PDF) · excelize (xlsx) · `shopspring/decimal`-backed `internal/money`.

**Structure:** `cmd/main.go` boots (config → AutoMigrate over a hand-ordered model list, one at a time → a strictly ordered idempotent seed/backfill chain → monitors → chi). `internal/routes` wires ~29 resource groups under `/api`; `internal/auth` supplies `Authenticate` + `RequirePermission`; `internal/handlers` (46 files) only binds and serialises (three files are the deliberate exception, for PDF/xlsx rendering); `internal/services` (181 files) owns every business rule and all DB access; `internal/models` (27 files, ~90 GORM structs) is pure data. `mail`, `storage`, `branding`, `docs` and `money` are infrastructure packages.

### Working rules worth knowing before editing

- Business logic belongs in `internal/services`. Handlers never check permissions (route middleware does) and never pick HTTP status codes (`services.Error` carries them).
- Access control is two-level: the route gates by **permission**, the service gates by **identity** (maker ≠ checker ≠ approver, no self-approval) — even for ADMIN. Named exceptions: Opening Balance batches and the client-cutover onboarding wizard both explicitly allow self-approval; `ReviewFinancialRisk` explicitly skips reviewer≠preparer.
- Never rewrite history: reverse a posted transaction with a contra entry, supersede a published version, deactivate rather than delete. Applies to both ledgers.
- Money reaches the **legacy** ledger only through the journal engine (`services/journal.go`, the v8 template's model — confirmed descended from `prototype-script.js` at the repo root): a journal of N lines tagged by client/portfolio/custodian/investment is captured DRAFT/PENDING, approved by a different person while maker-checker is on (`system_settings.go`, off by default), rejected with a reason, or reversed by a journal that is itself approved. A **second**, decimal (`internal/money`), insert-only ledger (`services/ledger*.go`, `models/ledger.go`) now runs alongside it per `docs/PHASE_3_4_SPEC.md` — the two meet only at an explicit posting adapter; check `services/ledger_parity.go` for whether they currently agree on a given portfolio.
- The client-cutover onboarding wizard (`services/onboarding.go`/`onboarding_csv.go`, `handlers/client_cutover.go`) is a **different feature** from the pre-existing client-KYC onboarding workflow (`services/onboarding_flow.go`, `handlers/onboarding.go`) — both use "onboarding" vocabulary; check the file before assuming which one a search result belongs to.
- Thresholds are data, not constants — add a limit to `services/risk_appetite.go` and read it with `LimitOr`.
- Schema changes go in `internal/models` plus the hand-ordered AutoMigrate list in `services/initialization.go` (ordering is load-bearing); there are no SQL migration files — use a `*_schema.go` file for anything AutoMigrate can't express (triggers, partial indexes, CHECK constraints), and every backfill must be safe to re-run on each boot.
- Adding a permission means bumping `defaultsRevision` in `services/rbac.go`, or existing deployments never receive it.
- Money is `float64` with `round2` in the legacy ledger and most of `services/`; the new Phase 3/4 ledger uses `internal/money.Numeric`/`Amount` (banker's rounding) instead — never mix the two casually.

For detailed architecture, module guides, exact formulas, data-flow diagrams and the full gotcha list, see [docs/CODEBASE_MAP.md](docs/CODEBASE_MAP.md).
