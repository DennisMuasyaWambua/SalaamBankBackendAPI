# Salaam Fund Platform Handoff

23 September 2026 · @dennis

## Project

Salaam is a Shariah-compliant fund management platform for Salaam Investment Bank. The
backend and frontend live in sibling repositories and move together: an API change is made in
the backend and the frontend is updated in the same pass.

| Repository | Path | Stack |
| --- | --- | --- |
| Backend | `C:\Users\Dennis\Software\FundManagementBackend` | Go 1.27, chi, GORM, PostgreSQL |
| Frontend | `C:\Users\Dennis\Software\FundManagementFrontend` | Next.js 16 App Router, React 19, Tailwind 4, TypeScript |

The v2.3 risk-and-funds specification is implemented and verified against a live database.
Read [SPEC-risk-screening-and-portfolios.md](SPEC-risk-screening-and-portfolios.md) before
changing this behaviour; it records the data model, UI, RBAC, validation rules, roadmap and
test plan.

## Domain rules

- Compliance risk and financial risk are separate assessments with separate owners,
  permissions and evidence. `overall_risk_rating` is the worse of the two ratings, calculated
  only by `worseRating` in `internal/services/screening.go`.
- Risk appetite thresholds are data in `risk_appetite_limits`, read through
  `services.LimitValue`. Published versions are immutable; publishing a draft requires a Board
  minute reference and date. Guard bounds apply to every limit.
- Portfolio eligibility requires the KYC threshold, a current cleared compliance screening and
  a reviewed financial assessment, except that the financial assessment is skipped for an
  individual below the configured floor.
- Historical hard-copy clients are advisory only. Their existing allocations may be recorded
  with warnings, never refused, and they cannot request a KYC override.
- Holdings earn profit, never interest. `profit_rate` and accrued profit apply only to instruments
  that earn a rate; CSV imports accept legacy custodian aliases only at the input boundary.
- Segregation of duties is enforced by identity, including for administrators: the preparer
  cannot review, the uploader cannot publish, and the requester cannot approve their own action.

## Implemented areas

The v2.3 work includes client onboarding, document and KYC workflows, risk appetite management,
compliance screening, financial assessments, eligibility and KYC exceptions, asset classes,
IPS documents, allocations, portfolio creation, funds, valuations, holdings and reports.

Backend ownership is split across `internal/models/risk_and_funds.go`, the risk, eligibility,
asset-class, allocation, portfolio and fund services, their HTTP handlers, and
`internal/services/rbac.go`, which defines the new permissions and roles.

The frontend exposes risk appetite, compliance and financial risk, funds, asset classes, IPS,
portfolios and client eligibility screens. Its risk and fund API clients live in
`src/lib/api/risk.ts` and `src/lib/api/funds.ts`; routes and permissions are in
`src/lib/api/endpoints.ts`, and shared types are in `src/lib/types.ts`.

## API contract notes

- `GET /api/asset-classes` returns `{ asset_classes: [...], feasibility: {...} }`.
- `POST /api/portfolios/{id}/allocations/suggest` returns `{ lines: [...] }`.
- Portfolio allocation versions use `lines`; allocation asset classes are nested objects.
- `current_allocation_version` is an integer version number; zero means no current version.
- Fund participation remains open until `exited_on` is set.
- The seeded asset class codes are `CASH`, `WAKALA_FD`, `SUKUK`, `UNIT_TRUST`, `PROPERTY` and
  `EQUITY`; they are distinct from holding instrument codes such as `FD` and `EQ`.
- List response fields must be initialized so Go serializes them as `[]`, not `null`.

## Local workflow

1. Start PostgreSQL on `localhost:5432`; the backend reads `DB_DSN_URL` from `.env`.
2. Run `go run ./cmd`; migrations, permissions, risk appetite limits and asset classes are
   seeded during boot.
3. Run `npm run dev` in the frontend repository on port 3000.

To obtain an admin token, register an account, restart the backend with
`BOOTSTRAP_ADMIN_EMAIL` set to that account, then log in. Promotion happens at boot.

## Verification

Backend:

```text
gofmt -l ./cmd ./internal
go build ./...
go vet ./...
go test ./...
```

Frontend:

```text
npx tsc --noEmit
npm run lint
npm run build
```

