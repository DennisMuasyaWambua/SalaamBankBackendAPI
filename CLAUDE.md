# CLAUDE.md

## Codebase Overview

A Shariah-compliant fund and portfolio management backend for Salaam Investment Bank (Kenya): a single-tenant Go REST API covering client onboarding/KYC, AML/CFT/CPF risk scoring, compliance screening, financial-risk assessment, the Board's risk-appetite register, funds/portfolios/orders, double-entry accounting with a fixed-deposit profit engine and private financing, investment property, FX, reporting and an append-only audit trail.

**Stack:** Go 1.27 · chi v5 · GORM + pgx (PostgreSQL 17) · JWT + Microsoft Entra OAuth2 · zap · hand-rolled SMTP · local-disk document store · fpdf/maroto (PDF) · excelize (xlsx).

**Structure:** `cmd/main.go` boots (config → AutoMigrate → a strictly ordered idempotent seed chain → KYC monitor → chi on `:8080`). `internal/routes` wires ~20 resource groups under `/api`; `internal/auth` supplies `Authenticate` + `RequirePermission`; `internal/handlers` (26 files) only binds and serialises; `internal/services` (74 files) owns every business rule and all DB access; `internal/models` (~55 GORM structs) is pure data. `mail`, `storage`, `branding` and `docs` are small infrastructure packages.

### Working rules worth knowing before editing

- Business logic belongs in `internal/services`. Handlers never check permissions (route middleware does) and never pick HTTP status codes (`services.Error` carries them).
- Access control is two-level: the route gates by **permission**, the service gates by **identity** (maker ≠ checker ≠ approver, no self-approval) — even for ADMIN.
- Never rewrite history: reverse a posted transaction with a contra entry, supersede a published version, deactivate rather than delete.
- Money reaches the ledger only through the journal engine (`services/journal.go`, the v8 template's model): a journal of N lines tagged by client/portfolio/custodian/investment is captured DRAFT/PENDING, approved by a different person while maker-checker is on (`system_settings.go`, off by default), rejected with a reason, or reversed by a journal that is itself approved. `journal_entries` holds posted lines only. Modules not yet moved onto approval still post through `writeJournalPair`, which applies the same period lock and line dimensions.
- Thresholds are data, not constants — add a limit to `services/risk_appetite.go` and read it with `LimitOr`.
- Schema changes go in `internal/models` plus the AutoMigrate list in `services/initialization.go`; there are no SQL migration files, and every backfill must be safe to re-run on each boot.
- Adding a permission means bumping `defaultsRevision` in `services/rbac.go`, or existing deployments never receive it.
- Money is `float64` with `round2` applied at each step and the final period of a schedule absorbing residual rounding.

For detailed architecture, module guides, exact formulas, data-flow diagrams and the full gotcha list, see [docs/CODEBASE_MAP.md](docs/CODEBASE_MAP.md).
