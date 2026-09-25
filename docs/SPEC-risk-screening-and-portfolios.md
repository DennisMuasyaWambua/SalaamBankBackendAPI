# Specification — KYC-driven Risk Screening and the Funds & Portfolio module

**Status:** Draft v2.3 for sprint planning · **Date:** 2026-09-22 · **Platform:** Salaam Fund Management (Go/chi/GORM API, Next.js UI, Postgres, file-backed document store)

**v2 changes:** the Zigram API integration is **deferred to Phase 3** (Appendix A keeps its full design). **v2.1:** in the MVP the Risk & Compliance Officer runs each screening in the **PreScreening.io portal** and records the portal's outcome here — case ID, case status and score, per-subject outcome, hits by check type, the PDF report — so the portfolio gate works from day one and the API later fills the very same record automatically. **v2.2:** the two risk assessments are named and separated — **compliance risk** (Risk & Compliance Officer, portal screening) and **financial risk** (Accountant, books of accounts, reviewed by the Finance Manager) — each with its own rating, combined into the client's overall risk rating; the financial assessment moves into the MVP. **v2.3:** the **Risk Appetite Register** (§13) holds every threshold from the Risk Appetite Statement — editable by Admin, CEO or Finance Manager, versioned and Board-approved — and is the single source the gates and monitors read; the **Funds module** (§14) adds funds with participating clients, permitted asset classes and holdings, modelled on the TAUF Portfolio Holdings Report, with **profit rate** and **accrued profit** replacing interest throughout. Historical (hard-copy) clients and their portfolios are onboarded **without a KYC gate** (decision recorded in §0).

This document extends what is already live: the CLIENT ONBOARDING FORM capture, the KYC assessment (`internal/services/kyc.go`, 98 % approval gate), KYC monitoring and alerts, the document store, `ApprovalRequest`, the audit log and the permission catalogue in `internal/services/rbac.go`. Tables and routes are marked **(exists)**, **(extend)** or **(new)**.

---

## 0. Scope, assumptions and decisions

- **Two risk types, two assessments, two owners.** (1) **Compliance risk** — sanctions, PEP, adverse media and watchlists on the client and every listed director/beneficial owner, run by the Risk & Compliance Officer in the PreScreening.io portal and recorded here (provider `PORTAL` in the MVP, `ZIGRAM_API` later); produces `compliance_risk_rating`. (2) **Financial risk** — the books-of-accounts assessment of the client's capacity and the legitimacy of the funds, prepared by the Accountant from financial evidence and reviewed by the Finance Manager; produces `financial_risk_rating`. Each rating is LOW / MEDIUM / HIGH (compliance can also be PROHIBITED); the client's **overall risk rating** is the worse of the two. Both assessments feed the portfolio gate and are shown side by side wherever a client appears.
- **Portfolio gate — new clients only.** A portfolio for a client onboarded through the system (`onboarding_source = NEW`) is **activated** only when the file scores **≥ 98 %** on the KYC checklist *and* the latest entity screening is cleared and current. One audited exception: a *KYC override* for a new client. A screening outcome of **RED** is a hard block with no override.
- **Historical clients are not gated.** KYC at today's standard was not a requirement when hard-copy clients were taken on, so a client with `onboarding_source = HARD_COPY` — and every portfolio they already hold — is onboarded **without any KYC or screening precondition**: created ACTIVE, flagged **Legacy**, KYC completeness shown as information only. The file is brought up to standard through KYC monitoring alerts, not by blocking. Entity screening for legacy clients is queued as work for Compliance, never a precondition; the one thing that still acts on a legacy client is a confirmed sanctions hit (RED), because that is a sanctions obligation rather than a KYC gap — behind `LEGACY_RED_SUSPENDS` (default true).
- **Screening provider model.** `screening_records.provider ∈ {PORTAL, ZIGRAM_API}`. In the MVP the officer runs the case in the PreScreening.io portal (which covers the sanctions, PEP, adverse-media and watchlist checks configured on the project) and records the portal's outcome in a form whose fields are the portal's own: case ID, case status (Red/Amber/Green/Grey), case score (x/10), composite application status, per-subject status/score and hit counts by check, plus the portal's PDF report as evidence. Phase 3 has the API write exactly those fields; the record, the decision workflow, the gate and the UI stay.
- **Roles map onto the seeded roles:** Admin → `ADMIN`, CEO → `CEO`, Finance Manager → `FINANCE MANAGER`, Risk & Compliance Officer → `RISK`, Accountant → `ACCOUNT`; **new** `PORTFOLIO MANAGER`, `PORTFOLIO USER` (allocated user), `ONBOARDING CLERK`. `DIRECTOR` and `LEGAL` keep their current grants.
- **Kenya context.** KRA PIN, CR12, ICPAK auditors, KRA Tax Compliance Certificate. Which sanctions/PEP/adverse-media lists a screening covers is a setting of the PreScreening.io project, not of this system; the record stores the project used.

---

## 1. Functional specification — document structure

1. **Purpose & scope.** Add entity and books-of-accounts screening after KYC capture; rebuild Funds & Portfolio so creation is gated on KYC completeness (≥ 98 %) and screening outcome for new clients, with IPS-governed asset allocation and a legacy path for historical clients.
2. **Actors.** Onboarding Clerk (forms, documents, legacy capture), Risk & Compliance Officer (records/decides screening, approves overrides), Accountant (books checklist), Finance Manager (reviews books, publishes IPS, activates portfolios, approves partial allocations), Portfolio Manager (portfolios, allocations), Allocated User (views assigned portfolios/statements), CEO/Admin (publish IPS, acknowledge overrides).
3. **KYC completeness (exists).** Boolean requirements — identity fields, signatures, current documents — scored met/total; `GET /api/clients/{id}/kyc`; threshold 98 %, applied to clients onboarded through the system; informational for hard-copy clients.
4. **Entity screening (new, MVP as PORTAL).** One run per client covering the entity and its directors, executed in the PreScreening.io portal and recorded here: portal case ID, case status/score, per-subject status/score and hits by check type, PDF report; decision CLEARED/ESCALATED/DECLINED; validity 90 days; stale when a director changes; re-screen action. Provider interface ready for the API (Appendix A).
5. **Financial risk assessment (new, MVP).** The books-of-accounts assessment: ten-item evidence checklist with uploads and entered figures; computed capacity ratios against the intended placement; result SATISFACTORY / QUALIFIED / UNSATISFACTORY → `financial_risk_rating` LOW / MEDIUM / HIGH; Accountant prepares, Finance Manager reviews (maker-checker); valid 12 months or until a placement exceeds the assessed capacity; required for *new* CORPORATE/PENSION clients before activation (and for individuals above a placement threshold) once `FEATURE_FINANCIAL_GATE` is on.
6. **Client risk ratings (new).** `compliance_risk_rating` (from the portal screening: RED → PROHIBITED, PEP or AMBER → HIGH, else LOW/MEDIUM by nexus), `financial_risk_rating` (from the assessment result), and `overall_risk_rating` = worse of the two. Each component may be overridden by its owner (Compliance / Finance Manager) with a justification; shown as a two-part pill on the register, client page and portfolio cards.
7. **KYC override (new).** For a *new* client below 98 %: justification, risk-acceptance checkbox, approval by Risk & Compliance, acknowledgement by CEO or Finance Manager, 90-day expiry, audited, badge on the portfolio.
8. **Legacy onboarding (new).** Hard-copy client captured with the existing form (`HARD_COPY`); their existing portfolios captured as they stand (placement, inception date, custodian, allocation with out-of-range lines allowed and flagged, IPS optional); wizard for single capture, CSV bulk import for the backlog; everything carries the **Legacy** badge and is monitored.
9. **Asset classes (new).** Firm catalogue with `min_allocation_pct`, `max_allocation_pct`, `strategic_target_pct`; feasibility Σmin ≤ 100 ≤ Σmax; IPS versions may override per class.
10. **IPS documents (new; replaces `IPSMandate` numbers).** PDF/Word upload, in-app preview, Draft → Published → Superseded versioning, firm- or portfolio-scope, publish restricted to Admin/CEO/Finance Manager, allocation rules attached per version.
11. **Portfolios (extend).** Client, name, placement + currency, custodian, assigned users, IPS version, allocation set; eligibility snapshot frozen at activation; `is_legacy`; statuses DRAFT → PENDING_ACTIVATION → ACTIVE → SUSPENDED_REVIEW / KYC_LAPSED / CLOSED.
12. **Allocation (new).** Versioned sets validated against IPS rules: per-class range, total 100 % (partial only with justification + FM approval), target-deviation warnings, suggestion engine, live pie.
13. **Views (new).** Card grid with pie, sortable list, detail page (overview, allocation, IPS, screening, history, statements), search across clients and portfolios.
14. **Security & audit.** TLS 1.2+, AES-256 at rest (disk + application-level encryption for screening hit details and identifiers), consent records, append-only audit with before/after, 7-year retention.
15. **Monitoring & metrics.** Screenings recorded/expiring, decision queue age, portfolios created, KYC pass rate, open overrides; Compliance and Finance dashboards. Provider latency/error metrics arrive with Phase 3.
16. **Rollout.** Feature-flagged, phased: shadow → enforce for new clients → legacy migration (no gate) → books required → Zigram API.
17. **Risk Appetite Register (new, §13).** The quantitative limits and appetite levels of the Risk Appetite Statement, held as editable, versioned data rather than code constants: every threshold the platform enforces or monitors — the KYC completeness minimum, the financial-risk capacity ratios, screening validity, concentration and liquidity limits — is a row an Admin, CEO or Finance Manager can change, with Board approval recorded on publication.
18. **Funds (new, §14).** A fund is the investment vehicle that holds securities (e.g. Takaful Umbrella Fund, TAUF): create it, assign participating clients, permit asset classes with their ranges, and record holdings by region and class. Holdings carry **profit rate** and **accrued profit** — never "interest" — and the holdings report reproduces the TAUF layout.

---

## 2. Screening service design (provider-agnostic; portal now, API later)

### 2.1 Provider interface

```go
// internal/screening
type Provider interface {
    // Submit runs the provider's checks for the subjects and returns a result,
    // or ErrPortal when the officer runs the case in the portal and records
    // the outcome through the form.
    Submit(ctx context.Context, req Request) (Result, error)
    Name() string // "PORTAL" | "ZIGRAM_API"
}

type Request struct {
    RecordID  string            // our idempotency key (sent as the provider's client reference later)
    Client    SubjectInput      // entity or individual
    Directors []SubjectInput    // corporate only
    Options   map[string]string // monitoring etc. (Phase 3)
}

type Result struct {
    Outcome   string          // GREEN | AMBER | RED | GREY
    Score     int             // 0–10
    Subjects  []SubjectResult // per subject: outcome, score, hits by check
    Reference string          // provider case id
    Report    io.ReadCloser   // PDF, optional
    Raw       []byte          // provider body, encrypted at rest (Phase 3)
}
```

`PortalProvider.Submit` returns `ErrPortal`; the service then expects the officer's form (§2.2), whose fields are `Result`'s fields. `ZigramAPIProvider` (Appendix A) fills `Result` from the API. The service, gate, UI and audit never branch on the provider beyond that.

### 2.2 Portal-recorded screening (MVP)

The officer works in two windows: the PreScreening.io portal, where the case is run (entity plus directors as associations), and this system, where the outcome is recorded against the client. A **Open in portal** link (`SCREENING_PORTAL_URL`, e.g. `https://qaapp.prescreening.io/`) sits on every screening record.

- **Start.** `POST /api/clients/{id}/screenings {"provider": "PORTAL"}` creates `screening_records{status: IN_PROGRESS}` and one `screening_subjects` row per subject (client + each director) and returns the record with a **subject sheet** — the names, IDs, DOBs, registration numbers and countries to key into the portal, in the portal's field order — so the two systems screen the same people. Requires `screening:run` and `screening_consent_at` on the client; a second start while one is open → 409 `SCREENING_IN_PROGRESS`.
- **Record the portal outcome.** `PUT /api/screenings/{id}/findings` — the fields are the portal's:

    ```json
    {
      "portal_project_id": 1354,
      "portal_case_id": "PS.00035898104",
      "screened_on": "2026-09-22",
      "case_status": "Amber",
      "case_score": 4,
      "composite_application_status": "Need Review",
      "subjects": [
        { "subject_id": "…client…",    "portal_entity_id": "EN.00020160160", "status": "Green", "score": 0,
          "hits": { "sanctions": 0, "pep": 0, "adverse_media": 1, "watchlist": 0 },
          "note": "One adverse-media article, unrelated company of the same name — dismissed in portal" },
        { "subject_id": "…dir-ali…",   "portal_entity_id": "EN.00020160161", "status": "Amber", "score": 4,
          "hits": { "sanctions": 0, "pep": 1, "adverse_media": 0, "watchlist": 0 },
          "note": "PEP: county executive 2018–2022 (confirmed match)" },
        { "subject_id": "…dir-fatma…", "portal_entity_id": "EN.00020160162", "status": "Green", "score": 0,
          "hits": { "sanctions": 0, "pep": 0, "adverse_media": 0, "watchlist": 0 } }
      ],
      "summary": "PEP association on one director; no sanctions hits."
    }
    ```

    `case_status` maps to `outcome` (Red → RED, Amber → AMBER, Green → GREEN, Grey → GREY); `case_score` is the portal's `x/10`; `composite_application_status` is stored as `provider_review_state` (Need Review → NEEDS_REVIEW, Open → OPEN, Closed - … → CLOSED). Hit counts per check are the portal's *HitsFound* figures; the note is where the officer records what the portal review concluded (true match, dismissed, pending). `portal_case_id` must match `^(PS\.|CA)[0-9A-Z.]+$` and is unique across records (409 `CASE_ALREADY_RECORDED` naming the existing record).
