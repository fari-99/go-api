# Branch `features/pdf-invoices`: hospital invoice service

This branch turns go-api into the `api` of the hospital invoice extraction service (PRD rev 3, Appendix B). `main`/`master` is not changed. The rest of the system (Python worker/engine, OCR, web, compose) lives in the `pdf_invoices` repository.

## What changed (Appendix B.2)

| Area | Change |
|---|---|
| Startup | `cmd/servers/main` registers go-api's original modules only when listed in `ENABLED_MODULES`; the invoice service is the `pdf_invoices` module. `configs.DIInit` opens Postgres and the session Redis, and opens Elasticsearch, email, the Redis cache and the legacy queue only for their modules. `configs.CheckStartupSafety` refuses `RBAC_ENABLED=false`, `COOKIE_SECURE=false` and short secrets with `APP_ENV=production`. |
| Database | Postgres only (`DIInit`, Casbin adapter). Versioned SQL in `migrations/`, applied by `go run ./cmd/pdfinvoices migrate up` (golang-migrate). `AutoMigrate` is never used. |
| Accounts | `modules/accounts`: two account tables (`users` = back office, `user_portals` = hospital portal), login / refresh / logout / change password per portal, forced password change, lockout (5 failures → 15 min), per-IP login limit (`pkg/redis_helpers/login_limit.go`), admin account management with the last-admin and own-role safeguards, first-admin bootstrap from env. |
| Sessions | `helpers/sessions.go`: `SessionUserData` carries the user type, hospital and login time; `AccountSessionKey` (`office:12`, `portal:34`) and `EndAllSessions`. Tokens are set only as `HttpOnly`, `SameSite=Lax` cookies scoped to `/api/portal` or `/api/office`. |
| Permissions | `middleware.AccountAuth(userType)` accepts only its portal's session type; `AccountRBAC` enforces Casbin with subjects `{role}-{user type}` (`admin-office`, `finance-office`, `uploader-portal`), seeded by migration 0004. Row-level rules (own hospital, no amounts for hospitals) are in the handlers. |
| CSRF | `middleware.CsrfServe` takes its key from `CSRF_AUTH_KEY`, trusted origins from env, and treats `X-Forwarded-Proto: http` as plaintext. The SPA gets its token from `GET /api/{portal}/csrf`. |
| New modules | `invoices` (portal files, back-office review, workflow rules, false-read safety switch, upload sweeper), `hospitals` (+ Test), `wordings` (+ config history), `dashboard` (stats, alerts, export). Helpers: `pdfstore`, `extraction` (RabbitMQ publisher), `engineclient`, `confighistory`. |
| CLI | `cmd/pdfinvoices`: `migrate up|down N|version`, `hash-password`, `verify-storage`. |
| Image | `Dockerfile.pdfinvoices` (api + CLI; the old `cmd/servers/main/Dockerfile` is left as it was). |

## Turned off, not deleted (B.3)

Everything not listed in `ENABLED_MODULES` is not registered: auths (the legacy `/users/*` login), users, roles, permissions, twoFA, notifications, whatsapp, hasura, locations, state_machine, security_cameras, storages, ws_auth, xendit and the test routes. Their code still builds. To bring one back, add its name to `ENABLED_MODULES` (plus its own env settings).

## Run

```sh
go run ./cmd/pdfinvoices migrate up
ENABLED_MODULES=pdf_invoices go run ./cmd/servers/main
go test ./modules/invoices/
```