The implementation has been verified with the backend test suite, frontend typecheck, lint and
build, live database migrations and seeds, and a 45-check end-to-end exercise. Browser layout
and interaction have not yet been reviewed manually.

## Open items

- Supply the unset risk appetite limit for outstanding findings over 60 days.
- Review the new screens in a browser; API shapes have been checked, but visual interaction has
  not.
- Grant the 25 new permissions to non-admin roles where required; existing roles do not receive
  later default-grant changes automatically.
- PreScreening.io (Zigram) API integration remains deferred. Screening is currently run in the
  provider portal and recorded manually; the existing fields are designed for a future API
  integration without a migration.

## API documentation

## Swagger UI

Run the service and open <http://localhost:8080/docs>.

The OpenAPI 3 document lives at `internal/docs/openapi.yaml` and is **embedded into the
binary** (`//go:embed`), so the spec and the build it describes cannot drift apart at deploy
time. It is also served raw at `/openapi.yaml` for code generators and linters.

Both routes are disabled when `APP_ENV=production` — the spec describes the whole attack
surface, which is useful to a developer and equally useful to anyone else.

To try a request from Swagger UI: run `POST /api/auth/login`, copy the `token` from the
response, click **Authorize**, and paste it.

## Postman

Import `Salaam-Fund-Management.postman_collection.json`.

Set the `staffEmail` and `password` collection variables, then run **Authentication > Login** —
its test script stores the bearer token in the `token` variable and every other request inherits
it. **Create client**, **Create portfolio** and **Create order** likewise store the ids they
create, so the follow-up requests work without editing anything by hand.

127 requests across 14 folders, each noting the permission its caller's role must grant.

The Accounting folder's capture requests store the transaction id they create, so **Post
transaction** and **Reverse transaction** work without editing anything. Posting needs a
second sign-in: the service refuses the account that captured the movement.

## Accounting

`internal/services/accounting.go` captures and posts; `accounting_reports.go`
derives everything read off those postings. The split is the point: a
`Transaction` is the business event a user captures, and posting it writes the
two `JournalEntry` rows that move the ledger.

- **A capture writes no journal entry.** It is saved `PENDING`. Nothing reaches
  the client funds ledger, the statements, the trial balance, the P&L or the
  balance sheet until someone with `accounting:post` posts it — and never the
  account that captured it.
- **Posting is atomic.** The debit and credit legs are written in the same
  database transaction that flips the status, so a posted transaction cannot
  exist without its journal entries.
- **A posted entry is never rewritten.** Reversing one writes a contra
  transaction with the sides swapped, linked by `reversal_of_id`, and marks the
  original `REVERSED`. Its rows and journal entries stay exactly as posted.
- **Profit belongs to the client.** `PROFIT` posts Dr 1100 / Cr 2100, not to
  income: profit earned on client assets raises the client-money liability. The
  manager's own revenue is the fee, Dr 2100 / Cr 4400. Posting profit to 4100
  would both overstate income and break the client-funds control.
- **The client-funds control is an identity, not an estimate.** The posting
  rules make `2100 − investments at cost` exactly equal the funds ledger
  closing, so a break there means something reached the control account without
  a matching movement. The cash and investment controls compare the ledger
  against the balances recorded on portfolios, and legitimately break while a
  portfolio's AUM is set directly rather than built up from postings.
- **A figure that cannot be measured is not reported.** Accrued profit is
  apportioned actual/365 on whole days, and only where `price_rate` is a rate
  and the order is approved; otherwise it is zero with the reason in
  `accrual_basis`. Realised and unrealised gains are absent entirely, because
  both need a price feed that is not modelled — reporting them as zero would
  read as "no gain" rather than "not measured".

## Account control

Only a role holding `admin:users` — in practice ADMIN — can suspend, reinstate or delete an
account, and never their own.

- **Suspension is the everyday lever.** It bites at once: the middleware re-reads the account
  on every request, so a token the user already holds gets `401` on its next call, and both
  password and Microsoft sign-in answer `403`. Reinstating brings the account back as it was.
- **Deletion is refused for an account with history.** If the user is a client's account
  officer or portal login, or the maker or checker of an order or accounting transaction, the
  service answers `409` naming what refers to them. Those rows have to keep pointing at a real
  person; suspend instead. Deletion is for a mistaken sign-up or a leaver who never did anything.
