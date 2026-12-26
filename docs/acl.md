# Access Control Lists (ACL)

ts-restic-server provides fine-grained access control per identity and repository path. Without a configured ACL, all requests are allowed.

## Quick Start

```yaml
acl:
  default_role: deny
  rules:
    - paths: ["/server-a"]
      identities: ["server-a"]
      permission: full-access
    - paths: ["/"]
      identities: ["*"]
      permission: read-only
```

With this configuration, only the host `server-a` has full access to `/server-a`. All other clients get read-only access to all repositories.

## Concepts

### Identities

Each incoming request is associated with a list of **identities**. These vary by mode:

| Mode | Identities | Example |
|---|---|---|
| Tailscale (WhoIs) | All Tailscale IPs of the node (IPv4 and IPv6), FQDN, short hostname, login name, tags | `["100.64.0.1", "fd7a:115c:a1e0::1", "server.zuul-vibes.ts.net", "server", "alice@example.com", "tag:backup"]` |
| Plain (with rDNS) | IP, FQDN | `["10.0.0.5", "nas.home.arpa"]` |
| Plain (no PTR record) | IP only | `["10.0.0.5"]` |
| Failed lookup (both modes) | IP and `?`, see [Failed Lookups](#failed-lookups) | `["10.0.0.5", "?"]` |

An ACL rule matches when **any** identity of the request matches **any** identity of the rule (N:M matching).

### Permissions

There are four permission levels (ascending):

| Permission | Read | Write | Delete |
|---|---|---|---|
| `deny` | - | - | - |
| `read-only` | yes | - | - |
| `append-only` | yes | yes | - |
| `full-access` | yes | yes | yes |

**Operations and HTTP methods:**

| Operation | HTTP Methods | Minimum Permission |
|---|---|---|
| Read | `GET`, `HEAD` | `read-only` |
| Write | `POST`, `PUT`, `PATCH`, `DELETE /locks/*` | `append-only` |
| Delete | `DELETE` (blobs) | `full-access` |
| Delete a repository | `DELETE` (repository path) | `full-access`, also on every rule path below it |

Lock deletion (`DELETE /locks/*`) is treated as a write operation, not a delete. This allows append-only clients to manage their own locks.

Writing the repository config (`POST /config`) is a write only while the repository has no config. Replacing an existing config needs `full-access`, because a replaced config makes the repository unreadable.

The same holds for blobs: with `append-only`, an upload never replaces an existing blob. The server answers `200` and keeps the stored one. The only exception is a blob whose content does not match its name (restic uses the SHA-256 of the content), such as the rest of an aborted upload; an append-only client can replace it on S3, WebDAV, rclone and memory. Filesystem, SMB and NFS never leave such a rest and never replace a blob for any client.

Deleting a repository removes everything below its path. It is refused if a rule gives the client less than `full-access` on a path further down, so `full-access` on `/team` is not enough to delete `/team` when `/team/archive` is `append-only`.

### Path Matching

Rule paths match on segment boundaries as a prefix:

- `/server-a` matches `/server-a` and `/server-a/sub/path`
- `/server-a` does **not** match `/server-ab` (no segment boundary)
- `/` matches everything

Some storage opens the same directory under several spellings: SMB shares and the usual macOS and Windows file systems ignore letter case, some ignore the Unicode form, and NTFS ignores trailing dots and spaces and everything after a colon. The server therefore evaluates the rules twice, for the path as it was sent and for a form without these differences, and the lower permission counts. A different spelling never gives more access than the rules intend:

- With `deny` on `/private`, `/Private` is denied too.
- `full-access` on `/Host-A` does not extend to `/host-a`.
- A path segment that looks like a Windows short name (`PRIVAT~1`) could be any repository next to it. Unless a rule names it, it gets the lowest permission of all rules at that place.

A rule that can never match a request stops the server at startup: an empty path, a path with `.`, `..`, `\`, a wildcard or a segment inside a repository (such as `/host/data`), an empty identity, a network (`10.0.0.0/8`) or a partial wildcard (`*.example.com`) as identity.

### Cascading

When multiple rules apply to a request:

1. **Deepest path wins**: A rule on `/server-a` takes precedence over a rule on `/`.
2. **Deny is absolute**: If a deny rule exists at the deepest matching level, access is denied regardless of other rules at the same level.
3. **Highest permission wins**: If no deny is present, the highest permission at the deepest matching level applies.
4. **Default role as fallback**: If no rule matches, `default_role` is used.

**Example:**

```yaml
acl:
  default_role: deny
  rules:
    - paths: ["/"]
      identities: ["*"]
      permission: read-only      # level 0: everyone can read
    - paths: ["/server-a"]
      identities: ["server-a"]
      permission: full-access    # level 1: server-a has full access
    - paths: ["/private"]
      identities: ["*"]
      permission: deny           # level 1: /private is locked
```

| Client | Path | Result | Reason |
|---|---|---|---|
| `server-a` | `/server-a` | `full-access` | Rule at level 1 matches |
| `server-a` | `/other` | `read-only` | Fallback to level 0 (`/`) |
| `server-b` | `/server-a` | `read-only` | Identity doesn't match at level 1, fallback to level 0 |
| `*` | `/private` | `deny` | Deny at level 1 |
| `server-x` | `/unknown` | `deny` | No rule matches, `default_role: deny` |

## Identity Resolution

### Tailscale Mode (`listen_mode: tailscale`) — WhoIs

In Tailscale mode, identities are resolved via the **Tailscale WhoIs API** (`tsnet.Server.LocalClient().WhoIs()`). This provides significantly more information than rDNS:

- **IP** — Tailscale IP (e.g. `100.64.0.1`)
- **FQDN** — Tailscale hostname (e.g. `server.zuul-vibes.ts.net`)
- **Short hostname** — ComputedName of the node (e.g. `server`)
- **Login name** — Tailscale user (e.g. `alice@example.com`)
- **Tags** — Tailscale ACL tags (e.g. `tag:server`, `tag:backup`)

This enables rules based on tags and users:

```yaml
rules:
  - paths: ["/tagged-servers"]
    identities: ["tag:server"]
    permission: full-access
  - paths: ["/alice-backup"]
    identities: ["alice@example.com"]
    permission: full-access
```

If `LocalClient()` fails, the system automatically falls back to rDNS via MagicDNS.

### Plain Mode (`listen_mode: plain`)

- rDNS queries go to the **system DNS** or a configured `dns_server`
- Resolution yields the FQDN (e.g. `nas.home.arpa`)
- **No** short hostname (ambiguous in plain mode)

### Graceful Degradation

If the client has no PTR record (NXDOMAIN) or is not a Tailscale peer, only the IP is used as identity. The server does not reject the request — ACL rules are evaluated with the IP as the sole identity.

### Failed Lookups

If a WhoIs or rDNS lookup fails (timeout, server error), the server does not know which names the client has. It then evaluates the rules with the IP, and rules on names, logins and tags count only where they give less: a `deny` for `tag:untrusted` applies to every client whose lookup failed, a `full-access` for `server-a` to none. In Tailscale mode this includes rules on the other address of the node (IPv4 or IPv6). Such a client has the additional identity `?` in the logs. A client that closes its connection does not cancel the lookup.

### Cache

Identity results (WhoIs and rDNS) are cached to avoid repeated lookups per request:

- **Default TTL:** 600 seconds (10 minutes)
- **Negative results** (no PTR record, failed lookups) are also cached
- TTL is configurable via `rdns_cache_ttl`

## Configuration

### Full Reference

```yaml
acl:
  default_role: deny              # fallback permission when no rule matches
  dns_server: ""                  # custom DNS server for rDNS (host:port)
  rdns_cache_ttl: 600             # cache TTL in seconds (default: 600)
  trusted_proxies:                # CIDRs of trusted reverse proxies
    - 10.0.0.0/8
  rules:
    - paths: ["/server-a"]
      identities: ["server-a"]
      permission: full-access
```

### Config Options

| Option | Type | Default | Description |
|---|---|---|---|
| `default_role` | string | (required) | `deny`, `read-only`, `append-only`, or `full-access` |
| `dns_server` | string | `""` | Custom DNS server in `host:port` format. Empty = system DNS. In Tailscale mode, WhoIs is used (fallback: MagicDNS `100.100.100.100:53`). |
| `rdns_cache_ttl` | int | `600` | TTL for identity cache in seconds |
| `verbose_denials` | bool | `true` | Include identity details (path, operation, IP, hostname, user, tags) in denial response. Set to `false` for minimal response with only `error` and `request_id`. Server-side logging always includes full details regardless. |
| `trusted_proxies` | []string | `[]` | CIDR notations of trusted proxies for `X-Forwarded-For`. Use `/32` (IPv6: `/128`) for a single address; an address with a wider mask, such as `10.0.0.1/8`, is an error. |
| `rules` | []Rule | `[]` | List of ACL rules |

### Rule Options

| Option | Type | Description |
|---|---|---|
| `paths` | []string | Repository paths the rule applies to (prefix match) |
| `identities` | []string | Identities to match. `"*"` = all. Single addresses only, no networks. Letter case counts only in tags. |
| `permission` | string | `deny`, `read-only`, `append-only`, or `full-access` |

### Disabling ACL

The ACL is disabled when neither an `acl:` block nor `acl_file` is configured. Without ACL, all requests are allowed. An `acl:` block without `default_role`, even an empty one, is a startup error.

### Metrics Endpoint

With `metrics.acl_enabled: true`, `/-/metrics` needs `read-only` on the path `/-/metrics`. Rules on `/` cover it, a rule on `/-/metrics` itself is more specific.

## Trusted Proxies

When the server runs behind a reverse proxy (Nginx, Caddy, etc.), the client IP must be extracted from the `X-Forwarded-For` header. For this, the proxy IPs must be configured as `trusted_proxies`:

```yaml
acl:
  default_role: read-only
  trusted_proxies:
    - 10.0.0.0/8
    - 172.16.0.0/12
  rules: [...]
```

| Configuration | Behavior |
|---|---|
| Tailscale mode | Direct connection, no proxy headers, `trusted_proxies` is ignored |
| Plain, no `trusted_proxies` | Direct connection, `X-Forwarded-For` is ignored |
| Plain, with `trusted_proxies` | Only the specified CIDRs are trusted as proxies |

## Examples

### Tailscale: One Repo per Host

Each Tailscale host gets its own repository with full access. All others can read.

```yaml
listen_mode: tailscale

acl:
  default_role: read-only
  rules:
    - paths: ["/server-a"]
      identities: ["server-a"]
      permission: full-access
    - paths: ["/server-b"]
      identities: ["server-b"]
      permission: full-access
    - paths: ["/laptop"]
      identities: ["laptop"]
      permission: full-access
```

### Tailscale: Tag-based Access

All nodes with the `tag:backup` tag get full access.

```yaml
listen_mode: tailscale

acl:
  default_role: deny
  rules:
    - paths: ["/"]
      identities: ["tag:backup"]
      permission: full-access
```

### Tailscale: User-based Access

Specific Tailscale users get access to dedicated repos.

```yaml
listen_mode: tailscale

acl:
  default_role: deny
  rules:
    - paths: ["/alice"]
      identities: ["alice@example.com"]
      permission: full-access
    - paths: ["/bob"]
      identities: ["bob@example.com"]
      permission: full-access
    - paths: ["/"]
      identities: ["*"]
      permission: read-only
```

### Tailscale: Shared Repo with FQDN

```yaml
listen_mode: tailscale

acl:
  default_role: deny
  rules:
    - paths: ["/team-backup"]
      identities:
        - "server-a.zuul-vibes.ts.net"
        - "server-b.zuul-vibes.ts.net"
      permission: full-access
    - paths: ["/team-backup"]
      identities: ["*"]
      permission: read-only
```

### Plain: IP-based with Reverse Proxy

```yaml
listen_mode: plain

acl:
  default_role: deny
  trusted_proxies:
    - 10.0.0.1/32
  rules:
    - paths: ["/nas"]
      identities: ["192.168.1.100"]
      permission: full-access
    - paths: ["/"]
      identities: ["*"]
      permission: read-only
```

### Plain: Hostname-based with Custom DNS

```yaml
listen_mode: plain

acl:
  default_role: deny
  dns_server: "192.168.1.1:53"
  rdns_cache_ttl: 300
  rules:
    - paths: ["/nas"]
      identities: ["nas.home.arpa"]
      permission: full-access
    - paths: ["/"]
      identities: ["*"]
      permission: read-only
```

### Append-Only Backup

Clients can write but not delete — ideal for ransomware protection:

```yaml
acl:
  default_role: deny
  rules:
    - paths: ["/"]
      identities: ["*"]
      permission: append-only
```

> **Note:** For global append-only mode without identity-based differentiation, you can alternatively set `append_only: true` at the top level. The ACL provides finer control per identity and path.

## rDNS Trust Model and Security Considerations

In **plain mode**, identity resolution relies on reverse DNS (PTR records), which is inherently unauthenticated. This has important security implications:

**Key assumptions:**

- rDNS responses are only as trustworthy as the DNS infrastructure between the server and the authoritative nameserver for the reverse zone
- PTR records for a given IP are controlled by the owner of that IP range, not the domain owner — an attacker controlling their own IP's PTR record can set it to any hostname
- DNS queries (port 53/UDP) are unencrypted and can be intercepted or manipulated on shared networks
- Cached results (default TTL: 600s) amplify the window of any successful spoofing attack

**Recommendations for production deployments:**

1. **Prefer Tailscale mode** for strong identity assurance (cryptographic verification via WhoIs API)
2. **Use IP-based ACL rules** when possible — these are immune to DNS manipulation
3. **Run a local encrypted DNS resolver** (e.g., `unbound` with DoT) and point `dns_server` to it
4. **Reduce `rdns_cache_ttl`** in sensitive environments to limit exposure windows

For a detailed threat analysis including attack scenarios and a DoT/DoH feasibility assessment, see [docs/security-rdns-spoofing.md](security-rdns-spoofing.md).

## Error Response on Access Denial

When a request is denied by the ACL, the server responds with `403 Forbidden` and a JSON body. The response detail level is controlled by `verbose_denials` (default: `true`).

### Verbose mode (`verbose_denials: true`, default)

Includes identity details for troubleshooting:

**Tailscale mode** (with WhoIs resolution):

```json
{
  "error": "access denied",
  "path": "/server-a",
  "operation": "write",
  "ip": "100.64.0.1",
  "hostname": "server.zuul-vibes.ts.net",
  "user": "alice@example.com",
  "tags": ["tag:backup"]
}
```

**Plain mode** (IP only):

```json
{
  "error": "access denied",
  "path": "/server-a",
  "operation": "write",
  "ip": "10.0.0.5"
}

```

### Minimal mode (`verbose_denials: false`)

Returns only the error message and request ID for log correlation:

```json
{
  "status": 403,
  "error": "access denied",
  "request_id": "abc123..."
}
```

Fields like `hostname`, `user`, and `tags` only appear when available through WhoIs resolution.

## Logging

### Access Log

The HTTP access log includes an `identities` field when identity resolution yielded more than just the IP (e.g. hostname, tags, user). When only the IP is available, the field is omitted.

### ACL Denied Log

On access denials, the ACL middleware logs an `acl denied` warning with `request_id`, `identities`, `repo_path`, `operation`, `method`, and `path`. The `request_id` enables correlation with the access log.

## Middleware Order

The request pipeline looks like this:

```text
Request → RepoPrefix → Recover → RequestID → Logger → RejectWebPages → Identity → ACL → AllowedHosts → Handler
```

1. **RepoPrefix** extracts the repo path prefix and rewrites the URL
2. **RejectWebPages** rejects API requests with which a web page writes or deletes through a browser: they would run with the identity of the machine that shows the page
3. **Identity** resolves the client IP via WhoIs (Tailscale) or rDNS (plain) and stores the identities in the context
4. **ACL** reads the identities from the context and checks against the rules
5. **AllowedHosts** rejects host names that are not in `allowed_hosts`, if that is set. Without it, a web page can read over plain HTTP through DNS rebinding

## Architecture

### Relevant Files

| File | Description |
|---|---|
| `internal/config/config.go` | `ACLConfig` struct, validation |
| `internal/acl/acl.go` | ACL engine: rule evaluation, path and identity matching |
| `internal/acl/acl_test.go` | Unit tests for the ACL engine |
| `internal/middleware/identity.go` | WhoIs and rDNS resolver, cache, identity middleware |
| `internal/middleware/acl.go` | ACL middleware: reads identities, enforces permissions, JSON error response |
| `internal/middleware/repoprefix.go` | Repository path of a request, check of rule paths |
| `internal/middleware/webpage.go` | `RejectWebPages` and `AllowedHosts` |
| `internal/middleware/logger.go` | HTTP access log with identity field |
| `internal/server/server.go` | Server struct with optional `*tsnet.Server` |
| `internal/server/listener.go` | Accepts external `*tsnet.Server` |
| `cmd/serve.go` | Wiring: tsnet creation, WhoIs adapter, `buildACLEngine`, `buildIPExtractor`, `buildIdentityMiddleware` |
