# 🚀 Advanced Go Backend API

## 📝 Description
This repository serves as a robust, production-ready foundation for a Go-based API service. It is designed with a focus on clean architecture, scalability, and modern backend practices. The project integrates multiple third-party services, implementing advanced features like distributed locking, multi-channel notifications, and complex state machine logic.

Built with **Go 1.27**, this project is an ongoing journey in mastering backend engineering, demonstrating best practices in API design, security, and infrastructure integration.

---

## ✨ Features

### 🔐 Authentication & Security
- **JWT-based Authentication**: Secure session management using JSON Web Tokens.
- **Two-Factor Authentication (2FA)**: OTP implementation via Email, SMS (Twilio), WhatsApp, and Telegram.
- **Recovery Codes**: Secure generation and management of 2FA recovery codes.
- **Casbin RBAC**: Robust role-based access control for fine-grained permissions.
- **Distributed Locking**: Using `redsync` (Redis-based) to ensure consistency in concurrent environments.
- **Rate Limiting**: Intelligent rate limiting using Redis counters for OTP and login protection.

### 📡 Communication & Notifications
- **Multi-channel OTP**: Send OTPs via WhatsApp (WhatsMeow), Telegram, Email (Gomail), and SMS (Twilio).
- **Firebase Cloud Messaging (FCM)**: Push notification support for mobile and web clients.
- **Webhook Integration**: Flexible webhook system for external service communication.

### 🏗️ Architecture & Logic
- **Finite State Machine (FSM)**: Managing complex business flows (e.g., transaction states) using `looplab/fsm`.
- **Clean Module Structure**: Decoupled modules for `auths`, `users`, `notifications`, `security_cameras`, and more.
- **Helper Packages**: Native implementations for Redis helpers, OTP generation, and pagination.

### 💾 Data & Infrastructure
- **MySQL & PostgreSQL**: Using GORM with support for advanced Percona configurations.
- **Elasticsearch**: Built-in integration for high-performance searching.
- **Redis & Redis Cache**: Integrated caching layer and state management.
- **RabbitMQ**: Message queueing for asynchronous task processing.
- **AWS S3 & Local Storage**: Flexible file storage abstractions.
- **Database Migrations**: Streamlined schema management.

### 🎥 Specialized Modules
- **Security Camera Streaming**: Integration with `go2rtc` for real-time video stream synchronization.
- **WhatsApp Integration**: Native WhatsApp automation using `whatsmeow`.
- **PDF Generation**: HTML-to-PDF conversion using `wkhtmltopdf`.

---

## 🗂️ Folder Structure

```
go-api/
├── cmd/                    # Entry points (main packages)
│   ├── servers/main/       # HTTP server
│   ├── servers/main_test/  # Server with the test endpoints
│   └── tasks/              # CLI for tasks and queue consumers; genkey/ generates JWK keys
├── configs/                # Connections and setup: database, Redis, Kafka, Casbin, ...
├── constant/               # Shared constants: statuses, event names, queue names, ...
├── modules/                # Business logic, one folder per module
│   ├── <name>/             # controller.go, service.go, repository.go, requests.go, registrator.go
│   ├── middleware/         # Gin middleware used by the module routes
│   ├── models/             # GORM models shared by all modules
│   └── tests/              # Test endpoints; copy_modules is the template for a new module
├── tasks/                  # CLI commands run by cmd/tasks
│   └── handlers/           # Queue handlers: notifications, file managements
├── helpers/                # App helpers: responses, sessions, database, activity log, ...
├── pkg/                    # Reusable packages: OTP, Redis, go2rtc, Keycloak, file processor
├── bussiness_flow/         # State machine flows: transactions, properties
├── payment-gateways/       # Payment gateway definitions (Faspay)
├── docs/                   # PRDs and generated Swagger/OpenAPI files
├── tools/                  # Development tools (OpenAPI 3 generator)
└── storages/               # Local files, not tracked by git
```

**Where new code goes**
- New API feature: copy `modules/tests/copy_modules` to `modules/<name>/`.
- New queue consumer: put the handler in `tasks/handlers/`, then register its command in `tasks/`.
- New connection or third-party client setup: `configs/`.

More detail: [cmd](cmd/README.md), [modules](modules/README.md), [helpers](helpers/README.md), [pkg](pkg/README.md), [bussiness_flow](bussiness_flow/README.md).

