# ts-restic-server

Restic REST server (v1 + v2 API) in Go with pluggable storage backends and optional Tailscale listener.

## Build & Run

```bash
go build -o ts-restic-server .
./ts-restic-server serve                            # filesystem backend, :8880
./ts-restic-server serve --storage-backend memory   # in-memory backend
./ts-restic-server serve --listen-mode tailscale    # Tailscale TLS on :443
./ts-restic-server serve --config config.yaml       # custom config
```

## Docker

Multi-arch image (amd64 + arm64) at `ghcr.io/c-mueller/ts-restic-server`.

```bash
docker pull ghcr.io/c-mueller/ts-restic-server:latest
```

See `docs/docker.md` for Compose setup.

## Project Structure

- `main.go` — entry point, calls `cmd.Execute()`
- `cmd/root.go` — Cobra root command + Viper config init (config file discovery, read errors are fatal)
- `cmd/serve.go` — `serve` command: wires config, backend, logger, server; Tailscale startup gate + login watcher
- `cmd/init.go` — `init` command: one-shot Tailscale node registration (auth key never persists)
- `internal/config/` — Config structs, defaults, validation, config file discovery (`discover.go`)
- `internal/tsauth/` — Tailscale bootstrap: auth key resolution (flag/stdin/env/config), state check, serve startup decision, IPN wait loop
- `internal/server/server.go` — Server struct: Echo + logger + backend, Run/Shutdown
- `internal/server/listener.go` — Listener factory: plain TCP vs tsnet (TLS on :443)
- `internal/api/router.go` — Registers all Echo routes + middleware
- `internal/api/handler.go` — Handler struct (backend + logger refs)
- `internal/api/repo.go` — POST /?create=true, DELETE / (repo management)
- `internal/api/config_handler.go` — HEAD/GET/POST /config
- `internal/api/blob.go` — HEAD/GET/POST/DELETE /:type/:name
- `internal/api/list.go` — GET /:type/ (v1: string[], v2: {name,size}[])
- `internal/api/version.go` — API version negotiation (Accept header)
- `internal/apierror/` — Standardized HTTP error responses with request_id correlation
- `internal/buildinfo/` — Build version/commit/date from ldflags with Go VCS fallback; channel stable (release tag) or unstable
- `internal/metrics/` — Prometheus metrics (HTTP, ACL, storage, per-host); handler for /-/metrics
- `internal/middleware/requestid.go` — UUID per request, X-Request-ID header
- `internal/middleware/logger.go` — Zap structured request logging, identity field
- `internal/middleware/recover.go` — Panic recovery
- `internal/middleware/repoprefix.go` — Extracts repo path prefix, rewrites URL for routing
- `internal/middleware/identity.go` — WhoIs (Tailscale) and rDNS (plain) identity resolution, cache
- `internal/middleware/securityheaders.go` — HTTP security response headers (X-Content-Type-Options, etc.)
- `internal/middleware/webpage.go` — Rejects writing API requests sent by web pages; optional `allowed_hosts` check
- `internal/middleware/acl.go` — ACL middleware: enforces permissions, JSON error response
- `internal/acl/acl.go` — ACL engine: rule evaluation, path/identity matching, cascading
- `internal/acl/acl_test.go` — Unit tests for ACL engine
- `internal/storage/backend.go` — Backend interface
- `internal/storage/types.go` — BlobType, Blob struct, sentinel errors
- `internal/storage/chunkreader.go` — Chunked downloads for backends that share one connection (SMB, NFS)
- `internal/storage/memory/` — In-memory backend (configurable cap, sync.RWMutex)
- `internal/storage/filesystem/` — Filesystem backend (atomic writes, fsync, data/00-ff)
- `internal/storage/s3/` — S3 backend (aws-sdk-go-v2, custom endpoints, static creds)
- `internal/storage/webdav/` — WebDAV backend (gowebdav, Nextcloud/ownCloud/HiDrive/Box)
- `internal/storage/rclone/` — Rclone backend (HTTP client proxying to restic REST server)
- `internal/storage/smb/` — SMB/CIFS backend (go-smb2, pure Go, no OS mount)
- `internal/storage/instrumented/` — Prometheus-instrumented backend wrapper (latency, bytes, errors)
- `internal/storage/tracked/` — Stats-tracking backend wrapper (per-repo bytes/ops to SQLite)
- `internal/stats/` — SQLite-backed per-repository statistics store (WAL mode, concurrent-safe)
- `internal/ui/` — Web UI: server-side rendered dashboard, repo list, repo detail (Bootswatch darkly, embedded assets)
- `tests/integration/` — Integration tests (full restic lifecycle per backend)
- `docs/` — Documentation (Docker setup, testing, ACL, Tailscale/init)
- `.github/workflows/docker.yml` — Docker build + push (multi-arch, ghcr.io)
- `.github/workflows/test.yml` — CI: unit tests + integration test matrix