- **Every action is written to the audit trail** under the `Administration` module, with the
  target's email as the reference. Role assignments are recorded there too.

## Role permissions

`PUT /api/admin/roles/{id}/permissions` (needs `admin:roles`) replaces a role's grants with the
set in the body, so one call both assigns and revokes. It takes effect for every holder on their
next request — permissions are read per call, never carried in the token — and the audit trail
records what was granted and what was revoked.

- **`ADMIN` and `DEFAULT USER` are fixed.** The first always holds every permission, because
  revoking `admin:roles` from it would lock everyone out of administration; the second always
  holds none, because every new sign-up lands there. Both are rewritten on every boot.
- **Every other role is seeded once.** `internal/services/rbac.go` still carries the default
  grants, but a role receives them only the first time it is seen (`permissions_seeded_at`).
  From then on the grants belong to administrators and a restart leaves them alone. The
  consequence: a permission added to the catalogue in a later release reaches `ADMIN`
  automatically but has to be granted to other roles by hand.
- **Maker–checker is not policed at the role level.** Granting one role both `orders:create`
  and `orders:approve` is allowed; the service still refuses to let the same *person* hold two
  of maker, checker and approver on one order or transaction, so the control holds.

## Custodians

`GET/POST /api/custodians` and `PATCH /api/custodians/{id}` keep the register of institutions
that hold portfolio assets. A portfolio names its custodian by `custodian_id`; a bare
`custodian` name is still accepted but has to match a registered, active custodian, so the
register is the single list reconciliation can match statements against. A custodian is
deactivated, never deleted — existing portfolios and past reconciliations still name it —
and renaming one renames it on every portfolio that carries it.

## Documents and the document store

`POST /api/orders/{id}/documents` files a PDF, Word, Excel, PNG or JPEG (20 MB max) against an
order — the private financing screen uses it for facility agreements, security documents and
board resolutions, but any order can carry paperwork. `GET …/documents` lists, `GET
…/documents/{id}/download` serves the file as an attachment, `DELETE …/documents/{id}` removes
it. Uploads and deletions are audited.

The bytes live in the **document store** (`internal/storage`), the `documents` table is the
index. The store is a directory named by `DOCUMENT_STORE_DIR` — in Docker the `documents_data`
volume mounted at `/var/lib/fundmanagement/documents`, on a developer machine `./data/documents`.
Files are written to a temp name and renamed into place, hashed on the way in (`sha256` on the
row), and the row is written only once the bytes are safely stored; a failed index write removes
the bytes again. The store is behind a three-method interface (`Put`, `Open`, `Delete`) so an
S3 or MinIO store can replace the directory without touching the service layer.

Back it up alongside Postgres: the database without the volume is an index of missing files,
the volume without the database is a folder of UUIDs.

## Client onboarding

`POST /api/clients` is the **CLIENT ONBOARDING FORM** as JSON: one field per blank, in the
form's own order, captured in one transaction so a client never exists without its disclosures.
The `ClientForm` schema in Swagger is the field-by-field reference; the Postman requests carry a
complete individual and a complete corporate form.

| Form | Where it lands |
| --- | --- |
| Section 1 — client type | `client_type`: `INDIVIDUAL`, `CORPORATE` or `PENSION` |
| Section 2 — individual details | `full_legal_name` … `employer_name`, returned as `individual_details` |
| Section 3 — corporate details | `company_name` … `nature_of_business` and `beneficial_owners`, returned as `corporate_details`. A pension scheme lives here too: `company_name` is its registered name, `registration_number` its RBA number |
| Both — KRA PIN, source of funds, bank account | `kra_pin`, `source_of_funds`, `bank_account` (stored as the primary account in `bank_accounts`) |
| Section 4 — objectives and risk profile | `objectives` + `other_objective`, `investment_horizon`, `risk_tolerance`, `has_prior_investment_experience` + `prior_investment_experience` |
| Part B — declaration | `declaration_accepted`, `declaration_signatory_name`, `declaration_signed_on`; for a corporate also `authorised_signatory_confirmed` and `company_seal_affixed` |
| Part C — terms and conditions | `terms_accepted`, `terms_signatory_name`, `terms_signed_on` |
| Part D — bank use only | account officer = the signed-in caller; `date_received`, `remarks`, `onboarding_status` (`ACTIVE` approves, `REJECTED` declines) |