- **Evidence.** `POST /api/screenings/{id}/evidence` (multipart PDF/PNG/JPEG ≤ 20 MB, owner `SCREENING`, label). The **portal PDF report is mandatory**; screenshots of the case view are optional.
- **Complete.** `POST /api/screenings/{id}/complete` validates: portal case ID present and well-formed, `case_status`, a status for every subject, the PDF report attached → `status: COMPLETED`, `completed_at`, `valid_until = screened_on + SCREENING_MAX_AGE_DAYS` (90). GREEN → `decision: CLEARED` by the recording officer; AMBER/GREY → decision queue; RED → §7.6 handling. A record whose `composite_application_status` is still *Need Review* in the portal can be completed but cannot be CLEARED until the officer updates it to *Closed - …* (the portal's own review must finish first).
- **Decide.** `POST /api/screenings/{id}/decision {decision, note}` by `screening:decide`. `SCREENING_FOUR_EYES=true` requires the decider to differ from the recorder (default false; switch on once the team has more than one officer).
- **Refresh from portal.** `PUT …/findings` stays open after completion for the portal fields only (status, score, composite status, hit counts) so an officer can bring across a later portal change — a reviewer closing the case, a monitoring hit; each update is audited with before/after and a change to Red triggers §7.6. In Phase 3 the webhook does this.
- **Currency.** The daily sweep raises `SCREENING_EXPIRING` (30 days) and `SCREENING_EXPIRED` alerts; on expiry, portfolios of *new* clients go `SUSPENDED_REVIEW` when `SCREENING_EXPIRY_SUSPENDS` (false in Phase B, true from Phase C). Adding, removing or renaming a director sets `stale = true` on the latest record (the portal case no longer covers the same people); eligibility treats stale as missing.
- **Re-screen.** A new run supersedes the previous (`superseded_by_id`); history retained and shown on the client page.
- **Risk taxonomy.** Outcome GREEN/AMBER/RED/GREY; score 0–10; flags derived from the counts and notes: `SANCTIONS_HIT` (sanctions > 0 on a Red subject), `PEP` (pep > 0), `ADVERSE_MEDIA`, `WATCHLIST`, `ASSOCIATE_HIT` (hit on a director rather than the entity), `PORTAL_REVIEW_OPEN`, `STALE`, `EXPIRED`. Client `risk_rating`: RED → PROHIBITED; PEP or AMBER → HIGH; books UNSATISFACTORY → HIGH; else LOW (individuals) / MEDIUM (corporates with foreign directors or a high-risk-country nexus) — rule table in config, overridable by Compliance with a note.

### 2.3 Financial risk assessment (MVP)

Owned by the Accountant, reviewed by the Finance Manager; independent of the compliance screening and of the portal.

- **Start.** `POST /api/clients/{id}/financial-risk {period_from, period_to, placement_amount_ref, currency}` → `financial_risk_assessments{status: DRAFT}`. One DRAFT per client. Requires `financial_risk:assess`.
- **Figures.** `PUT …/financial-risk/{id}/figures {turnover, net_assets, liquid_assets, total_debt, equity, prior_year_turnover}` → server computes `placement_to_turnover`, `placement_to_liquid_assets`, `debt_to_equity`, `current_ratio`, `turnover_trend`; thresholds come from the **Risk Appetite Register** (§13 — `FIN_PLACEMENT_TO_TURNOVER_MAX`, `FIN_PLACEMENT_TO_LIQUID_MAX`, `FIN_DEBT_TO_EQUITY_MAX`, `FIN_CURRENT_RATIO_MIN`), not from code, so Finance can retune them without a release; each assessment stores the register version it was judged against.
- **Checklist.** `PUT …/financial-risk/{id}/checks` — ten items, each PASS / FAIL / NA with note and evidence (`POST …/evidence`, owner `BOOKS`): ★1 audited financial statements for the last two financial years; ★2 auditor ICPAK-registered (name, practising certificate no.); ★3 KRA Tax Compliance Certificate valid at period end; ★4 bank statements for the funding account covering six months; ★5 source of funds consistent with turnover (auto from ratios); 6 board resolution authorising the placement (corporate); 7 related-party transactions disclosed; 8 going-concern / negative-equity check (auto from figures); 9 unexplained large credits listed and explained; 10 ownership consistent with CR12. ★ = critical.
- **Result and rating.** Any ★FAIL → UNSATISFACTORY → `financial_risk_rating` HIGH; ≤ 2 non-critical FAIL → QUALIFIED → MEDIUM; otherwise SATISFACTORY → LOW. The result recomputes on every save and is shown live.
- **Submit / review.** `POST …/submit` (Accountant) → SUBMITTED, form locked; `POST …/review {decision: APPROVE|REJECT, note}` by `financial_risk:review` (Finance Manager, ≠ preparer) → REVIEWED (QUALIFIED requires an acceptance note) or REJECTED (back to DRAFT with the note). Only a REVIEWED assessment sets the client's `financial_risk_rating`.
- **Validity.** `valid_until = reviewed_at + 365 days`; the sweep raises `FINANCIAL_RISK_EXPIRING/EXPIRED`; a new portfolio whose placement exceeds `placement_amount_ref` (or the sum of ACTIVE placements exceeds it) marks the assessment `exceeded = true` → eligibility "needs financial re-assessment".
- **Optional automation (Phase 3).** Bank-statement CSV/PDF import with large-credit detection (> 25 % of the monthly average) pre-filling item 9; accounting-package pulls (Xero/QuickBooks) pre-filling figures; KRA TCC validity remains a manual check (no public API).

### 2.4 Overall risk rating

`overall_risk_rating = max(compliance_risk_rating, financial_risk_rating)` on the order LOW < MEDIUM < HIGH < PROHIBITED, recomputed whenever either component changes; missing components count as UNASSESSED and show as such (not as LOW). Overrides are per component, by the component's owner, with a justification, audited, and expire with the underlying assessment.

### 2.5 Phase 3 — Zigram API

Appendix A holds the endpoint map, authentication (`tokenV2`), payloads, retries, webhook and reconciliation design. Switching provider is `SCREENING_PROVIDER=ZIGRAM_API`; the API writes the same fields the officer types today (`portal_case_id` ← `Case_Outcome.CaseId`, `case_status` ← `Status`, `case_score` ← `Score`, `composite_application_status`, per-subject rows from `CaseAssociation[]`, hit counts from `HitsFound`, the PDF from `DownloadPdfFile`), the record gains `raw_response_enc`, the findings form becomes read-only, and the webhook replaces "Refresh from portal".

---

## 3. Data model

Types are Postgres/GORM. `uuid` = `char(36)`. New tables carry `created_at`, `updated_at`.

**Client — `client_profiles` (exists).** `client_id` PK · `client_type` INDIVIDUAL/CORPORATE/PENSION · `onboarding_source` NEW/HARD_COPY · `legacy_file_reference` · `onboarding_status` · KYC, declaration, terms columns. **Extend:** `compliance_risk_rating` UNASSESSED/LOW/MEDIUM/HIGH/PROHIBITED · `compliance_risk_override_reason` text · `compliance_risk_set_by` int64 · `compliance_risk_at` timestamptz · `financial_risk_rating` UNASSESSED/LOW/MEDIUM/HIGH · `financial_risk_override_reason` text · `financial_risk_set_by` int64 · `financial_risk_at` timestamptz · `overall_risk_rating` (derived, stored for sorting) · `last_screening_id` uuid · `last_financial_risk_id` uuid · `screening_consent_at` timestamptz.

**Company — `client_corporate_details` (exists).** Registered name, registration number (unique, nullable), KRA PIN, incorporation date/place, addresses, primary contact, nature of business, source of funds. **Extend:** `screening_ref` varchar(12) unique · `directors_changed_at` timestamptz (drives staleness).

**Director — `corporate_beneficial_owners` (exists).** Name, nationality, KRA PIN, ID/passport, address, `ownership_percentage` decimal(5,2). **Extend:** `screening_ref` varchar(12) unique · `date_of_birth` date · `is_pep` bool · `last_screening_subject_id` uuid.

**KYCRecord.** `kyc_document_checklists` (exists: `checklist_id`, `client_id`, `document_type`, `description`, `document_id`, `expires_at`, `is_verified`, `verified_by/at`) plus the computed assessment (`AssessKyc`: `score`, `status`, `requirements[]`). **New `kyc_exceptions`:** `id` uuid PK · `client_id` FK idx · `kind` KYC_OVERRIDE (new clients only) · `kyc_score_at_request` decimal(5,1) · `justification` text · `requested_by` int64 · `requested_at` · `status` PENDING/APPROVED/REJECTED/EXPIRED · `approved_by` · `approved_at` · `acknowledged_by` · `expires_at` date · `risk_accepted` bool · `rejection_reason`. Index `(client_id, status)`. **New `client_consents`:** `client_id` · `kind` DATA_PROCESSING/SCREENING/TERMS · `granted_at` · `captured_by` · `evidence_document_id` · `terms_version`.

**ScreeningRecord — `screening_records` (new).** `id` uuid PK · `client_id` FK idx · `provider` PORTAL/ZIGRAM_API · `status` IN_PROGRESS/COMPLETED/FAILED · `portal_project_id` int · `portal_case_id` varchar(40) unique · `portal_entity_id` varchar(40) · `screened_on` date · `outcome` GREEN/AMBER/RED/GREY (from `case_status`) · `score` smallint (from `case_score`) · `provider_review_state` NEEDS_REVIEW/OPEN/CLOSED (from `composite_application_status`) · `summary` text · `flags` text[] · `hits_sanctions`, `hits_pep`, `hits_adverse_media`, `hits_watchlist` int (sums over subjects) · `report_document_id` uuid → `documents` (the portal PDF) · `stale` bool · `recorded_by` int64 · `started_at` · `completed_at` · `valid_until` date · `decision` CLEARED/ESCALATED/DECLINED · `decided_by` · `decided_at` · `decision_note` · `superseded_by_id` uuid · *(Phase 3)* `raw_response_enc` bytea, `monitoring_enabled`, `attempts`, `last_error`. Indexes `(client_id, completed_at desc)`, `(outcome)`, `(valid_until) where decision = 'CLEARED'`.
**`screening_subjects` (new)** — `id` · `screening_record_id` FK · `subject_type` CLIENT/DIRECTOR · `owner_id` (nullable FK) · `display_name` · `portal_entity_id` varchar(40) · `outcome` · `score` · `hits_sanctions`, `hits_pep`, `hits_adverse_media`, `hits_watchlist` int · `note` text (encrypted at rest — it names third parties) · *(Phase 3)* `provider_uid`.
**`screening_evidence` (new)** — `id` · `screening_record_id` · `document_id` → `documents` (owner `SCREENING`) · `kind` REPORT/SCREENSHOT · `label` · `uploaded_by`.
**FinancialRiskAssessment — `financial_risk_assessments` (new, MVP)** — `id` · `client_id` FK idx · `period_from`, `period_to` date · `placement_amount_ref` decimal(15,2) · `currency` char(3) · `figures` jsonb (turnover, prior_year_turnover, net_assets, liquid_assets, total_debt, equity) · `computed` jsonb (ratios, auto-marks) · `checks` jsonb (10 items: key, status PASS/FAIL/NA, note, evidence_document_id, auto bool) · `result` SATISFACTORY/QUALIFIED/UNSATISFACTORY · `rating` LOW/MEDIUM/HIGH · `status` DRAFT/SUBMITTED/REVIEWED/REJECTED · `prepared_by` · `submitted_at` · `reviewed_by` · `reviewed_at` · `review_note` · `valid_until` date · `exceeded` bool · `superseded_by_id`. Indexes `(client_id, reviewed_at desc)`, `(valid_until) where status = 'REVIEWED'`.

**IPSDocument — `ips_documents` (new; `ips_mandates` kept read-only, deprecated).** `id` uuid PK · `scope` FIRM/PORTFOLIO · `portfolio_id` nullable FK · `title` varchar(255) · `version` int · `status` DRAFT/PUBLISHED/SUPERSEDED/ARCHIVED · `document_id` uuid → `documents` (original PDF/DOCX) · `preview_document_id` uuid (PDF rendering for DOCX) · `sha256` · `effective_from` date · `change_summary` text · `uploaded_by` · `published_by` · `published_at` · `supersedes_id` uuid. Unique partial index: one PUBLISHED per `(scope, coalesce(portfolio_id,''))`; unique `(scope, coalesce(portfolio_id,''), title, version)`.
**`ips_allocation_rules` (new)** — `id` · `ips_document_id` FK · `asset_class_id` FK · `min_allocation_pct`, `max_allocation_pct`, `strategic_target_pct` decimal(5,2). Unique `(ips_document_id, asset_class_id)`.

**AssetClass — `asset_classes` (new).** `id` uuid PK · `code` varchar(20) unique (`SUKUK`, `WAKALA_FD`, `PROPERTY`, `EQUITY`, `CASH`) · `name` · `description` · `shariah_note` · `min_allocation_pct`, `max_allocation_pct`, `strategic_target_pct` decimal(5,2) · `is_cash_like` bool (residual class for partial allocations) · `active` bool · `sort_order` int · `created_by`. Check `0 ≤ min ≤ target ≤ max ≤ 100`.

**Portfolio — `portfolios` (extend).** Existing `id`, `client_id`, `manager_id`, `name`, `mandate_type`, `custodian_id`, `custodian`, `aum`, `cash_balance`, `created_at`; **add:** `placement_amount` decimal(15,2) · `currency` char(3) default 'KES' · `fx_rate_at_creation` decimal(12,6) · `status` DRAFT/PENDING_ACTIVATION/ACTIVE/SUSPENDED_REVIEW/KYC_LAPSED/CLOSED · `is_legacy` bool · `legacy_reference` varchar(100) · `ips_document_id` uuid (nullable for legacy) · `kyc_score_at_creation` decimal(5,1) · `kyc_exception_id` uuid · `screening_record_id` uuid (compliance snapshot) · `financial_risk_id` uuid (financial snapshot) · `compliance_risk_at_creation` · `financial_risk_at_creation` · `overall_risk_at_creation` · `inception_date` date · `activated_by`, `activated_at` · `current_allocation_version` int · `created_by`. Indexes `(client_id)`, `(status)`, `(is_legacy)`, trigram on `name`.
**`portfolio_assignments` (new)** — `portfolio_id` · `user_id` · `role` MANAGER/ALLOCATED_USER/VIEWER · `assigned_by` · `assigned_at`; PK `(portfolio_id, user_id)`.

**Allocation — `portfolio_allocation_versions` (new)** — `id` · `portfolio_id` FK · `version` int · `status` DRAFT/ACTIVE/SUPERSEDED · `total_pct` decimal(5,2) · `is_partial` bool · `justification` text · `approved_by` (FM, partial only) · `warnings` jsonb (legacy captures) · `created_by` · `created_at` · `effective_from`. Unique `(portfolio_id, version)`.
**`portfolio_allocations` (new)** — `id` · `allocation_version_id` FK · `asset_class_id` FK · `target_pct` decimal(5,2) · `amount` decimal(15,2) (= placement × pct/100) · `rule_min`, `rule_max`, `rule_target` (the rule at the time). Unique `(allocation_version_id, asset_class_id)`.

**User — `users` (exists).** `id` int64 · `name` · `email` unique · `role_id` · `provider` · `suspended_at`.
**Role / Permission — `roles`, `permissions`, `role_permissions` (exists).** Seeded from `RolePermissions`; new roles and permissions in §5.
**AuditLog — `audit_logs` (exists, extend).** `id` · `module` · `action` · `reference` · `detail` · `actor_id` · `created_at`; **add** `before jsonb`, `after jsonb`, `ip` inet, `prev_hash` char(64), `hash` char(64) (chain over `id|actor|action|before|after|created_at|prev_hash`). DB grants: `REVOKE UPDATE, DELETE ON audit_logs FROM app_role`; nightly chain verification; monthly WORM export; retention 7 years.

**Document store (exists).** `documents.owner_type` gains `SCREENING`, `IPS`, `BOOKS`.

---

## 4. UI / UX wireframes

Conventions from the current UI: `PageHeader`, `Card`/`KpiCard`, `DataTable` with clickable rows, `Pill` tones, `FileDropZone`, 680 px modals. The KYC % pill (`KycCell`) appears wherever a client is named.

1. **KYC dashboard (`/kyc`, exists → extend).** KPI row: files complete / incomplete / expired docs / open alerts **+ "Compliance risk outstanding"** and **"Financial risk outstanding"**. Table gains *Compliance risk* (outcome pill + valid-until, or "Stale"/"None"), *Financial risk* (rating pill + valid-until, or "None"/"Exceeded") and *Overall*. Filters: status, source, either assessment state. Row → client page.
2. **Risk screening dashboard (`/screening`, new).** Two tabs, one per risk type, each visible to its owner (Compliance sees both, read-only on financial; Accountant/Finance Manager likewise on compliance):
   - **Compliance risk** (Risk & Compliance Officer) — KPIs: to screen (new clients), legacy queue, needs decision (AMBER/GREY), RED, portal review pending, expiring ≤ 30 days. Sub-tabs *Queue* / *In progress* / *Needs decision* / *Expiring* / *All*; **Start screening** / **Open**.
   - **Financial risk** (Accountant, Finance Manager) — KPIs: to assess (new corporate/pension clients and individuals above the threshold), drafts, awaiting review, rejected, exceeded (placement above assessed capacity), expiring ≤ 60 days. Sub-tabs *Queue* / *Drafts* / *Awaiting review* / *All*; **Start assessment** / **Open** / **Review**.
   Both queues order new clients first, then legacy clients by placement size. A client page shows the two ratings side by side with the overall.
3. **Screening details (`/screening/{id}`, new).** Header: client, outcome pill + score, provider badge (Portal / API), portal case ID (copyable) with **Open in portal**, recorded by, screened on, valid until, Stale banner if directors changed. Left: **Subject sheet** — what to key into the portal (name, type, country, ID/registration number, DOB/incorporation, per director) with a copy button per row. Centre, **Portal outcome form** (editable while IN_PROGRESS; portal fields stay editable afterwards): project, case ID, screened on, case status (Red/Amber/Green/Grey), case score 0–10, composite application status; one card per subject with portal entity ID, status, score, four hit counters (sanctions, PEP, adverse media, watchlist) and a note; summary. **Evidence**: drop zone for the portal PDF (required, kind REPORT) and screenshots. Footer **Complete screening**. Right rail after completion: **Decision** (CLEARED / ESCALATED / DECLINED + note; CLEARED disabled while the portal review is still *Need Review*), **Re-screen**, **Timeline** (runs, portal refreshes, decisions, alerts). RED → red banner "Portfolio activation blocked — no override".
4. **Financial risk assessment (`/clients/{id}/financial-risk/{id}`, new; Accountant / Finance Manager).** Header: client, result pill + rating, period, placement reference, prepared by, reviewed by, valid until, "Exceeded" banner when a placement outgrew the assessment. Figures panel (turnover, prior-year turnover, net assets, liquid assets, debt, equity → live ratios with the threshold beside each: placement/turnover ≤ 0.30, placement/liquid assets ≤ 0.50, debt/equity ≤ 2.0, current ratio ≥ 1.0, turnover trend). Ten checklist rows (★ critical, "auto" badge on the ratio-driven ones): PASS/FAIL/N/A, note, evidence drop zone. Live result banner with the reasons. **Save draft** / **Submit for review** (Accountant); **Approve** (QUALIFIED asks for an acceptance note) / **Reject** with note (Finance Manager, different account). Right rail: history of assessments for the client.
5. **IPS management (`/ips`, exists → rebuild).** Tabs *Firm policy* / *Portfolio-specific*. Table: title, version, status, effective from, published by/at, rules summary. Drawer: **Preview** (PDF iframe via the inline preview route; DOCX → converted PDF in Phase 3, "Download to view" until then), *Allocation rules* grid (editable while DRAFT), *Version history*, **Publish** (needs `ips:publish`, effective date, change summary; confirms supersession). **Upload new version** → drop zone (PDF/DOC/DOCX ≤ 20 MB), rules copied from the current published version.
6. **Asset class management (`/asset-classes`, new; Finance Manager/Admin).** Inline-editable table: code, name, min %, target %, max %, cash-like, active. Footer feasibility bar Σmin ≤ 100 / Σtarget = 100 (amber if not) / Σmax ≥ 100; Save disabled naming the violated rule; deactivate lists dependent portfolios.
7. **Portfolio creation wizard (`/portfolios/new`, new; Portfolio Manager / Onboarding Clerk for legacy).**
   - *Step 1 Client* — search/select; **Eligibility panel** with three rows: *KYC* (% + outstanding), *Compliance risk* (outcome, decision, valid until, rating), *Financial risk* (result, rating, valid until, assessed capacity vs this placement), plus overall rating and source. States: ✅ Eligible · ⚠ Needs override (new client < 98 %: **Request KYC override** → justification + "I accept the residual risk" → approval request) · ⚠ Needs compliance screening / decision · ⚠ Needs financial assessment / review (or "placement exceeds assessed capacity — re-assess") · ⛔ Blocked (RED, PROHIBITED, financial HIGH, client not ACTIVE) · 🗂 **Historical client** (blue panel "No KYC precondition — KYC 61 % informational; file is monitored"; wizard switches to legacy fields).
   - *Step 2 Details* — name, placement + currency (FX shown when ≠ KES), custodian (register), mandate type, IPS (published firm IPS preselected; optional for legacy), assigned users; legacy adds inception date + legacy reference.
   - *Step 3 Allocation* — one row per active class: name, range rail (min–max shaded, target tick), % input, amount; **live pie** + total bar (green at 100.00 %); **Suggest** (Phase 3); violations inline (block) — for legacy captures shown as amber warnings (allowed); *Partial* toggle → justification → FM approval.
   - *Step 4 Review* — summary + eligibility snapshot; **Create portfolio** (ACTIVE if eligible, else PENDING_ACTIVATION with the reason) / **Capture legacy portfolio** (ACTIVE, Legacy badge).
   - *Bulk legacy import* (`/portfolios/import`, Phase 2) — CSV template (client legacy reference or KRA PIN, portfolio name, placement, currency, inception date, custodian, one column per asset class code); dry-run with per-row errors/warnings; commit creates ACTIVE legacy portfolios with one audit row each.
8. **Portfolio views (`/portfolios`, exists → rebuild).** Toolbar: search (client or portfolio), filters (status, client type, asset class, manager, legacy), **Cards / List** switch. *Card*: client + KYC pill, portfolio name, placement, two-part risk pill (compliance | financial → overall on hover), last screening date + outcome dot, embedded pie, status pill, Legacy pill, assignee initials. *List*: sortable client, portfolio, AUM/placement, KYC %, compliance risk, financial risk, overall, status, last updated. *Detail* (`/portfolios/{id}`): KPIs + tabs **Overview** (snapshot of both assessments at activation, assignments, custodian, IPS), **Allocation** (pie + table with rule ranges, "New allocation version", history), **IPS** (in-force preview, "Re-align to v4"), **Risk** (latest compliance screening with evidence and decision; latest financial assessment with result and reviewer; links to both), **History** (audit), **Statements** (existing downloads).

---

## 5. RBAC matrix

New permissions (append to `AllPermissions`): `compliance_risk:read`, `compliance_risk:screen`, `compliance_risk:decide`, `financial_risk:read`, `financial_risk:assess`, `financial_risk:review`, `kyc:exception_request`, `kyc:exception_approve`, `ips:read`, `ips:write`, `ips:publish`, `asset_classes:write`, `risk_appetite:read`, `risk_appetite:write`, `risk_appetite:publish`, `funds:read`, `funds:write`, `funds:assign_clients`, `funds:holdings_write`, `portfolios:activate`, `portfolios:allocate`, `portfolios:assign`, `portfolios:partial_approve`, `portfolios:legacy_import`. Existing: `clients:read/write/verify_kyc`, `portfolios:read/write`, `reports:generate`, `audit:read`, `admin:*`.

| Feature | Admin | CEO | Finance Mgr | Risk & Compliance (`RISK`) | Accountant (`ACCOUNT`) | Portfolio Mgr | Allocated User | Onboarding Clerk |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| Onboarding form (CRU) | CRUD | R | CRU | R | CRU | R | — | CRU |
| KYC documents upload / verify | CRUD / ✓ | R | CRU | R / ✓ | CRU / ✓ | R | — | CRU |
| KYC approval (ACTIVE) | A | A | A | A | — | — | — | — |
| KYC override — request (new clients) | ✓ | — | ✓ | — | — | ✓ | — | ✓ |
| KYC override — approve | A | A (ack) | A (ack) | **A** | — | — | — | — |
| Legacy client + portfolio capture / bulk import | ✓ | — | ✓ | — | — | ✓ | — | **✓** |
| Compliance risk — start & record screening (`compliance_risk:screen`) | ✓ | — | — | **✓** | — | — | — | — |
| Compliance risk — read | R | R | R | R | R | R (own clients) | — | R |
| Compliance risk — decide (`compliance_risk:decide`) | A | — | — | **A** | — | — | — | — |
| Compliance risk — override rating | ✓ | — | — | **✓** | — | — | — | — |
| Financial risk — prepare/submit (`financial_risk:assess`) | ✓ | — | — | — | **✓** | — | — | — |
| Financial risk — review (`financial_risk:review`) | A | A | **A** | R | — | — | — | — |
| Financial risk — read | R | R | R | R | R | R (own clients) | — | R |
| Financial risk — override rating | ✓ | — | **✓** | — | — | — | — | — |
| Asset classes (`asset_classes:write`) | CRUD | R | CRUD | R | R | R | — | — |
| Risk appetite limits — edit draft (`risk_appetite:write`) | **✓** | **✓** | **✓** | R | R | R | — | — |
| Risk appetite version — publish (`risk_appetite:publish`) | **A** | **A** | **A** | R | — | — | — | — |
| Funds — create / edit (`funds:write`) | CRUD | R | CRUD | R | R | ✓ (own funds) | — | — |
| Funds — assign clients (`funds:assign_clients`) | ✓ | — | ✓ | — | — | ✓ (own funds) | — | ✓ (capture only) |
| Funds — permitted asset classes | ✓ | — | ✓ | R | R | R | — | — |
| Funds — holdings capture / valuation (`funds:holdings_write`) | ✓ | — | ✓ | R | **✓** | ✓ (own funds) | — | ✓ (import only) |
| Funds — read, holdings report | R | R | R | R | R | R (own/assigned) | R (assigned) | R |
| IPS — upload draft (`ips:write`) | ✓ | ✓ | ✓ | R | R | ✓ | — | — |
| IPS — publish (`ips:publish`) | **A** | **A** | **A** | — | — | — | — | — |
| IPS — read/preview | R | R | R | R | R | R | R (assigned) | R |
| Portfolio — create (`portfolios:write`) | ✓ | — | ✓ | — | — | **✓** | — | legacy only |
| Portfolio — activate (`portfolios:activate`) | A | A | **A** | — | — | — | — | — |
| Allocation — new version (`portfolios:allocate`) | ✓ | — | ✓ | — | — | **✓** | — | — |
| Partial allocation — approve | A | A | **A** | — | — | — | — | — |
| Portfolio — assign users | ✓ | — | ✓ | — | — | ✓ (own) | — | — |
| Portfolio — cards/list/detail | R all | R all | R all | R all | R all | R own/assigned | **R assigned only** | — |
| Statements download | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ (own) | ✓ (assigned) | — |
| Audit log | R | R | R | R | R | — | — | — |
| Dashboards | R | R | Finance | Compliance | Finance | — | — | — |

Segregation of duties on identity (as for orders today): override requester ≠ approver; financial-risk preparer ≠ reviewer; IPS uploader ≠ publisher (Admin excepted); compliance recorder ≠ decider when `SCREENING_FOUR_EYES`; portfolio creator activates only with `portfolios:activate` and not being the requester of the client's open override. The two risk owners never rate each other's risk: Compliance cannot set the financial rating, Finance cannot set the compliance rating.

---

## 6. Prioritised user stories

1. **Record a portal screening (MVP).** *As a Risk & Compliance Officer I run the case in the PreScreening.io portal and record its outcome against the client.* AC: Start creates the record and subjects and shows the subject sheet; the form takes portal case ID (format-checked, unique), case status/score, composite status, per-subject status/score/hit counts/note; the portal PDF is required to Complete; Complete sets `valid_until` = screened_on + 90 days; GREEN auto-CLEARED; AMBER/GREY cannot be CLEARED while the portal review is *Need Review*; audit "Screening recorded" with subjects and outcome.
2. **Decide on a screening (MVP).** AC: AMBER/GREY require CLEARED/ESCALATED/DECLINED + note; RED cannot be CLEARED; decision/actor/time visible on client and portfolio; audit before/after; four-eyes enforced when configured.
3. **Gate portfolio activation on KYC ≥ 98 %, a cleared compliance screening and a reviewed financial assessment (MVP).** AC: three-row eligibility panel in step 1; `POST /api/portfolios` for a non-eligible NEW client without an approved override → 400 `KYC_BELOW_THRESHOLD` (message names the outstanding items), `COMPLIANCE_SCREENING_REQUIRED`, `COMPLIANCE_BLOCKED`, `FINANCIAL_ASSESSMENT_REQUIRED` or `FINANCIAL_BLOCKED`; eligible → ACTIVE with `kyc_score_at_creation`, `screening_record_id`, `financial_risk_id` and the three ratings at creation.
4. **Onboard a historical client and their portfolios without KYC (MVP).** AC: `HARD_COPY` client approved without the 98 % gate (existing); `POST /api/portfolios` for that client skips eligibility rules 2–5, creates ACTIVE with `is_legacy`, `inception_date`, `legacy_reference`; allocation stored as captured with range/total breaches as `warnings` (never `violations`); IPS may be null; Legacy badge and informational KYC % on cards/list/detail; screening queued for Compliance; audit "Legacy portfolio captured".
5. **Asset classes with ranges (MVP).** AC: `0 ≤ min ≤ target ≤ max ≤ 100`; refuse Σmin > 100 or Σmax < 100; warn Σtarget ≠ 100; refuse deactivating a class in use.
6. **Upload, preview and publish an IPS (MVP PDF; DOCX preview Phase 3).** AC: PDF/DOC/DOCX ≤ 20 MB; inline PDF preview; version per title/scope; publish needs `ips:publish`, effective date and change summary; previous → SUPERSEDED; one PUBLISHED per scope; audited.
7. **Allocate within IPS ranges (MVP).** AC: per-row range check (red rail, Save disabled); Σ = 100.00 ± 0.01; pie updates per keystroke; API returns per-line violations; amounts = placement × pct; legacy captures return warnings instead.
8. **Portfolio cards, list and detail (MVP).** AC: cards show client + KYC pill, name, placement, rating, last screening, pie, status, Legacy; list sortable on every column; search matches client and portfolio; Allocated Users see only assigned portfolios (server-filtered, 404 on others).
9. **KYC override for a new client (MVP).** AC: justification ≥ 20 chars + risk-acceptance checkbox; approval by a different user with `kyc:exception_approve`; CEO/FM acknowledgement before activation; 90-day expiry; badge until the file reaches 98 %; refused with `NOT_APPLICABLE` for a hard-copy client.
10. **Assess financial risk from the books of accounts (MVP).** *As an Accountant I assess a client's financial capacity and the legitimacy of the funds; as Finance Manager I review it.* AC: figures produce live ratios against configured thresholds; ten checklist items with evidence; result and rating recompute on save; SUBMITTED locks the form; reviewer ≠ preparer; only a REVIEWED assessment sets `financial_risk_rating`; `valid_until` +12 months; a placement above `placement_amount_ref` marks it exceeded; result feeds eligibility for new corporate/pension clients (and individuals above the threshold) when `FEATURE_FINANCIAL_GATE` is on.

11. **Edit a risk appetite threshold (MVP).** *As a Finance Manager I change a limit when the Board revises the Risk Appetite Statement.* AC: limits are listed by category with current value, unit, basis, appetite level and early-warning threshold; editing creates or updates a DRAFT version (never the published one); publishing needs `risk_appetite:publish`, an effective date, a change summary and the Board approval reference and date; the previous version becomes SUPERSEDED; every gate and monitor reads the published version from that moment; each change is audited with before/after; assessments and gate decisions record the version they used.
12. **Create a fund, assign clients and asset classes, record holdings (MVP).** *As a Finance Manager I set up the Takaful Umbrella Fund, admit client schemes to it, permit its asset classes and record its holdings.* AC: fund created with code, name, type, base currency, inception date, custodian, manager and IPS; clients assigned with units/participation and effective dates (an umbrella fund takes many, a segregated fund one); permitted asset classes carry min/target/max; holdings captured or imported per valuation date with security code, name, instrument type, asset class, region, maturity date, **profit rate %**, holding, market price, market value, book value, **accrued profit**, average cost, currency and exchange rate; the holdings report totals by class and region, shows % of market value and % by class, unsettled creations & liquidations and total assets, exactly as the TAUF report does.

Phase 2: bulk legacy import. Phase 3: Zigram API provider (Appendix A), monitoring/webhook re-rating, financial-assessment automation (statement import, accounting-package pulls), suggestion engine, DOCX conversion, portfolio-level IPS overrides, metrics dashboards, statements tab.

---

## 7. Validation and business rules

### 7.1 KYC completeness and the 98 % rule

- Boolean, equally weighted requirements: identity fields (10 for individuals; 10 + "directors listed" for corporates), bank account, risk tolerance, investment horizon, objectives, signatures (declaration, terms; + authorised signatory for corporates), documents (individual: KRA PIN certificate, ID copy; corporate: KRA PIN certificate, CR12, one ID per director). A document counts only if a copy is on file and not expired (≤ 30 days to expiry counts, flagged).
- `score = round(met / total × 100, 1)`; eligible iff `score ≥ KYC_COMPLETENESS_MIN`, a Risk Appetite Register limit (§13) whose current value is **98 %**, used by both the onboarding gate and the portfolio gate; the code constant `KYC_APPROVAL_THRESHOLD` is only the bootstrap default for a fresh install.
- **Example:** individual, 18 requirements, mobile number missing → 17/18 = **94.4 % → blocked**; corporate with 2 directors → 22 requirements, all met → **100 %**; one director ID missing → 21/22 = 95.5 % → blocked. At these counts 98 % effectively means "everything"; the headroom is for future weighted or optional items.

### 7.2 Portfolio eligibility — `CheckPortfolioEligibility(client)`, one function used by the wizard and the API

0. **Historical short-circuit.** `onboarding_source = HARD_COPY` → result `LEGACY`: the portfolio may be created and activated immediately with `is_legacy = true`; rules 2–5 are not evaluated (still computed and returned as `advisory`). Rule 1 applies (client approved; for hard-copy that needs only the Part B/C signatures). Later intervention only via §7.6 RED handling when `LEGACY_RED_SUSPENDS` is on.
1. `onboarding_status = ACTIVE`, else **blocked**.
2. KYC `score ≥ 98` **or** an APPROVED, unexpired KYC_OVERRIDE; else **needs override**.
3. **Compliance risk.** Latest screening `status = COMPLETED`, `decision = CLEARED`, `valid_until ≥ today`, `stale = false`; RED or DECLINED → **blocked, no override**; none/expired/stale → **needs compliance screening**; AMBER/GREY undecided → **needs decision**.
4. `compliance_risk_rating ≠ PROHIBITED` and `overall_risk_rating ≠ PROHIBITED`.
5. **Financial risk** — when `FEATURE_FINANCIAL_GATE` and the client is CORPORATE/PENSION, or an individual whose placement ≥ `FINANCIAL_GATE_INDIVIDUAL_MIN` (default KES 5,000,000): latest assessment `status = REVIEWED`, `valid_until ≥ today`, not `exceeded` by this placement; result SATISFACTORY, or QUALIFIED with the reviewer's acceptance note → pass; UNSATISFACTORY (rating HIGH) → **blocked** until a new assessment is reviewed; none/expired/exceeded → **needs financial assessment**.
6. A portfolio may be **created** as DRAFT/PENDING_ACTIVATION at any time; it becomes ACTIVE only when all rules pass at activation, when the snapshot columns are written. Legacy portfolios are created ACTIVE with snapshot columns filled from whatever is on file.
7. **Operator flag `RISK_GATES_DISABLED`** (default false) stands rules 2, 3's "needs" outcomes and 5 down for every client at once — the same reach as an approved KYC override, applied without one. It never touches rule 1, rule 3's RED/DECLINED block, or rule 4: an adverse finding refuses a client or a portfolio exactly as it does today. Restoring enforcement is flipping the flag back off and restarting; the same switch, read the same way, stands down `enforceOnboardingGate` (§7.3) for client approval.

### 7.3 KYC override (new clients only)

- `POST /api/clients/{id}/kyc-exceptions {justification, risk_accepted: true}`; 400 `NOT_APPLICABLE` for HARD_COPY; one PENDING per client.
- `POST /api/kyc-exceptions/{id}/approve {note}` by `kyc:exception_approve` (RISK, ADMIN), then `acknowledge` by CEO or FINANCE MANAGER before activation; requester ≠ approver.
- `expires_at = approved_at + 90 days`; nightly expiry; badge persists until the file reaches 98 %.

### 7.3a Legacy portfolios

- `POST /api/portfolios` for a HARD_COPY client (server derives `is_legacy`; a caller cannot set it on a NEW client) requires `inception_date` (≤ today), accepts `legacy_reference`; `ips_document_id` optional; allocation validated for shape only (known active classes, no duplicates, 0–100, Σ ≤ 100) — range and total breaches returned as `warnings[]`, shown on card/detail, never blocking.
- Bulk `POST /api/portfolios/import` (multipart CSV, `dry_run`) → `{row, status: CREATED|ERROR|WARNING, messages[]}`; clients matched by `legacy_file_reference`, then KRA PIN; unmatched rows are errors, never auto-created clients.
- A *new* allocation version on a legacy portfolio is validated in full (ranges and 100 %) — from then on the firm is choosing the allocation.

### 7.4 Asset classes and allocation

- Class: `0 ≤ min ≤ target ≤ max ≤ 100` (2 dp); catalogue Σmin ≤ 100 ≤ Σmax (block), Σtarget = 100 (warn). IPS rules override per class and must be feasible; rules on PUBLISHED versions are immutable.
- Allocation version: one line per active class (duplicate → 400 `DUPLICATE_ASSET_CLASS`); each `min ≤ pct ≤ max` (block); Σ = 100.00 ± 0.01 (block) unless `is_partial` with justification ≥ 20 chars — remainder booked to the `is_cash_like` class within *its* range, version DRAFT until `portfolios:partial_approve`; `|pct − target| > 5` → warning only; amounts recomputed on placement change; `If-Match: version` → 409 on conflict.
- **Suggestion engine** (`POST /api/portfolios/{id}/allocations/suggest`, Phase 3, specified now): start from targets, clip to `[min,max]`, residual `r = 100 − Σ`; `r > 0` → distribute ∝ headroom `(max − x)`, `r < 0` → ∝ `(x − min)`; ≤ 10 iterations; round 2 dp with the remainder on the largest line; `INFEASIBLE` if capacity is exhausted. Deterministic, unit-tested.

### 7.5 IPS

- `.pdf/.doc/.docx`, ≤ 20 MB (document store cap; nginx at 25 MB), sniffed; original + SHA-256 stored; DOCX → PDF (LibreOffice headless) for preview in Phase 3, "Download to view" until then; original always downloadable.
- Version = max + 1 per scope/title, created DRAFT; publish needs `effective_from` (≥ today − 30 days) and `change_summary`; exactly one PUBLISHED per scope key; superseding never edits portfolios — they keep their version and get a "re-align" prompt that re-validates the allocation (breaches become warnings on the portfolio, not blocks).

### 7.6 Screening

- Start requires `screening_consent_at` (400 `CONSENT_MISSING`); one IN_PROGRESS run per client (409 `SCREENING_IN_PROGRESS`); Complete requires a well-formed, unique portal case ID (409 `CASE_ALREADY_RECORDED` otherwise), a case status, a status per subject and the portal PDF (400 `REPORT_REQUIRED`); a completed run supersedes the previous (history kept).
- Director added/removed/renamed → latest record `stale = true` → eligibility treats it as missing; the client page shows "Re-screen required".
- Decisions: GREEN auto-CLEARED; AMBER/GREY need a decision and cannot be CLEARED while `provider_review_state = NEEDS_REVIEW`; RED only DECLINED or ESCALATED. Validity 90 days from `screened_on`; `SCREENING_EXPIRING` alert at 30 days; on expiry, new-client portfolios go SUSPENDED_REVIEW when `SCREENING_EXPIRY_SUSPENDS`.
- Portal refresh: after completion the portal fields may be updated from the portal (later review, monitoring hit); each update is audited; a change to Red applies the RED handling below.
- Legacy clients: screening is queued as Compliance work after capture and is never a precondition. AMBER/GREY sit in the queue. RED with `LEGACY_RED_SUSPENDS=true` suspends the client's portfolios for review and blocks new orders exactly as for a new client; `false` → alert only.
- RED on any client → `risk_rating = PROHIBITED`, ACTIVE portfolios → SUSPENDED_REVIEW, new orders blocked, alert to account officer + Compliance; reactivation only after a later non-RED run is CLEARED.

### 7.6a Financial risk

- Start requires `financial_risk:assess`; one DRAFT per client; figures must be non-negative and `period_to ≤ today`; `placement_amount_ref > 0`.
- Auto-marked items (5, 8 and the capacity ratios) follow the configured thresholds and cannot be overridden to PASS by the preparer — only the reviewer may accept a QUALIFIED result with a note.
- Submit requires every item answered (PASS/FAIL/NA) and evidence on every ★ item marked PASS; reviewer ≠ preparer; REJECTED returns to DRAFT keeping figures, checks and evidence.
- A REVIEWED assessment sets `financial_risk_rating` and `valid_until` (+365 days); a later one supersedes it. `exceeded` is set when a new or amended placement takes the client's ACTIVE placements above `placement_amount_ref`; the sweep raises `FINANCIAL_RISK_EXPIRING` (60 days), `FINANCIAL_RISK_EXPIRED` and `FINANCIAL_RISK_EXCEEDED`.
- Legacy clients: assessment queued as Finance work, never a precondition; an UNSATISFACTORY result on a legacy client raises an alert and sets the rating but does not suspend (there is no sanctions obligation behind it).

### 7.7 Edge cases (behaviour defined)

1. **Officer completes a screening without the portal PDF, or with a case ID already recorded** → 400 `REPORT_REQUIRED` / 409 `CASE_ALREADY_RECORDED` (naming the other client's record — usually a typo); the record stays IN_PROGRESS; nothing changes on the client until completed.
2. **Screening expires while a portfolio is ACTIVE** (new client) → alert at 30 days; at expiry SUSPENDED_REVIEW if `SCREENING_EXPIRY_SUSPENDS`, else alert only; a re-screen that is CLEARED reactivates automatically.
3. **Director added after the last screening** → record `stale` (the portal case did not cover them); eligibility "needs screening"; existing ACTIVE portfolios unaffected until expiry; card shows "Re-screen required". The officer may add the director as an association to the same portal case and record a refresh, or run a new case.
3a. **Portal review still open at completion** → record COMPLETED with `provider_review_state = NEEDS_REVIEW`; the decision panel offers only ESCALATED/DECLINED until a refresh records *Closed*; the Compliance queue shows "Portal review pending".
4. **Overlapping / duplicate allocation lines** → 400 naming both line indexes; a class in both IPS rules and firm defaults → IPS wins.
5. **KYC drops below 98 % after creation** (ID expires) — new clients only → sweep sets `KYC_LAPSED`, alerts officer + manager, blocks new orders/allocation versions; back to ACTIVE at ≥ 98 % or an approved override. Legacy portfolios never enter KYC_LAPSED.
6. **IPS superseded with tighter ranges** → existing allocations flagged "Breaches IPS v4" (warning) on the Finance dashboard; nothing blocked retroactively.
7. **Asset class deactivated while allocated** → refused while any ACTIVE allocation references it; history keeps the row.
8. **Two officers start a screening for the same client** → second start returns 409 with the open record.
9. **Placement in a non-KES currency** → FX rate from `exchange_rates` frozen at creation; both amounts shown.
10. **Concurrent allocation edits** → `If-Match`; loser gets 409 and a reload prompt.
11. **Placement exceeds the assessed financial capacity** (new portfolio, or placement raised on an existing one) → assessment `exceeded`, eligibility "needs financial re-assessment" for the new placement; existing ACTIVE portfolios stay ACTIVE with an alert to the Finance Manager.
12. **The two ratings disagree** (compliance LOW, financial HIGH or vice versa) → overall is the worse; the gate applies each rule on its own component, so a financial HIGH blocks activation even with a clean screening, and a RED screening blocks regardless of a satisfactory financial result.
13. *(Phase 3)* **Provider timeout / rate limit / webhook race** — Appendix A.

---

## 8. Implementation roadmap

Two-week sprints. Effort: L ≈ ≤ 1 dev-sprint, M ≈ 1–2, H ≈ 2–3.

| # | Milestone | Scope | Sprint | Effort |
| --- | --- | --- | --- | --- |
| M0 | Foundations | New roles/permissions + seeding; `audit_logs` before/after + hash chain + DB grants; AES-GCM helper; document owner types; feature flags; `Provider` interface with `PortalProvider` | 1 | M |
| M1 | Compliance risk (portal-recorded screening) | `screening_records/subjects/evidence`, start (with subject sheet)/findings/complete/decision/refresh routes, portal PDF upload, case-ID uniqueness, staleness on director change, expiry alerts, compliance tab of the risk dashboard + details page, client page tab, `compliance_risk_rating` | 1–2 | M |
| M1b | Financial risk (books of accounts) | `financial_risk_assessments`, figures + computed ratios, ten-item checklist with evidence, submit/review, validity + exceeded logic, financial tab of the risk dashboard + assessment page, `financial_risk_rating`, overall rating | 2–3 | M |
| M2 | KYC gating + override + legacy capture | `CheckPortfolioEligibility` (KYC, compliance, financial, HARD_COPY short-circuit), `kyc_exceptions` + approval/acknowledge routes and UI, legacy portfolio capture (`is_legacy`, warnings-only validation), three-row eligibility panel, KYC dashboard columns | 3 | M |
| M2b | Risk Appetite Register | `risk_appetite_versions/limits`, seeding from the current Risk Appetite Statement, edit + publish (Board approval reference) UI, limit resolver used by the KYC gate, financial thresholds and screening validity; audit of every change | 3 | M |
| M3 | Asset classes + IPS (PDF) | `asset_classes` CRUD + feasibility; `ips_documents` + rules; upload/preview/publish/version UI; migration from `ips_mandates` | 3–4 | M |
| M4a | Funds | `funds`, `fund_clients`, `fund_asset_classes`, `fund_holdings` + valuations; fund register, fund detail (participants, asset classes, holdings), holdings capture and CSV import, holdings report (TAUF layout) with profit-rate terminology; portfolios optionally linked to a fund | 4–5 | H |
| M4b | Portfolio wizard + allocation + views | Extended `portfolios`, assignments, allocation versions + validation API; 4-step wizard with live pie; cards/list/detail (overview, allocation, IPS, risk, history) | 5–6 | H |
| M5 | MVP hardening & gated release | Compliance/Finance dashboards; security review (IDOR, secrets, PII in logs); UAT with Compliance, Finance and Accounts; shadow → enforce for NEW | 5 | M |
| M6 | Bulk legacy import | CSV import with dry-run; legacy screening/assessment queues worked down | 6 | M |
| M7 | Zigram API + polish | `ZigramAPIProvider` per Appendix A (token, screening, case body, PDF, monitoring), webhook endpoint + worker, daily poll, provider metrics; financial automation (statement import, accounting pulls); suggestion engine; DOCX→PDF preview; portfolio-level IPS overrides; statements tab; Prometheus; WORM export | 7–8 | H |

- **MVP = M0–M5, ~12 weeks** (6 sprints): both risk assessments with their ratings, the risk appetite register behind every threshold, compliance gating, KYC override, legacy capture, IPS (PDF) upload/preview/publish, asset classes, funds with participants and holdings, portfolio creation with validated allocation, cards/list/detail, dashboards.
- **Full rollout = +M6–M7, ~18 weeks total.**
- **Rollout gates:** Phase A (sprint 5) shadow — gating computed and displayed, not enforced. Phase B (sprint 6) enforce KYC + compliance risk for `onboarding_source = NEW`; `FEATURE_FINANCIAL_GATE` on for corporate/pension. Phase C (sprint 6–7) legacy migration — hard-copy clients and their portfolios captured (wizard, then bulk import) with no gate; both queues worked down; monitoring alerts drive the file clean-up. Phase D (sprint 7) financial gate extended to individuals above the threshold. Phase E (sprint 8) `SCREENING_PROVIDER=ZIGRAM_API` after a comparison of portal-recorded vs API-fetched outcomes on 20 known cases.

---

## 9. Test cases

| # | Type | Scenario | Expected |
| --- | --- | --- | --- |
| T1 | Positive | Corporate at 100 % KYC, compliance GREEN (cleared, valid), financial SATISFACTORY (reviewed, placement within assessed capacity), allocation 60/30/10 within ranges → create + activate | 201; ACTIVE; both snapshots and three ratings at creation set; audit rows (created, allocation v1, activated) |
| T2 | Negative | Same client with mobile number removed (94.4 %) | 400 `KYC_BELOW_THRESHOLD` naming "Mobile number"; no row |
| T3 | Positive | HARD_COPY client at 60 % KYC, no screening, allocation 70/40 (Σ110, one line over max) captured as legacy | 201; ACTIVE; `is_legacy`; `warnings` lists SUM and MAX; no `violations`; Legacy badge; screening queued; audit "Legacy portfolio captured" |
| T4 | Negative | NEW client at 60 % with PENDING override; requester approves; then override requested for a HARD_COPY client | Stays PENDING_ACTIVATION; 403 `SEGREGATION_OF_DUTIES`; 400 `NOT_APPLICABLE` |
| T5 | Negative | Allocation 70/40 (Σ110) and a class at 35 % with max 30 on a NEW client | 400 `violations: [{line:0, rule:"SUM"}, {line:1, rule:"MAX", limit:30}]`; UI Save disabled, red rail |
| T6 | Negative | Officer completes a screening without the portal PDF; then with a case ID already recorded on another client; then CLEARS an AMBER record whose portal status is *Need Review* | 400 `REPORT_REQUIRED`; 409 `CASE_ALREADY_RECORDED` naming the record; 400 `PORTAL_REVIEW_OPEN`; record unchanged |
| T7 | Negative | Screening RED completed on a NEW client with an ACTIVE portfolio; later a portal refresh moves a GREEN record to Red | Client compliance PROHIBITED, overall PROHIBITED; portfolio SUSPENDED_REVIEW; new order 400 `CLIENT_PROHIBITED`; alert; `POST /decision {CLEARED}` → 400; the refresh path produces the same state plus an audit row with before/after |
| T7b | Negative | Financial assessment UNSATISFACTORY (audited financials missing) reviewed on a NEW corporate with clean compliance; then a placement of 30 M against an assessed 20 M on a client with SATISFACTORY | 400 `FINANCIAL_BLOCKED`, overall HIGH; then 400 `FINANCIAL_ASSESSMENT_REQUIRED` with `exceeded = true` and an alert to the Finance Manager |
| T7c | Authorisation | Accountant reviews their own assessment; Compliance Officer tries to override the financial rating | 403 `SEGREGATION_OF_DUTIES`; 403 (permission `financial_risk:review` / override not granted) |
| T8 | Lifecycle | Director added to a corporate after a CLEARED screening; then the screening passes `valid_until` | `stale = true`, eligibility "needs screening", card "Re-screen required"; at expiry `SCREENING_EXPIRED` alert (+ SUSPENDED_REVIEW when configured) |
| T9 | Authorisation | Accountant publishes IPS; Finance Manager publishes; uploader = publisher; PORTFOLIO USER opens a foreign portfolio | 403; 200 with previous SUPERSEDED + audit; 403 `SEGREGATION_OF_DUTIES`; 404 |
| T10 | Security | DB inspection and audit probing | `screening_subjects.note` is ciphertext; `UPDATE audit_logs` as app role → permission denied; hash chain verifies |
| T11 | Lifecycle | ID copy expiry passes for a NEW client with an ACTIVE portfolio; same for a legacy client | New: KYC_LAPSED + alert, new copy → ACTIVE again. Legacy: alert only, portfolio stays ACTIVE |
| T12 | Concurrency | Two officers start a screening for the same client; two managers save allocation versions | 409 `SCREENING_IN_PROGRESS`; 409 on `If-Match` mismatch |
| T13 | Positive | Finance Manager changes `KYC_COMPLETENESS_MIN` from 98 to 95 in a draft, publishes it with a Board reference; a client at 96 % is then activated | Draft edit changes nothing live; on publish the gate admits the client, the portfolio records the new register version, and both the limit change and the activation are audited with before/after |
| T14 | Negative / authorisation | Accountant edits a limit; Risk Officer publishes a version; publish without a Board approval reference; a limit set outside its guard (`KYC_COMPLETENESS_MIN` = 40) | 403; 403; 400 `BOARD_APPROVAL_REQUIRED`; 400 `LIMIT_OUT_OF_GUARD` naming the floor |
| T15 | Positive | Create fund TAUF (KES), admit two client schemes, permit Cash/Fixed Deposits/Unit Trusts, import the 30-Jun-2026 holdings | Fund ACTIVE; participants sum to 100 % of units; class totals and % by class match the source report to the cent; Domestic/Global subtotals and TOTAL ASSETS reconcile; report labels read "Profit Rate %" and "Accrued Profit" |
| T16 | Negative | Holding captured in an asset class the fund does not permit; holding with a maturity date before the valuation date; participation totalling 103 % | 400 `ASSET_CLASS_NOT_PERMITTED`; 400 `MATURED_BEFORE_VALUATION`; 400 `PARTICIPATION_EXCEEDS_100` |

Appendix A lists the API-provider tests (timeout reconciliation, webhook replay, wrong secret, portal-vs-API comparison) to run when Phase 3 lands.

---

## 10. Critical flows

### 10.1 Company screening (MVP, run in the portal, recorded here)

1. Officer opens client → **Start screening** → `POST /api/clients/{id}/screenings` → record IN_PROGRESS + subjects; the details page shows the **subject sheet** (entity + directors with the identifiers to key in) and **Open in portal**; audit "Screening started".
2. In the PreScreening.io portal the officer creates the case — entity as the target, directors as associations, using the sheet — lets the checks run, works the portal's review (dismisses false matches, confirms true ones), and downloads the PDF report.
3. Back here, the officer records the portal outcome: project, case ID, screened-on date, case status and score, composite application status, per-subject status/score/hit counts and notes; uploads the PDF (and screenshots if useful).
4. **Complete** → server validates case ID (format, unique), case status, per-subject status, PDF → COMPLETED, `valid_until` = screened_on + 90 d; GREEN auto-CLEARED; AMBER/GREY → decision queue (CLEARED blocked while the portal review is open); RED → PROHIBITED handling (§7.6); audit before/after.
5. Officer (or a second officer under four-eyes) records the decision; audit.
6. Client page, register and portfolio cards show outcome, score, valid-until; eligibility reads the latest cleared, current, non-stale run.
7. Later portal changes (review closed, monitoring hit) are brought across with a refresh of the portal fields; daily sweep handles expiry, director changes mark the record stale.

*Phase 3:* steps 2–3 become the adapter call and the webhook (Appendix A); the officer keeps step 5.

### 10.2 Financial risk assessment (books of accounts) by the Accountant

1. Accountant opens the client → **Start financial assessment** (period, placement reference, currency) → DRAFT; audit "Financial assessment started".
2. Figures entered (turnover, prior-year turnover, net assets, liquid assets, debt, equity) → server computes placement/turnover, placement/liquid assets, debt/equity, current ratio, turnover trend; thresholds auto-mark items 5 and 8 and show each ratio against its limit.
3. Ten checklist items with evidence (owner `BOOKS`): ★audited financials 2 yrs, ★ICPAK auditor, ★KRA TCC valid at period end, ★6 months bank statements, ★source of funds consistent (auto), board resolution, related-party disclosure, going concern (auto), unexplained credits listed, ownership matches CR12.
4. Result and rating live: any ★FAIL → UNSATISFACTORY/HIGH; ≤ 2 non-critical FAIL → QUALIFIED/MEDIUM; else SATISFACTORY/LOW. **Submit** → SUBMITTED, locked, audit, Finance Manager notified.
5. Finance Manager (≠ preparer) **Approve** (QUALIFIED needs an acceptance note) → REVIEWED, `financial_risk_rating` and `overall_risk_rating` updated, `valid_until` +12 months; or **Reject** with note → back to DRAFT.
6. Eligibility rule 7.2.5 reads the latest REVIEWED assessment against the intended placement; the client page shows the two ratings and the overall.

### 10.3 Portfolio creation for a compliant client

1. PM → `/portfolios/new` → select client → `GET /api/clients/{id}/eligibility?placement=25000000` → `{eligible: true, kyc_score: 100, compliance: {outcome: GREEN, decision: CLEARED, valid_until: "2026-12-20", stale: false, rating: LOW}, financial: {result: SATISFACTORY, rating: LOW, valid_until: "2027-08-31", assessed_capacity: 40000000, exceeded: false}, overall_risk_rating: LOW}`.
2. Name, placement 25,000,000 KES, custodian, published firm IPS v3, manager + one allocated user.
3. Allocation: rules from `GET /api/ips/documents/{id}/rules`; 55 / 30 / 15; live validation + pie.
4. `POST /api/portfolios`:

    ```json
    {
      "client_id": "…", "name": "ABC Holdings — Balanced Sukuk",
      "placement_amount": 25000000, "currency": "KES", "custodian_id": "…",
      "ips_document_id": "…v3…", "mandate_type": "Balanced Shariah",
      "assignments": [{"user_id": 7, "role": "MANAGER"}, {"user_id": 12, "role": "ALLOCATED_USER"}],
      "allocation": {
        "lines": [
          {"asset_class_code": "SUKUK", "pct": 55.00},
          {"asset_class_code": "WAKALA_FD", "pct": 30.00},
          {"asset_class_code": "PROPERTY", "pct": 15.00}
        ],
        "is_partial": false
      },
      "activate": true
    }
    ```

5. Service, in one transaction: re-runs `CheckPortfolioEligibility` server-side with the placement → validates the allocation against IPS v3 → inserts portfolio (snapshots: KYC score, `screening_record_id`, `financial_risk_id`, three ratings), assignments, allocation v1 ACTIVE with amounts 13.75 M / 7.5 M / 3.75 M → ACTIVE, `activated_by` → audit rows with after-state.
6. 201 → card grid shows the new card (pie 55/30/15); the allocated user sees it on their next load.

**Variant — historical client:** step 1 shows the blue *Historical client* panel (KYC 61 %, informational); clerk or PM enters inception date, legacy reference, placement and the allocation as it stands (55 / 45 with Property over its max → warning); **Capture legacy portfolio** → server sees `HARD_COPY`, short-circuits eligibility, creates ACTIVE with `is_legacy`, `warnings: ["PROPERTY 45% exceeds IPS max 30%"]`, queues the client for Compliance screening, audit "Legacy portfolio captured". No approval step.

**Variant — IPS publish:** upload v4 (DRAFT, rules copied and edited) → preview → FM publishes (uploader was the PM) with effective date + summary → v3 SUPERSEDED, v4 PUBLISHED, audit; portfolios on v3 show "Re-align to v4".

---

## 11. Security & privacy requirements (cross-cutting)

- **Transport:** TLS 1.2+ at nginx; HSTS; API listens on loopback only (as today).
- **At rest:** encrypted volumes for Postgres and the document store (AES-256); application-level AES-256-GCM for `screening_subjects.note` (may name third parties) and, in Phase 3, provider raw bodies; key ids beside ciphertext; rotation supported.
- **PII minimisation:** the record keeps counts, statuses and the officer's note — not the portal's hit rows; the PDF report is the evidence of record; Phase 3 provider payloads limited per Appendix A.
- **Consent:** `client_consents` rows for DATA_PROCESSING and SCREENING captured with the Part C terms signature; screening cannot start without one.
- **Audit:** every screening start/complete/decision, override request/approval, IPS upload/publish, asset-class change, portfolio create/activate/suspend, allocation version, assignment change → `audit_logs` with actor, IP, timestamp, `before`/`after`; append-only at DB level; nightly hash-chain check; 7-year retention; monthly WORM export.
- **Access:** route permissions (`RequirePermission`) + per-object filters (assignment filter for PORTFOLIO USER; 404 on foreign objects); identity-based segregation on approvals; suspended users lose access immediately (existing).
- **Secrets & logging:** no credentials or bodies in logs; structured logs carry record ids and status codes only.

## 12. Monitoring & metrics

- `GET /api/screenings/metrics` (Prometheus `/metrics` in Phase 3): `screenings_completed_total{outcome,provider}`, `screening_decision_age_seconds`, `screenings_expiring`, `financial_assessments_total{result}`, `financial_review_age_seconds`, `financial_assessments_exceeded`, `portfolios_created_total{status,legacy}`, `kyc_gate_decisions_total{result}`, `kyc_overrides_open`, `allocation_violations_total`.
- **Compliance dashboard:** compliance-risk queue (new vs legacy), needs-decision age, RED / PROHIBITED clients, portal reviews pending, expiring screenings, overrides open/expiring, KYC pass rate (ACTIVE new clients ≥ 98 %), clients by overall rating.
- **Risk appetite dashboard (Board/Exec):** every quantitative limit with its current measured value, status (within / early warning / breach) and trend — the ones the platform can compute itself are live (KYC overdue periodic reviews ≤ 10 %, sanctions screening failures = 0, single-counterparty and top-5 concentration from fund holdings, cash & near-cash share, FX open position), the rest are entered by their owner each period; breaches raise an alert to the Risk Manager per the statement's escalation framework.
- **Finance dashboard:** financial-risk queue (to assess, awaiting review, exceeded, expiring), clients by financial rating, funds by AUM and asset-class mix vs permitted ranges, portfolios by status, AUM by asset class vs strategic targets (firm-wide pie + variance), IPS versions in force, portfolios breaching the current IPS, partial allocations awaiting approval, legacy portfolios by warning count.

---

## 13. Risk Appetite Register

The Risk Appetite Statement is Board-owned and "subject to change": reviewed annually, updated whenever regulation, strategy or the business changes, and material changes require formal Board approval. The platform therefore holds its limits as **data, not code** — editable by Admin, CEO or Finance Manager, versioned, and published with the Board approval recorded.

### 13.1 Model

**`risk_appetite_versions` (new)** — `id` uuid PK · `version` int · `status` DRAFT/PUBLISHED/SUPERSEDED · `overall_appetite` varchar(60) (e.g. "Moderate and Controlled") · `effective_from` date · `change_summary` text · `board_approval_ref` varchar(100) · `board_approved_on` date · `document_id` uuid → `documents` (the signed statement, owner `POLICY`) · `created_by` · `published_by` · `published_at` · `supersedes_id`. Exactly one PUBLISHED at a time (unique partial index).

**`risk_appetite_limits` (new)** — `id` uuid PK · `version_id` FK · `category` CREDIT/MARKET/LIQUIDITY/OPERATIONAL/COMPLIANCE/AML/IT_CYBER/REPUTATIONAL/FRAUD/STRATEGIC/CLIENT_ONBOARDING · `code` varchar(60) (stable key the code reads) · `name` varchar(160) · `appetite_level` varchar(40) ("Moderate and Controlled", "Very Low", "Zero Tolerance" …) · `kind` QUANTITATIVE/QUALITATIVE · `operator` LTE/GTE/EQ · `value` decimal(18,4) nullable · `unit` PERCENT/RATIO/CURRENCY/COUNT/HOURS/DAYS · `basis` varchar(80) ("of capital", "of total portfolio", "of gross income", "of annual profit", "of total liabilities", "of funding base") · `early_warning_value` decimal(18,4) nullable · `owner_role` varchar(40) · `monitoring_frequency` DAILY/MONTHLY/QUARTERLY/ANNUAL · `enforced` bool (the platform blocks on it) vs monitored · `guard_min`, `guard_max` decimal(18,4) (the range an editor may set without a Board minute — see 13.4) · `source_clause` varchar(40) ("4.1 Credit Risk") · `notes` text. Unique `(version_id, code)`.

**`risk_appetite_measurements` (new, monitoring)** — `id` · `limit_code` · `as_of` date · `measured_value` decimal(18,4) · `status` WITHIN/EARLY_WARNING/BREACH · `source` SYSTEM/MANUAL · `captured_by` · `note`. Index `(limit_code, as_of desc)`.

### 13.2 Seeded limits (from the current statement)

| Category | Code | Limit | Appetite level |
| --- | --- | --- | --- |
| Credit | `NPF_RATIO_MAX` | ≤ 5 % | Moderate and Controlled |
| Credit | `SINGLE_COUNTERPARTY_MAX` | ≤ 20 % of capital | — |
| Credit | `TOP5_COUNTERPARTY_MAX` | ≤ 60 % of total portfolio | — |
| Market | `FX_OPEN_POSITION_MAX` | ≤ 10 % of capital | Limited to Moderate |
| Market | `MTM_LOSS_MAX` | ≤ 5 % of capital | — |
| Market | `PROFIT_RATE_RISK_LIMIT` | within Board-approved investment limits (qualitative) | — |
| Liquidity | `LCR_MIN` | ≥ 110 % | Very Low |
| Liquidity | `CASH_NEAR_CASH_MIN` | ≥ 20 % of total liabilities | — |
| Liquidity | `TOP3_FUNDER_CONCENTRATION_MAX` | ≤ 50 % of funding base | — |
| Liquidity | `STRESS_SURVIVAL_DAYS_MIN` | ≥ 30 days | — |
| Operational | `OPERATIONAL_LOSS_MAX` | ≤ 3 % of gross income | Moderate within controlled parameters |
| Operational | `SYSTEM_DOWNTIME_MAX` | ≤ 4 hours per quarter | — |
| Operational | `AUDIT_FINDINGS_OVER_90D_MAX` | ≤ 10 % of total findings | — |
| Compliance | `REGULATORY_BREACHES_MAX` | 0 | Zero tolerance |
| Compliance | `SHARIAH_BREACHES_MAX` | 0 | Zero tolerance |
| Compliance | `FINDINGS_OVER_60D_MAX` | value to be set by the Board (blank in the statement) | — |
| AML | `ML_TF_INCIDENTS_MAX`, `REGULATORY_FINES_MAX`, `STR_FILING_DELAYS_MAX`, `SANCTIONS_SCREENING_FAILURES_MAX` | 0 each | Zero tolerance |
| AML | `KYC_OVERDUE_REVIEWS_MAX` | ≤ 10 % | Very Low |
| Fraud | `FRAUD_LOSSES_MAX` | ≤ 1 % of annual profit | Zero tolerance |
| Fraud | `OPEN_FRAUD_CASES_OVER_30D_MAX` | 0 | — |
| Fraud | `BACKGROUND_CHECKS_MIN` | 100 % before engagement | — |
| Fraud | `HIGH_RISK_ACCOUNT_REVIEW_MIN` | 100 % quarterly | — |
| Client onboarding | `KYC_COMPLETENESS_MIN` | ≥ 98 % (**enforced** — the portfolio gate) | — |
| Client onboarding | `SCREENING_VALIDITY_DAYS` | 90 days (**enforced**) | — |
| Client onboarding | `FINANCIAL_ASSESSMENT_VALIDITY_DAYS` | 365 days (**enforced**) | — |
| Client onboarding | `FIN_PLACEMENT_TO_TURNOVER_MAX` | ≤ 0.30 (**enforced** — capacity) | — |
| Client onboarding | `FIN_PLACEMENT_TO_LIQUID_MAX` | ≤ 0.50 (**enforced**) | — |
| Client onboarding | `FIN_DEBT_TO_EQUITY_MAX` | ≤ 2.0 (**enforced**) | — |
| Client onboarding | `FIN_CURRENT_RATIO_MIN` | ≥ 1.0 (**enforced**) | — |
| Client onboarding | `FINANCIAL_GATE_INDIVIDUAL_MIN` | KES 5,000,000 (**enforced** — when an individual needs an assessment) | — |

The capacity ratios, the validity periods and the individual-assessment floor are platform parameters rather than clauses of the statement; they live in the same register so one screen governs every threshold the system enforces. Qualitative appetite statements (IT/cyber, reputational, strategic) are held as `QUALITATIVE` rows so the register is the whole statement, not a subset.

### 13.3 Resolution and effect

- `LimitValue(code)` reads the PUBLISHED version, falling back to the code default only on a fresh install; results are cached for 60 seconds and invalidated on publish.
- Every gate decision, financial assessment and screening records `risk_appetite_version_id`, so a later change never rewrites the basis of a past decision.
- Publishing takes effect **forward only**: existing ACTIVE portfolios are not re-gated; the Compliance and Finance dashboards list clients who would fail the new limit so the change can be worked through deliberately.

### 13.4 Rules

- Editing changes a DRAFT (created from the published version, rules copied); the published version is immutable.
- `operator`, `unit` and `basis` are fixed per `code`; only `value`, `early_warning_value`, `appetite_level`, `monitoring_frequency` and `notes` are editable, so code that reads a limit cannot be broken by an edit.
- **Guards:** each limit carries `guard_min`/`guard_max`; a value outside them is refused with 400 `LIMIT_OUT_OF_GUARD` (e.g. `KYC_COMPLETENESS_MIN` guarded to 80–100). Guards themselves are Admin-only and audited.
- Publish requires `risk_appetite:publish` (Admin, CEO, Finance Manager), `effective_from`, a `change_summary`, and `board_approval_ref` + `board_approved_on` (400 `BOARD_APPROVAL_REQUIRED`); uploading the signed statement is optional but prompted.
- A zero-tolerance limit (`value = 0`) cannot be raised above 0 without an Admin acting and a note — those are the statement's "under no circumstances" clauses.
- Annual review: the sweep raises `RISK_APPETITE_REVIEW_DUE` 30 days before `board_approved_on` + 12 months.

### 13.5 Screen (`/risk-appetite`, new)

Header: version, status, effective from, Board approval reference and date, **Edit draft** / **Publish** / **Download statement**. Body: one collapsible card per category showing the appetite level and a table of limits — name, operator + value + unit + basis, early warning, owner, frequency, enforced badge, and (where the platform measures it) the current value with a WITHIN / EARLY WARNING / BREACH pill. Editing a value shows the guard range inline and what reads the limit ("used by: portfolio activation gate"). A version-history drawer lists previous versions with their change summaries and Board references; a diff view shows what a draft changes.

## 14. Funds

A **fund** is the investment vehicle that holds securities — the Takaful Umbrella Fund (TAUF) in the sample report. A **portfolio** remains a client's mandate and placement. The two meet in two ways: a portfolio may be *invested through* a fund (it holds units, and the fund's holdings are pooled), or hold securities directly (segregated). This mirrors the report, where one fund's holdings roll up by region and asset class regardless of which schemes participate.

### 14.1 Model

**`funds` (new)** — `id` uuid PK · `code` varchar(20) unique (`TAUF`) · `name` varchar(160) ("Takaful Umbrella Fund") · `fund_type` UMBRELLA/SEGREGATED/DISCRETIONARY · `base_currency` char(3) ("KES") · `status` DRAFT/ACTIVE/CLOSED · `inception_date` date · `custodian_id` uuid → `custodians` · `manager_id` int64 · `ips_document_id` uuid · `shariah_compliant` bool · `benchmark` varchar(120) · `created_by` · `closed_at`. Indexes `(status)`, trigram on `name`.

**`fund_clients` (new — the participation register)** — `id` · `fund_id` FK · `client_id` FK · `portfolio_id` uuid nullable (the client's mandate behind the participation) · `units` decimal(20,6) · `participation_pct` decimal(9,6) (derived, stored for reporting) · `joined_on` date · `exited_on` date nullable · `assigned_by` · `notes`. Unique `(fund_id, client_id, joined_on)`; index `(client_id)`. An UMBRELLA fund takes many rows; a SEGREGATED fund is constrained to one active row.

**`fund_asset_classes` (new — permitted classes and ranges)** — `id` · `fund_id` FK · `asset_class_id` FK · `min_allocation_pct`, `max_allocation_pct`, `strategic_target_pct` decimal(5,2) · `source` FUND/IPS (whether the range is the fund's own or inherited from its IPS version). Unique `(fund_id, asset_class_id)`.

**`fund_valuations` (new)** — `id` · `fund_id` FK · `valuation_date` date · `status` DRAFT/FINAL · `total_market_value`, `total_book_value`, `total_accrued_profit` decimal(18,2) · `unsettled_creations_liquidations` decimal(18,2) · `total_assets` decimal(18,2) · `source` MANUAL/IMPORT/CUSTODIAN · `prepared_by` · `finalised_by` · `finalised_at`. Unique `(fund_id, valuation_date)`.

**`fund_holdings` (new)** — `id` · `fund_valuation_id` FK · `fund_id` FK (denormalised for queries) · `security_code` varchar(40) ("FDPR369") · `security_name` varchar(240) ("Fixed Deposit Premier Bank @8.5% 22 Feb 2027") · `instrument_type` varchar(10) (`CA` cash, `FD` fixed deposit, `UT` unit trust, `SK` sukuk, `EQ` equity, `PR` property) · `asset_class_id` FK · `region` DOMESTIC/GLOBAL · `maturity_date` date nullable · **`profit_rate_pct` decimal(9,4)** · `holding` decimal(20,6) (nominal or units) · `market_price` decimal(18,6) · `market_value` decimal(18,2) · `book_value` decimal(18,2) · **`accrued_profit` decimal(18,2)** · `average_cost` decimal(18,6) · `currency` char(3) · `exchange_rate` decimal(12,6) · `counterparty` varchar(160) (the bank or issuer — feeds the concentration limits of §13) · `notes`. Indexes `(fund_valuation_id)`, `(fund_id, security_code)`, `(asset_class_id)`, `(counterparty)`.

**Portfolio link (extend §3).** `portfolios.fund_id` uuid nullable — the fund a portfolio is invested through; `portfolios.units` decimal(20,6) for a unitised participation.

**Terminology.** `profit_rate_pct` and `accrued_profit` are the only names used; the words "interest rate" and "accrued interest" appear nowhere in the model, API, UI or reports, and the TAUF report's columns are relabelled **Profit Rate %** and **Accrued Profit** when reproduced. This continues the convention the codebase already adopted (commit *"fix/ interest → profit"*).

### 14.2 Derived figures (all computed, never stored twice)

- `holding.market_value_base = market_value × exchange_rate` (the report shows KES for every line, with the rate alongside).
- `pct_of_market_value = market_value_base / valuation.total_market_value`.
- `pct_by_class = market_value_base / Σ(market_value_base of the same asset class within the same region)` — the report's "% of Mkt Val by Class" column, which is why Cash sums to 100 % within Domestic and again within Global.
- Class subtotals ("Total for class — Fixed Deposits"), region subtotals ("Total for Domestic", "Total for Global"), fund total, then `total_assets = total_market_value + unsettled_creations_liquidations`.
- Client share of a pooled fund = `fund_clients.units / Σ units` at the valuation date; a client statement multiplies that share by the class subtotals.

### 14.3 Rules

- A fund's `code` is unique and immutable once ACTIVE; a fund cannot be CLOSED while any participation is open or any portfolio points at it.
- A holding's `asset_class_id` must be permitted on the fund (400 `ASSET_CLASS_NOT_PERMITTED`), its `currency` must have an FX rate on the valuation date (400 `FX_RATE_MISSING`), and a `maturity_date` earlier than the valuation date is refused (400 `MATURED_BEFORE_VALUATION`).
- `profit_rate_pct` is required for `FD` and `SK` instruments, optional for `CA`, absent for `UT`, `EQ`, `PR`; `accrued_profit` may only be non-zero where a profit rate exists.
- Participation: Σ `participation_pct` of active rows ≤ 100 (400 `PARTICIPATION_EXCEEDS_100`); a SEGREGATED fund admits one active client (400 `SEGREGATED_FUND_SINGLE_CLIENT`); a client may only be admitted if their portfolio is ACTIVE — the KYC and risk gates of §7.2 therefore apply to fund participation as well.
- A valuation is DRAFT until `finalise`; finalising recomputes every derived figure, locks the holdings, and writes the fund's AUM onto the fund and onto participating portfolios; a finalised valuation is superseded only by a later one (never edited).
- Asset-class ranges on a fund are checked against the holdings at finalisation: a class outside its min/max raises a **warning** on the valuation and the Finance dashboard (it is a valuation of what is held, not an instruction), and feeds the §13 concentration limits.

### 14.4 API

- `POST /api/funds` `{code, name, fund_type, base_currency, inception_date, custodian_id, manager_id, ips_document_id}` → 201; `GET /api/funds` (filters: status, type, currency, manager); `GET /api/funds/{id}`; `PATCH /api/funds/{id}`.
- `POST /api/funds/{id}/clients` `{client_id, portfolio_id, units, joined_on}` → admits a participant (eligibility re-checked); `DELETE …/clients/{participationID}` records an exit with `exited_on`.
- `PUT /api/funds/{id}/asset-classes` `{lines: [{asset_class_code, min_allocation_pct, strategic_target_pct, max_allocation_pct}]}` — feasibility as §7.4.
- `POST /api/funds/{id}/valuations` `{valuation_date}` → DRAFT; `POST …/valuations/{vid}/holdings` (single) and `POST …/valuations/{vid}/holdings/import` (CSV, dry-run, columns exactly as the TAUF report so a custodian extract loads unchanged); `POST …/valuations/{vid}/finalise`.
- `GET /api/funds/{id}/holdings?valuation_date=` → the report model: `{fund, valuation_date, currency, regions: [{region, classes: [{asset_class, holdings: [...], subtotal}], subtotal}], unsettled_creations_liquidations, total_assets}`.
- `GET /api/funds/{id}/holdings.csv` and `.pdf` — the printable report with the TAUF layout and footer ("INTERNAL PORTFOLIO HOLDINGS REPORT", valuation date, run timestamp, page numbers).

Example holding payload:

```json
{
  "security_code": "FDPR369",
  "security_name": "Fixed Deposit Premier Bank @8.5% 22 Feb 2027",
  "instrument_type": "FD",
  "asset_class_code": "WAKALA_FD",
  "region": "DOMESTIC",
  "maturity_date": "2027-02-22",
  "profit_rate_pct": 8.50,
  "holding": 100000000.00,
  "market_price": 103.0973,
  "market_value": 103097260.00,
  "book_value": 100000000.00,
  "accrued_profit": 3097260.00,
  "average_cost": 1.00,
  "currency": "KES",
  "exchange_rate": 1.000000,
  "counterparty": "Premier Bank"
}
```

### 14.5 Screens

1. **Fund register (`/funds`, new).** Cards or list: code + name, type, base currency, AUM at the last final valuation, participant count, asset-class mix sparkline/pie, last valuation date, status. Search and filters (type, currency, manager, status). **New fund**.
2. **Fund detail (`/funds/{id}`).** Header: name, code, type, base currency, AUM, last valuation, custodian, manager, IPS link. Tabs:
   - **Overview** — key figures, asset-class mix pie against permitted ranges (bars showing min–max with the actual marker), region split.
   - **Participants** — table of clients with units, participation %, joined/exited, their KYC and risk pills, **Admit client** (client picker runs the §7.2 eligibility check) and **Record exit**.
   - **Asset classes** — permitted classes with min/target/max, inherited-from-IPS badge, feasibility footer as §4.6.
   - **Holdings** — valuation-date selector, the TAUF-shaped table grouped Region → Asset class with class and region subtotals, columns Security Code, Security Name, Maturity Date, **Profit Rate %**, Holding, Market Price, Market Value, Book Value, **Accrued Profit**, Average Cost, Region, Exch Rate, % Mkt Val, % of Mkt Val by Class, Instrument Type; footer rows for unsettled creations & liquidations and TOTAL ASSETS; **Add holding**, **Import CSV** (dry-run preview), **Finalise valuation**, **Download** (CSV/PDF).
   - **Valuations** — history with status, totals and who finalised each.
3. **Client and portfolio views** gain a *Funds* line: which funds the client participates in, with units and participation %, linking back to the fund.

## Appendix A — Zigram PreScreening.io integration (Phase 3)

Retained from v1.1 so the API can be scheduled without redesign. The API writes the same fields the officer records from the portal today (§2.2); everything here plugs into §2.1's `Provider` interface and the `screening_records` columns marked *(Phase 3)*.

### A.1 Endpoints

| Purpose | Method & URL | Auth | Notes |
| --- | --- | --- | --- |
| Token | `POST https://qacoreapi.prescreening.io/v2/api/tokenV2` | body `username`, `password` (encrypted per Zigram) → `data.access_token` | User generates a token with their credentials; valid 30 min; cached 25 min; refreshed on 401 |
| Screen entity (+ directors) | `POST …/v2/api/screening` | Bearer | Synchronous; returns `Case_Outcome`, `CaseAssociation[]`, `entitychecks[]`, `pdfUrl` |
| Screen (encrypted) | `POST …/v2/api/EncryptedScreening` | Bearer | Optional hardening (`cyphertext` / `encoded`) |
| Case body / reconcile | `GET …/v2/api/GetDataByClientIdOrCaseId?projectId=&caseId=` or `&clientId=` | Bearer | After timeouts, on webhook, daily poll |
| Monitoring | `POST …/v2/api/monitoring` | Bearer | `caseId` + schedule, `setMonitoring` |
| PDF report | `POST …/v2/api/DownloadPdfFile {fileName, projectId}` | Bearer | `{CaseId}_Detailed.pdf` |
| Webhook (inbound) | Zigram → `POST /api/integrations/zigram/webhook` | shared secret | On case status change |

Credentials: a platform service account by default (`ZIGRAM_USERNAME_ENC`, `ZIGRAM_PASSWORD_ENC` in the secret store; or plaintext + `ZIGRAM_CRED_KEY` if Zigram hands over the cipher), or `ZIGRAM_PER_USER_TOKENS=true` where each officer supplies their own credentials once per session and only the session-scoped token is kept. Other settings: `ZIGRAM_BASE_URL`, `ZIGRAM_PROJECT_ID`, `ZIGRAM_WEBHOOK_SECRET`, `ZIGRAM_TIMEOUT_SECONDS` (120), `ZIGRAM_EGRESS_IPS`.

### A.2 Adapter behaviour

- **Normalisation:** `type` = `Organization` (CORPORATE/PENSION) or `Individual`; `country` `["Kenya"]` unless nationality/incorporation says otherwise; dates → `dd-mm-yyyy`; `registrationNumber`, `taxIdentificationNumber` (KRA PIN), `identificationNumber`, `dob`, contacts; directors → `associations[]` with `associationsType: "Individual"`, `associationClientId = owner.screening_ref`; `clientId = screening_records.id` (idempotency key); `reportType: "Detailed"`; `monitoringmodel` when enabled (`(GMT+03:00)`).
- **Retries:** timeout 120 s; `408/504`/network → `SUBMITTED_UNKNOWN` then `CaseByRef` at 30 s, 2 min, 10 min, 1 h … 24 h → `FAILED`; `409` → backoff 5 s / 20 s / 60 s / 5 min (max 5); `401` → refresh once; `400` → `FAILED`; `500` → `CaseByRef` first, then retry ×3.
- **Mapping:** `Status` → outcome; `Score "7/10"` → 7; `CompositeApplicationStatus` → NEEDS_REVIEW/OPEN/CLOSED; `HitsFound.*` → hit counts; `SanctionCheck[].match_status Red` → `SANCTIONS_HIT`; `PepCheck[]` Red/Amber → `PEP`; `CaseAssociation[]` → subjects by `screening_ref`; `pdfUrl` → report into the store. Raw body → `raw_response_enc` (AES-256-GCM).
- **Webhook:** secret path segment + `X-Zigram-Secret` (constant-time), optional IP allowlist, ≤ 64 KB, 10 req/s; unique `(provider_case_id, posted_at)`; persist → 200 in < 500 ms → worker `CaseByID` → mapping, audit, alerts, portfolio re-evaluation; unmatched events retried 24 h. Daily poll for monitored/open cases.

### A.3 Example payloads

Entity screening submission (corporate + two directors):

```json
{ "projectId": 1354, "clientId": "c1f4a1f6-3f4b-4f2a-9a3e-6d2b9b5f0e11",
  "entityName": "ABC Holdings Ltd", "type": "Organization", "country": ["Kenya"],
  "registrationNumber": "CPR-2019-0041", "taxIdentificationNumber": "P051234567X",
  "dateOfIncorporation": "01-05-2019", "industry": "Logistics",
  "emails": ["ali.hassan@abcholdings.example"], "phoneNumbers": ["+254711111111"],
  "reportType": "Detailed",
  "associations": [
    { "associationName": "Ali Hassan", "associationClientId": "DIR-7F3A9C2E", "associationsType": "Individual",
      "associationCountry": ["Kenya"], "associationNationality": "Kenyan",
      "associationIdentificationNumber": "22334455", "associationDob": "12-04-1980" },
    { "associationName": "Fatma Omar", "associationClientId": "DIR-1B9E4D07", "associationsType": "Individual",
      "associationCountry": ["Kenya"], "associationIdentificationNumber": "33445566" } ],
  "monitoringmodel": { "Frequency": "Weekly", "StartDate": "22-09-2026", "RunFrequency": 1,
                       "Days": ["Mon"], "RunTime": "06:00 AM", "Timezone": "(GMT+03:00)" } }
```

Response (abridged) → `Case_Outcome {CaseId "PS.00035898104", Status "Amber", Score "4/10", CompositeApplicationStatus "Need Review"}`, `CaseAssociation[{Ali Hassan Amber 4/10}, {Fatma Omar Green 0/10}]`, `entitychecks[].HitsFound {SanctionCheck 0, PepCheck 1, ApcCheck 1}`, `pdfUrl "PS.00035898104_Detailed.pdf"` → `screening_records{provider_case_id, outcome AMBER, score 4, provider_review_state NEEDS_REVIEW, hits_pep 1, hits_adverse_media 1, flags [PEP, ADVERSE_MEDIA]}`.

Person screening submission:

```json
{ "projectId": 1354, "clientId": "9b2e6e5a-2b1c-4b0e-a4a1-f0d3e1c2b3a4",
  "entityName": "Amina Yusuf", "type": "Individual", "country": ["Kenya"],
  "nationality": "Kenyan", "dob": "12-04-1988", "gender": "Female",
  "identificationNumber": "31234567", "taxIdentificationNumber": "A012345678Z",
  "emails": ["amina.yusuf@example.com"], "phoneNumbers": ["+254700000000"],
  "city": "Nairobi", "reportType": "Detailed", "associations": [] }
```

→ `Status "Green", Score "0/10"` → outcome GREEN, score 0, decision CLEARED (system).

Webhook (status change on a monitored case):

```json
{ "CaseId": "PS.00035898104", "CaseStatus": "Red", "CaseScore": "9/10", "ProjectId": 1354,
  "ClientId": "c1f4a1f6-3f4b-4f2a-9a3e-6d2b9b5f0e11", "OtherId": "",
  "PostedAt": "2026-10-03T04:22:50.1514049Z", "EntityId": "EN.00020160160",
  "CustomerId": "c1f4a1f6-3f4b-4f2a-9a3e-6d2b9b5f0e11", "CompositeApplicationStatus": "Need Review" }
```

→ event stored (dedupe `CaseId+PostedAt`) → worker `CaseByID` → outcome AMBER→RED, decision reset, `MONITORING_CHANGE`, alert, portfolios SUSPENDED_REVIEW.

Error codes: `401` token expired → refresh; `400` invalid type / no data for case → fail or resubmit; `408`/`504` → reconcile; `409` too many requests → backoff; `500` → check-then-retry.

### A.4 Phase 3 tests

Timeout on `/screening` reconciled by `clientId` (one Zigram case, record SUBMITTED_UNKNOWN → COMPLETED); webhook replayed 3× processed once; wrong secret → 401 and nothing stored; RED via webhook → PROHIBITED, SUSPENDED_REVIEW, orders blocked; for 20 cases already recorded from the portal, the API-fetched case body (by `portal_case_id`) reproduces the recorded status, score and hit counts exactly before the provider switch.