---

## 🛠️ Installation & Setup

### Prerequisites
- **Go**: Version 1.27 or later ([Download](https://golang.org/dl/))
- **Databases**: MySQL, Redis, RabbitMQ, Elasticsearch.
- **Local Proxy** (Optional): `go-api.fadhlan.loc` for local development.

### Steps
1. **Clone the repository**:
   ```bash
   git clone <repo-url>
   cd go-api
   ```
2. **Install dependencies**:
   ```bash
   go mod vendor
   ```
3. **Environment Configuration**:
   ```bash
   cp .env.example .env
   # Edit .env with your local credentials
   ```
4. **Run the Application**:
   Using `fresh` for hot-reloading:
   ```bash
   go get github.com/pilu/fresh
   fresh
   ```
   Or traditionally:
   ```bash
   go run cmd/servers/main/main.go
   ```

---

## 🛡️ RBAC / Permissions

Authorization uses Casbin (`api_rule_access` table, model in `configs/rbac_model.conf`). A request passes only if one of the user's roles has a policy matching the route and method.

### How it is wired
- RBAC is **opt-in per module**, not global. `cmd/servers/main/main.go` builds an `authorized` handler (authentication, then RBAC) and passes it to each registrator. A new module must be given `authorized` to be enforced.
- Gated: users, roles, permissions (all routes), locations, notifications, state_machine, storages, security_cameras, twoFA, whatsapp and ws_auth token issuing.
- Auth-only, no RBAC: login (`/users/auth`), `/users/sessions/*` (list, sign-out, delete, refresh).
- Shared secret, no login: hasura. Requests need the `X-Hasura-Webhook-Secret` header to match `HASURA_WEBHOOK_SECRET`; if that env is empty, every request gets `401`.
- The xendit test routes have no login, so only the test server (`cmd/servers/main_test`) registers them. Never expose that server.
- A denied request returns `403`; a missing or invalid session returns `401`.
- The permissions UI lists **every** registered route (`gin.Routes()`), including routes that are not RBAC-gated. Assigning a policy to an ungated route has no effect.

### First-time setup
A fresh install has no users, roles or policies, so every gated route returns 403 until they exist. Seed them with the CLI:

```bash
# inside the go-api container (loads the same env the app uses)
docker exec projects-go-api sh -c 'cd /go/src/go-api \
  && export $(cat /env_files/global.env | sed "s/#.*//g" | xargs) \
  && export $(cat /env_files/app.env | sed "s/#.*//g" | xargs) \
  && RBAC_SEED_PASSWORD="<password>" go run cmd/tasks/commands.go rbac-seed --email admin@example.com'
```

Flags: `--role` (default `admin`), `--role-type` (1 Customer, 2 Seller), `--username`, `--password` (or env `RBAC_SEED_PASSWORD`).

`rbac-seed` is idempotent. It creates the role, creates the user if the email is not found (an existing user's password is left untouched), assigns the role, and adds an allow-all policy `role:<id> /.+ .*`. Then restart the API so it picks up the new policy (see below).

To turn permission checks off during setup, set `RBAC_ENABLED=false` in `.env` and restart. Login is still required, and a `WARNING: RBAC_ENABLED=false` line is logged on boot. Set it back to `true` (or remove it) and restart when done. It is read once at startup. Never leave it `false` in a shared or production environment.

### Upgrading policies from role names to role IDs
Policies used to have the role label (`admin-Customer`) as subject. Convert them once per environment, when deploying this version. Without it, every gated route returns 403.

1. Preview, using the same `docker exec` wrapper as above: `go run cmd/tasks/commands.go rbac-migrate-subjects --dry-run`.
2. Back up the `api_rule_access` table, then run it without `--dry-run`. A running old API keeps its in-memory policies, so it is not affected. Don't edit permissions until step 3 is done.
3. Deploy and restart the API, together with the frontend.

It is safe to run again. Roles that shared a label each get a copy of its policies, so review them afterwards. Sessions from before the upgrade get `401`: "remember me" sessions refresh by themselves, other users log in again. To roll back, restore the backup along with the old version.

### Things to know
- **Policies are cached in memory.** The API loads policies once at startup. Policies created through the permissions API/UI go through the same enforcer and take effect immediately. Changes made out of process (the `rbac-seed` command, direct SQL) need an API restart.
- **Roles are fixed at login.** A session stores the user's roles when they log in. Changing a user's roles takes effect after they log in again.
- **Subject format is `role:<role id>`**, for example `role:12`. Policies must use this subject, so renaming a role keeps its policies, and roles with the same name have separate ones. The `{RoleName}-{UserType}` label (for example `admin-Customer`) is for display and the Hasura JWT claims only.
- **Users with no roles are always denied** on gated routes, even if the policy table is empty.
- **Password helper rejects weak passwords**, including ones that contain the username or email parts (for example `Rbac-Admin-1` for `rbac-admin@...`). The seed command goes through the same check.

---

## 🔑 JWT Signing and Post-Quantum Keys

### Current setup: HMAC (no change needed)
Login tokens are signed with HMAC through go-helper's `token_generator.NewJwt` (see `modules/auths/service.go` and `modules/middleware/middleware_auth.go`), using these variables:

| Variable | Description |
|---|---|
| `JWT_HMAC_HASH` | `HS512` (or `HS256`) |
| `JWT_SECRET_TOKEN` | Access token secret |
| `JWT_REFRESH_TOKEN` | Refresh token secret |

There is no RSA in this setup. The quantum attacks that break RSA and elliptic curves (Shor's algorithm) don't apply to HMAC. Grover's algorithm only halves a secret's effective strength, so a random secret of 256 bits or more stays safe. Keep each secret at least 32 random bytes, for example:
```bash
openssl rand -base64 32
```

### Post-quantum keys (ML-DSA), for `NewJwk`
ML-DSA (FIPS 204) is the NIST post-quantum signature scheme. go-helper v1.8.0+ supports it in `token_generator.NewJwk` (asymmetric keys, JWKS, per-app keys, `kid` rotation), not in `NewJwt`. You only need these keys if a service moves to `NewJwk`, for example so other backends can verify tokens with a public key instead of sharing the HMAC secret.

| Alg | Security level | Public key | Signature |
|---|---|---|---|
| `ML-DSA-44` | NIST category 2 | 1312 bytes | 2420 bytes |
| `ML-DSA-65` | NIST category 3 (recommended) | 1952 bytes | 3309 bytes |
| `ML-DSA-87` | NIST category 5 | 2592 bytes | 4627 bytes |

**1. Create the key pair** (needs Go 1.27+):
```bash
go run ./cmd/tasks/genkey                            # ML-DSA-65, written to the current directory
go run ./cmd/tasks/genkey -alg ML-DSA-87 -out ./keys # another algorithm or directory
```
It writes `mldsa_private.jwk.json` (mode `0600`) and `mldsa_public.jwk.json` and prints the `kid`. It refuses to overwrite existing files. `*.jwk.json` is in `.gitignore`.

The files are JWKs with key type `AKP` (RFC 9964). The private one holds the 32-byte seed in `priv`; the public one only has `pub`:
```json
{"use":"sig","kty":"AKP","kid":"Xq3…","alg":"ML-DSA-65","pub":"q1Vh…","priv":"3Jf9…"}
```

**2. Store the private key** in your secret manager (or encrypt it with go-helper `crypts`), then delete the local file. Never commit it.

**3. Load it at startup** (when the service uses `NewJwk`):
```go
key, err := token_generator.ParseJwkKey(privateJSON) // alg and kid come from the JWK
err = keys.Add(key)
err = keys.SetActive(key.Kid)
```
A backend that only verifies loads the public JWK (or `/.well-known/jwks.json`) with `ParseJwkKey` and `Add`, without `SetActive`.

### Things to know before switching to ML-DSA
- **Token size.** An `ML-DSA-65` token is about 5 KB, against about 1 KB with `ES256` or `HS512`. A single cookie is limited to 4 KB, and many proxies cap headers at 8 KB.
- **Every verifier must support ML-DSA.** Hasura and other JWT libraries may not understand `alg: ML-DSA-65` or key type `AKP` yet. golang-jwt doesn't support it on its own; importing go-helper's `token_generator` registers the signing methods.
- **Migration is a normal key rotation.** Add and activate the ML-DSA key, keep the old key until its refresh tokens expire, then remove it.

---

## 🧱 SQL Injection Protection

Three rules apply to every repository. The helpers live in `helpers/database.go`.

### 1. Bind every value
Pass request input as a `?` parameter, never with `fmt.Sprintf` or string concatenation:

```go
db.Where("username LIKE ? OR email LIKE ?", search, search)   // ok
db.Where(fmt.Sprintf("username = '%s'", input))               // injectable
```

`fmt.Sprintf` is only acceptable for identifiers that come from code, such as `models.Locations{}.TableName()`.

### 2. Allowlist `order_by`
`ORDER BY` cannot be bound as a parameter, so request input must never reach `db.Order()` or the paginator's `OrderBy` directly. Every list endpoint runs it through `helpers.SafeOrderBy` with that module's allowlist:

```go
var orderByColumns = []string{"id", "name", "created_at", "updated_at"}   // in requests.go

OrderBy: []string{helpers.SafeOrderBy(filter.OrderBy, orderByColumns)},
```

- Accepted: `column`, `column asc` or `column desc` (case-insensitive).
- Anything else (an unknown column, extra tokens, quotes, functions, a sub-query) falls back to `created_at desc` (`helpers.DefaultOrderBy`).
- Never allowlist secret columns such as `password`, because sorting by a column leaks information about its values.

| Endpoint | Allowed `order_by` columns |
|---|---|
| users | id, username, email, status, created_at, updated_at |
| roles | id, role_type, role_name, created_at, updated_at |
| notifications | id, notification_type, action, subject, status, created_at, updated_at |
| security_cameras | id, user_id, name, created_at, updated_at |
| calendar_managements | id, country_id, dates, status, created_at, updated_at |
| locations | id, code, name, complete_name, parent_id, level_id, status, created_at, updated_at (direction in `order`) |
| location levels | id, name, status, created_at, updated_at (direction in `order`) |
| file_managements, storages | none: always `id desc`, and `order_by` is not read |

### 3. Never return raw database errors
Driver errors name tables, columns and SQL fragments, and an attacker can use that to refine an injection. Handle the expected case first, then hand everything else to `helpers.DBError`. It logs the real error with the caller's file and line, and returns `failed to run query on database`:

```go
if errors.Is(err, gorm.ErrRecordNotFound) {
    return nil, true, nil
} else if err != nil {
    return nil, false, helpers.DBError(err)
}
```

To debug a failed query, look in the server log for lines starting with `error database:`.

---

## 📦 File Uploads (storages)
`POST /storages/upload` (multipart) and `GET /ws/storages/upload` (WebSocket) share the same rules, in `modules/storages/upload_rules.go`:

- **The content decides the type.** The MIME type and the stored extension are sniffed from the file's bytes (`storages.DetectContentType` in go-helper), never taken from the client. A file named `photo.jpg` that is really HTML is treated as HTML.
- **Allowlist.** Images (jpeg, png, gif, webp), PDF, plain text/CSV, Office Open XML (docx, xlsx, pptx), OpenDocument, audio and video. Anything else is rejected with `file_not_allowed`, including legacy `.doc/.xls/.ppt`, SVG, HTML, archives and executables. To accept another type, add it to `allowedMimes`. Each file type narrows this further (see below).
- **Limits.** `UPLOAD_MAX_FILE_MB` (default 8) per file and `UPLOAD_MAX_FILES` (default 10) per request. The whole body is capped too (413 `request_too_large`). WebSocket uploads use `WS_UPLOAD_MAX_FILE_MB`.
- **All or nothing.** Every file is checked before anything is written. If one file or the DB insert fails, the files already written are removed.
- **Visibility** decides who can read a file. See below.
- **Images** are checked against a 40 MP limit before decoding (decompression bombs), and multipart image uploads are re-encoded to JPEG.
- **Storage path.** `LOCAL_STORAGE_PATH=/data/storages` is outside the source tree on purpose, so the file watcher, `swag` and `go ... ./...` never pick up uploaded files. Don't point it back inside the repo.

### File types and visibility
`file_types` must be one of the fixed types in `modules/storages/file_types.go`. Unknown values are rejected with `invalid_file_type`. The type limits which content is accepted and sets the record's `visibility`. The client can't choose visibility.

| file_type | accepts | visibility | shareable |
|---|---|---|---|
| `documents` | PDF, text/CSV, Office Open XML, OpenDocument | private | yes |
| `attachments` | anything in the allowlist | private | yes |
| `media` | audio, video | private | yes |
| `avatars` | images | internal | no |
| `logos` | images | public | no |
| `products` | images | public | no |

| visibility | who can read |
|---|---|
| `private` | owner only |
| `shared` | owner, plus **logged-in** users who have the share link |
| `internal` | any logged-in user |
| `public` | anyone, no login |

- **Copied at upload.** Visibility is stored on the record (`storages.visibility`), so changing a rule only affects new uploads. Records from before this change, and records with an old free-form type, are `private`. Transcoded copies take the source's visibility; a `shared` source gives a `private` copy.
- **Sharing.** `POST /storages/{id}/share` (owner, private file of a shareable type) sets `shared` and returns `share_token` and `share_path` (`/shared/storages/{token}/content`). Sharing a shared file returns its current link. `DELETE /storages/{id}/share` goes back to `private`, and old links return 404. The token is never included in detail or list responses.
- **Logged-in routes.** `GET /storages/{id}` and `/storages/{id}/content` work for the owner and, for `internal`/`public` files, for any logged-in user. `shared` files open by id for the owner only, and for others only through the link. `GET /storages` lists only your own files (`?visibility=` filters).
- **No-login routes.** `/public/storages/{public_id}/content` and the resize route `/storages/{public_id}/{method}/{size}` serve `public` files only, with `Cache-Control: public`. `public_id` is returned on public records. It is `<id base36>.<HMAC>`, keyed by `KEY_RANDOM_IMAGE`, so it can't be forged or enumerated. Changing the key breaks existing public URLs. The old "encrypted id" in the resize route is gone: it used a public key (`sha256("")`) with a fixed nonce, so anyone could forge it.
- **Errors.** Everything a caller may not read returns 404, so ids can't be probed. The share and shared routes go through `authorized`, so roles need RBAC policies for `/storages/{id}/share` (POST, DELETE) and `/shared/storages/{token}/content` (GET).
- **Schema.** `V6__storages_visibility.sql` in the `database-migration` repo adds `visibility` and `share_token`.
- **Later.** When users belong to companies, `shared` can be limited to the owner's company without adding a new level.

### Upload security TODO
- [ ] **Malware scanning (ClamAV).** Add an `UploadHook` that saves new records as pending and marks them active only after `clamd` reports clean. Infected files should be deleted and flagged. The storages read paths (`canRead`, `GetPublic`, `GetByShareToken`) already refuse non-active records. Until then, macro documents that sniff as docx (`.docm`) are accepted. The `clamav` container is tracked in the main-project README ("Upload storage security TODO").
- [ ] **Per-user rate limit for multipart uploads.** WebSocket uploads already get a concurrency slot per user (`WS_UPLOAD_MAX_CONCURRENT`); multipart has none.
- [ ] **Orphans on S3/GCS.** `removeStoredFiles` can only delete local files and only logs for buckets. Add a delete call to go-helper, or a bucket lifecycle rule for objects with no DB record.
- [ ] **Fix old image records** (optional). Multipart images uploaded before go-helper v1.8.2 are JPEG on disk but recorded as `image/png`/`image/gif`:
  ```sql
  UPDATE storages SET mime = 'image/jpeg' WHERE filename LIKE '%.jpg' AND mime IN ('image/png', 'image/gif');
  ```
- [ ] **Review the allowlist** once scanning is in place, if a feature needs legacy Office files or other types.
- [ ] **Failing checks unrelated to uploads.** `go test ./...` fails `go vet`'s non-constant format string check in `modules/hasura`, `tasks`, `cmd/tasks` and `pkg/keycloaks`. `configs` tests need a live Redis.

---

## 📚 Recommended Features to Learn (TODO)
To further elevate this project, here are the recommended features and patterns to explore:

- [ ] **Circuit Breaker Pattern**: Implement `gobreaker` or similar to handle external service failures gracefully.
- [ ] **OpenTelemetry**: Integrate tracing and metrics for better observability (Prometheus/Grafana).
- [ ] **gRPC Support**: Implement high-performance RPC communication using Protocol Buffers.
- [ ] **API Documentation**: Auto-generate Swagger/OpenAPI documentation using `swag`.

---

## 📄 License
This project is licensed under the MIT License - see the [LICENSE](LICENSE) file for details.