`PATCH /api/clients/{id}` takes the same body. A field left out keeps its value, so a form can be
captured with only a name and completed as documents arrive; `beneficial_owners` and
`objectives` replace their lists when sent. The client type is fixed.

The rules that fall out of the form:

- **Tick-boxes are matched loosely, stored canonically.** `short term`, `Short-term` and
  `SHORT_TERM` all store `SHORT_TERM`; objectives store the form's own spelling. A value that is
  not a box on the form is a 400. `Other` needs `other_objective`; giving `other_objective`
  counts as ticking `Other`.
- **A signature is a name plus a tick.** `declaration_accepted` without
  `declaration_signatory_name` is refused, likewise for the terms.
- **Approval follows the signatures.** `onboarding_status: ACTIVE` is refused until the
  declaration and the terms are accepted — and, for a corporate, until
  `authorised_signatory_confirmed`. The check is on the status being set, so amending some other
  field of a client approved before signatures were recorded is not blocked.
- **Identifiers are unique, blanks are not.** The KRA PIN, ID/passport number and registration
  number sit under a unique index; a repeat is a 409 naming the identifier. A blank is stored as
  NULL, which the index ignores, so any number of clients can be onboarded before their PIN is
  known. (Blanks used to be stored as `""` and the second such client was refused as a
  duplicate; the migration nulls them and drops a stray `kr_api_n` column left from before the
  PIN column was named.)
- **Ownership is a share of the company.** Each director's `ownership_percentage` is 0–100 and
  the rows together may not exceed 100; a director with no shares is 0.
- **Dates are `YYYY-MM-DD` both ways.** They read back the way they were sent, so a `GET` can be
  edited and sent as a `PATCH` unchanged.

### Documents checklist (Part D)

`POST /api/clients/{id}/documents` files a copy of a checklist document. Sent as multipart — a
`file` part (PDF, Word, Excel, PNG or JPEG, 20 MB max), `document_type` and, where it matters,
a `description` — the copy goes into the **document store** under `clients/<client id>/` (the
same store the order and property paperwork uses, see below) and the checklist item points at
it; `GET …/documents/{checklistID}/download` serves it back. Sent as JSON with a `document_url`,
the item records a copy held elsewhere. `GET …/documents` lists the checklist, `DELETE
…/documents/{checklistID}` removes an item and its file, and `POST …/verify` signs it off as
before. `GET /api/clients/{id}` embeds the file on each item as `document`.

The checklist depends on the client type, and a type that is not on it is refused:

| Client | Checklist |
| --- | --- |
| Individual | `KRA PIN Certificate`, `National ID / Passport`, `Other` |
| Corporate, pension scheme | `KRA PIN Certificate`, `CR12`, `Director / Beneficial Owner ID` (one item per director, named in `description`), `Other` |

The same type may be filed more than once (the front and back of an ID). `Other` needs a
`description`. A verified item cannot be removed: the sign-off is what the KYC figures on the
register count. A copy carries an `expires_at` — an ID's expiry, the date a CR12 goes stale —
which is what monitoring watches; `PATCH …/documents/{checklistID}` corrects it after the fact.
`GET …/documents/{checklistID}/preview` serves a PDF or image inline for the client screen's
viewer.

### KYC completeness, the approval gate and monitoring

`internal/services/kyc.go` scores a client's file against the requirements the form and the
checklist set out — the identity fields of Section 2 or 3, the bank account, Section 4, the
Part B and C signatures, and the documents: a KRA PIN certificate and ID copy for an
individual; a KRA PIN certificate, CR12 and one ID per listed director for a company or
scheme. `GET /api/clients/{id}/kyc` returns the line-by-line assessment; the register carries
`kyc_score` and `kyc_status` per row.

- **A new client is approved only at 98%.** `onboarding_status: ACTIVE` is refused below
  `KycApprovalThreshold` and the 400 names what is outstanding. With 18 requirements on an
  individual's file, one missing document (94.4%) is enough to hold approval. The check runs
  inside the transaction that writes the approval, on what it is about to commit.
