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

35 requests across 7 folders, each noting the permission its caller's role must grant.

## Two things that look like bugs and are not

**403 rather than 401** means the token is valid but the role does not grant the permission the
route requires. Check `GET /api/auth/me` for what the signed-in role actually holds.

**Check and Approve refuse for the account that raised the order.** Segregation of duties is
enforced on identity, not permission, so it applies even to an administrator. Walking an order
through the chain needs three different accounts.