## Configuration

Priority: CLI flags > env vars (prefix `RESTIC_`, e.g. `RESTIC_STORAGE_BACKEND`) > config file (`--config`). Unknown keys are a startup error.

Without `--config`: first of `./config.yaml`, `./config.yml`, `/etc/ts-restic-server/config.yaml`, `/etc/ts-restic-server/config.yml`.

See `config.example.yaml` for all options.

## Key Design Decisions

- **Multi-repo**: URL path prefix (e.g. `/host/backup`) scopes storage per repo
- **Append-only**: DELETE on blobs returns 403, lock deletion stays allowed; existing config and intact blobs are never replaced
- **Memory backend**: shared quota across all repos, ErrQuotaExceeded on overflow
- **Filesystem**: atomic writes (temp + fsync + rename), optional data/00-ff sharding
- **S3**: supports custom endpoints (MinIO, Hetzner, etc.), static or chain credentials
- **WebDAV**: gowebdav client, flat structure per type (no data/00-ff sharding), Basic Auth
- **Rclone**: HTTP client proxying to `rclone serve restic` or any restic REST server
- **SMB/CIFS**: go-smb2 pure-Go client, NTLM auth, atomic writes via temp+rename, auto-reconnect
- **Tailscale**: tsnet ListenTLS on :443, state_dir for persistent keys, WhoIs identity resolution
- **Tailscale bootstrap**: `init` registers the node once; `serve` fails without state/key unless `interactive_login`; `auth_key` in config still works but warns (see `docs/tailscale.md`)
- **ACL engine**: per-identity + per-repo-path access control with cascading rules (deepest path wins); also evaluated on folded paths, the lower permission counts
- **Identity resolution**: Tailscale WhoIs (tags, user, hostname, IP) or rDNS (plain mode)
- **ACL denial**: JSON error response with requester identity; request_id for log correlation
- **Graceful shutdown**: configurable timeout (default 30s) prevents indefinite hangs on blocked requests
- **Metrics**: Prometheus endpoint at /-/metrics, optional Basic Auth, instrumented storage wrapper
- **Security headers**: X-Content-Type-Options, X-Frame-Options, etc. on all responses
- **Env var substitution**: `${VAR_NAME}` placeholders in config values, `--env-lenient` for optional vars
- **Statistics**: SQLite-backed per-repo traffic stats (bytes/ops), tracked storage wrapper, WAL mode
- **Web UI**: Server-side rendered at `/-/ui/`, Bootswatch darkly theme, all assets embedded via `//go:embed`

## Testing

```bash
# All tests (unit + integration)
go test ./...

# Unit tests only (skips integration)
go test -short ./...

# Integration tests (requires restic binary)
go test -v ./tests/integration/

# Single backend
go test -v -run TestMemoryBackend      ./tests/integration/
go test -v -run TestFilesystemBackend  ./tests/integration/
go test -v -run TestWebDAVBackend      ./tests/integration/
go test -v -run TestRcloneBackend      ./tests/integration/
go test -v -run TestS3Backend          ./tests/integration/  # requires Docker
```

Integration tests exercise the full restic lifecycle (init, backup, restore, verify, forget+prune) against each backend. Tests skip gracefully when prerequisites are missing (no restic binary, no Docker). See `docs/testing.md` for details.