- **And only once they have been screened.** Sanctions, PEP and adverse-media exposure is part
  of knowing the investor, so a client is screened *before* they are taken on rather than after:
  approval is refused until a compliance screening has been completed, decided and cleared, and
  is still current. A RED outcome cannot be approved at all and has no override. Consent to
  screening comes from Part C, so the order is: create PENDING → file the copies → run the case
  in the portal and record it → clear it → PATCH to ACTIVE. The screening itself can be started
  the moment Part C is signed; it does not wait for approval.
- **A pre-existing client is captured from the hard-copy file, not gated.** `onboarding_source:
  HARD_COPY` with `legacy_file_reference` and `original_onboarding_date`; they were approved on
  paper before the system existed, so they may be captured ACTIVE with nothing scanned, and
  monitoring flags what the file lacks. `GET /api/clients?source=HARD_COPY` lists them.
- **A document has a life.** Missing, current, `EXPIRING` (within 30 days — still counts as
  met, but flagged) or `EXPIRED` (does not count). The best copy filed under a type decides
  the requirement, so a renewed ID beside an expired one carries it. Directors' ID copies are
  matched to directors by the name in `description`, unnamed ones in order.
- **Monitoring sweeps daily** (`StartKycMonitor` in `main.go`, and `POST /api/kyc/alerts/run`
  on demand). Every approved client and every hard-copy client is scored — a new client still
  PENDING is left alone until the form is done — and one open `KycAlert` is kept per required
  document that is missing, expiring or expired. When a document's state moves on the old alert
  is resolved and a new one raised; when the requirement is met the alert resolves. The account
  officer is emailed once per sweep per client about anything new (logged when SMTP is unset).
  `GET /api/kyc/monitor` is the screen; `GET /api/kyc/alerts` the findings.

## The risk appetite register

The Risk Appetite Statement is held as **data, not as constants**. Every threshold the platform
enforces — the KYC gate, the screening validity window, the financial capacity ratios, the
concentration and liquidity limits — is a row in `risk_appetite_limits`, read by its `code`
through `services.LimitValue`. The Board can move one without a release, and every decision
records the version it was judged against.

- **The published version is never edited in place.** `POST /api/risk-appetite/draft` copies the
  published limits into a draft; the gates keep reading the published figures until
  `POST …/versions/{id}/publish` puts the draft in force and retires the one it replaces.
  Nothing already decided is rewritten.
- **Publishing needs the Board.** The statement says a material change requires formal Board
  approval, so a version cannot be published without the minute reference and the date it was
  approved.
- **A limit can only move so far.** Each row carries a `guard_min` and `guard_max` — how far the
  figure may move without rewriting the statement itself. The KYC threshold, for instance,
  cannot be set below 80%. Raising a zero-tolerance limit (regulatory breaches, sanctions
  screening failures) additionally needs an Administrator and a note.
- **Operator, unit and basis are fixed per code**, because the code that reads a limit relies on
  them. Only the figure, its early warning, the owner and the monitoring frequency are editable.
- **What the platform can measure, it measures.** Finalising a fund valuation feeds the
  counterparty concentration, top-five exposure and cash holdings limits; the KYC sweep feeds
  the overdue-review limit. `POST /api/risk-appetite/measurements` records the rest by hand.
  `GET /api/risk-appetite/dashboard` is every limit with where it stands: within appetite, at
  its early warning, or breached.

One limit is seeded **unset** on purpose: the statement leaves "outstanding findings (over 60
days)" blank, so the register carries the row without a figure and nothing is enforced on it
until Finance supplies one.

## Two risk types, two owners

A client carries **two** risk ratings, assessed by different people from different evidence, and
an `overall_risk_rating` that is the **worse of the two — never an average**.

| | Compliance risk | Financial risk |
| --- | --- | --- |
| Owner | Risk & Compliance Officer | Accountant prepares, Finance Manager reviews |
| Evidence | A sanctions, PEP and adverse-media case run in the provider portal | The client's audited accounts and bank statements |
| Permissions | `compliance_risk:screen`, `compliance_risk:decide` | `financial_risk:assess`, `financial_risk:review` |
| Output | `compliance_risk_rating` | `financial_risk_rating` |

### Compliance screening

The case is run in the **PreScreening.io portal** and recorded here; nothing in the service
calls the provider. (The API integration is Phase 3. The fields are the portal's own, so it
will fill the same record without a migration.)

- **The subject sheet is the point of `POST /api/clients/{id}/screenings`.** It opens a record
  covering the entity *and every director or beneficial owner*, and hands back exactly what to
  key into the portal: names, identifiers, dates and a client reference to key against the case.
