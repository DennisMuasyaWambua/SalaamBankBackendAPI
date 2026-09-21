# API documentation

## Swagger UI

Run the service and open **http://localhost:8080/docs**.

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

78 requests across 10 folders, each noting the permission its caller's role must grant.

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
  inside the transaction that writes the approval, on what it is about to commit. Since copies
  are uploaded after the profile exists, the flow is: create PENDING → file the copies →
  PATCH to ACTIVE.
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

## Two things that look like bugs and are not

**403 rather than 401** means the token is valid but the role does not grant the permission the
route requires. Check `GET /api/auth/me` for what the signed-in role actually holds.

**Check and Approve refuse for the account that raised the order.** Segregation of duties is
enforced on identity, not permission, so it applies even to an administrator. Walking an order
through the chain needs three different accounts. **Posting an accounting transaction** refuses
for its maker for the same reason, so a full accounting cycle needs two.

**A newly captured transaction is missing from every report but the transaction ledger.** That is
the control working: it is `PENDING` until a checker posts it.
