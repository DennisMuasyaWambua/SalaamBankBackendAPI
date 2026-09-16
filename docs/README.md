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

65 requests across 9 folders, each noting the permission its caller's role must grant.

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

## Two things that look like bugs and are not

**403 rather than 401** means the token is valid but the role does not grant the permission the
route requires. Check `GET /api/auth/me` for what the signed-in role actually holds.

**Check and Approve refuse for the account that raised the order.** Segregation of duties is
enforced on identity, not permission, so it applies even to an administrator. Walking an order
through the chain needs three different accounts. **Posting an accounting transaction** refuses
for its maker for the same reason, so a full accounting cycle needs two.

**A newly captured transaction is missing from every report but the transaction ledger.** That is
the control working: it is `PENDING` until a checker posts it.