- **Consent gates the screening.** A client who has not signed Part C has not consented to their
  data being processed and screened, so a screening cannot be started for them.
- **The worst subject decides the case** — except where the officer rated the case worse still,
  which stands, because the portal sees more than the subject rows carry. Flags (`PEP`,
  `SANCTIONS_HIT`, `ASSOCIATE_HIT`, `PORTAL_REVIEW_OPEN`) are derived, never typed.
- **The portal case id is unique across clients.** The same case recorded against two clients is
  almost always a mistyped id, so it is refused.
- **The report is the evidence of record.** A screening cannot be completed until the portal's
  PDF is attached.
- **A confirmed match can never be cleared**, and a case the portal still has under review has
  to be closed there first. Clearing is what lets the client hold a portfolio.
- **Changing the directors makes a screening stale.** The record is flagged rather than deleted,
  and the client needs re-screening.

### Financial assessment

Ten checks, five of them critical. Two — source of funds and going concern — are **decided by
the figures** and refused if set by hand, because they follow arithmetic the register controls:
placement against turnover and liquid assets, debt to equity, the current ratio.

- **One critical failure is unsatisfactory.** Two lesser failures qualify the file; three
  condemn it. While any item is still blank there is **no verdict at all** — a half-filled draft
  never reads as satisfactory.
- **Assessed capacity is the tighter of** the turnover and liquid-asset tests, and it is what a
  later placement is measured against: outgrow it and the assessment is marked `exceeded` and a
  fresh one is needed.
- **The preparer cannot review their own work.** Enforced on identity, not permission, so it
  applies to an administrator too. Only a reviewed assessment sets the client's rating.

## The portfolio gate

Client money is admitted only when three things hold, and `GET /api/clients/{id}/eligibility`
says which of them does not:

1. The KYC file is at or above the threshold in the register (98% as seeded).
2. The compliance screening is current, cleared and not stale.
3. The financial assessment is reviewed, unexpired and covers the placement.

The third is skipped for an individual placing less than the register's floor; it always applies
to a corporate.

**A historical client is outside the gate entirely.** KYC was never a requirement for a client
whose file came from hard copy, so `advisory: true` comes back with the same three rows shown
for information and nothing enforced. Their portfolios are captured as they already stand — a
legacy allocation that breaks the bands is recorded with warnings, never refused, because it
records what the firm already holds rather than what it is choosing to hold now. A historical
client cannot request a KYC override, because there is nothing to override.

For a *new* client below the threshold there is a time-boxed override: requested with a
justification, approved by Compliance (never by the requester), and **acknowledged by whoever
activates the portfolio** — so the risk is not accepted and used by the same pair of hands.

Activation freezes onto the portfolio what was true at the time: the KYC score, both risk
ratings, the screening and assessment it relied on, and the risk appetite version in force. A
later change to any of them never rewrites what was decided.

## The investment universe, policy and allocation

- **Asset classes** (`/api/asset-classes`) are the firm's universe, each with a minimum,
  strategic target and maximum. The bands must admit an allocation reaching exactly 100%, so a
  change that would make one impossible is refused. A class already in use is retired, never
  deleted.
- **The IPS register** (`/api/ips`) holds the signed policy document as versions. A policy bands
  either **the whole investment universe** (`scope: FIRM`) or **one fund** (`scope: FUND` with
  `fund_id`); the portfolio scope predates both and is kept for the portfolios already built on
  it. A draft starts from the bands of the version it supersedes, so an editor amends what is in
  force. Publishing needs `ips:publish` and a different person from the uploader. No existing
  portfolio is rewritten: each keeps the version it was built on.
- **Publishing a fund-scoped policy is what bands that fund.** The classes it names are set to
  its bands and any it names that the fund did not carry are added. A class the fund still holds
  but the policy omits is left in place rather than removed — dropping it would orphan real
  holdings, and the valuation flags it as outside its band anyway.
- **An allocation** is checked against the bands in force — the portfolio's policy version where
  it has one, the firm universe otherwise — and must total 100%. Drifting more than five points
  from a strategic target is a warning, not a breach.
- **A partial allocation** leaves money uninvested, so it needs a justification of at least 20
  characters, a cash-like class to hold the remainder, and a second person's approval
  (`portfolios:partial_approve`).
- **The suggestion** (`POST …/allocations/suggest`) starts every class at its strategic target,
  clipped to its band, then spreads what is left in proportion to the room each class has,
  clamping as it goes — so it lands on exactly 100% and always inside the bands it came from.

## Funds and the holdings report

A fund is the vehicle: clients participate in it, it may hold a defined set of asset classes,
and it is valued on a date. `GET /api/funds/{id}/holdings` is the report, grouped **region →
asset class → security** with the subtotals and percentage columns the custodian extract prints,
and `holdings.csv` is the same thing for a spreadsheet.

- **Admitting a client runs the eligibility gate**, because joining a fund is placing money.
  Participation percentages are recomputed across every active participant on each join and
  exit.
- **A valuation is a draft until it is finalised, and a finalised one is never edited** — so the
  report for a past date reads the same as it did on the day it was signed off. Finalising
  writes the AUM back onto the fund, records any class outside its band as a warning (never a
  refusal: it describes what is held), and feeds the concentration and liquidity limits in the
  risk appetite register.
- **A holding earns a profit rate, never interest.** A fixed deposit or sukuk must carry the
  rate it earns; a unit trust, equity or property holding earns a return rather than a rate, so
  it carries neither a rate nor accrued profit. The CSV import accepts "interest rate" and
  "accrued interest" as column aliases on the way in — a custodian extract is not ours to
  rename — and the words appear nowhere else.
- **Three money columns are arithmetic, and are derived when left out.** How the price applies
  depends on how the instrument is quoted, which is the part that matters:

  | | Deposit, sukuk, cash | Unit trust, equity, property |
  | --- | --- | --- |
  | Quoted | per 100 of nominal | per unit |
  | Market value | nominal × price ÷ 100 | units × price |
  | Book value | the nominal itself | units × average cost |
  | Accrued profit | market value − book value | none — it earns no rate |

  A settlement account or certificate of deposit is not priced at all — the custodian leaves that
  column empty and states the profit earned instead — so what it is worth is what was put in plus
  what it has earned. Four of the nineteen securities on the TAUF statement are keyed that way.

  `market_value` is nullable rather than zero-defaulted, because **a nought and a blank are
  different figures**: a claim on a failed bank is carried at nothing and still has a book value,
  and deriving a market value for it would quietly restore what was written off.

  An explicit figure always wins, so a custodian statement that rounds differently is still the
  statement of record. The difference between market and book value on a unit-quoted holding is
  an unrealised gain rather than profit earned, which is why it is not recorded as accrued.
- **The statement's own share column is keyed, not computed.** A custodian
  statement prints a "% Mkt Val" against every line, and
  `stated_pct_of_market_value` records it as given. The report still works out
  its own share from the market values — that is what the subtotals reconcile
  against — and carries the stated one beside it. Where the two disagree by
  more than rounding, a holding or a price is usually wrong. It matters most
  while a statement is half-keyed: a line's computed share is measured against
  a total that is still growing, so the stated figure is the only true one
  until every line is in.
- **A holding may be attributed to one participating client** (`client_id`), where the fund
  attributes rather than pools. It has to be a client the fund carries. Left blank the holding is
  pooled, which is what an umbrella fund does: every participant owns a share of everything.
- **The report exports two ways.** `holdings.xlsx` is the workbook — the same region, class and
  security grouping with its subtotals, written as numbers so the sheet can be summed and
  charted. `holdings.csv` is the same figures as a flat feed.
- **A holding cannot have matured before the valuation date**, and it must be in a class the
  fund is permitted to hold.
- **Foreign holdings are carried at the base currency.** The rate comes from the published rate
  table unless one is given on the row.

## Two things that look like bugs and are not

**403 rather than 401** means the token is valid but the role does not grant the permission the
route requires. Check `GET /api/auth/me` for what the signed-in role actually holds.

**Check and Approve refuse for the account that raised the order.** Segregation of duties is
enforced on identity, not permission, so it applies even to an administrator. Walking an order
through the chain needs three different accounts. **Posting an accounting transaction** refuses
for its maker for the same reason, so a full accounting cycle needs two.

**A newly captured transaction is missing from every report but the transaction ledger.** That is
the control working: it is `PENDING` until a checker posts it.
