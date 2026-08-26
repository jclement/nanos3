# nanos3

A tiny, single-binary, S3-compatible object store with a live web dashboard.
No external services, no database, no control plane — objects are plain files
on disk that you can `ls`, and everything nanos3 knows lives in one directory.

Start it with a directory and nothing else:

```sh
nanos3 --data /srv/nanos3
```

```
  ┌────────────────────────────────────────┐
  │  nanos3 is ready.                      │
  │                                        │
  │    http://localhost:9000/admin         │
  │    password: yc2xi-x624v-4sgak-j8qym   │
  │                                        │
  │  Stored in /srv/nanos3/.nanos3         │
  │  Print it again with --show-password.  │
  └────────────────────────────────────────┘
```

Open the dashboard, create a bucket, and it hands you a read-write and a
read-only key. Point any S3 client at it with path-style addressing:

```sh
rclone lsf :s3:photos \
  --s3-provider Other \
  --s3-endpoint http://localhost:9000 \
  --s3-access-key-id NANO… \
  --s3-secret-access-key … \
  --s3-force-path-style
```

The object store core is shared with [picos3](https://github.com/jclement/picos3),
which serves a single flag-configured bucket and has no UI at all. Use picos3
when the deployment should be entirely declarative; use nanos3 when you want
several buckets and somewhere to manage them.

## The dashboard

`/admin` is the whole interface, and it is the only way to create a bucket or
mint a key — a leaked S3 credential cannot add or remove buckets.

- **Live.** Figures refresh on their own, and the log viewer tails the process
  as it runs — no hunting for the terminal it was started from.
- **Per bucket:** object count, size against its quota, trash held under
  retention, multipart uploads in flight, and every access key with when it was
  last used.
- **Editable live:** append-only, size cap and retention are per bucket and
  take effect without a restart.
- Sign-in is rate limited, sessions live in memory only, and the page loads
  nothing from the network — htmx is vendored into the binary and the
  Content-Security-Policy forbids every external origin. Every control is a
  real form posting to a real endpoint, so it works with JavaScript disabled
  (minus the live layer).

## Install

```sh
# Homebrew
brew install jclement/tap/nanos3

# Docker
docker run -p 9000:9000 -v nanos3-data:/data ghcr.io/jclement/nanos3:latest

# Go
go install github.com/jclement/nanos3@latest
```

Or grab a binary from the [releases page](https://github.com/jclement/nanos3/releases).

## Configuration

Every flag has a matching `NANOS3_*` environment variable; flags win. All of it
is optional except, in practice, `--data`.

| Flag | Env | Default | Meaning |
|---|---|---|---|
| `--data` | `NANOS3_DATA` | `./data` | Storage directory. Buckets, keys and configuration all live here |
| `--listen` | `NANOS3_LISTEN` | `:9000` | Listen address |
| `--admin-password` | `NANOS3_ADMIN_PASSWORD` | *(generated)* | Dashboard password. Generated and stored on first run if unset |
| | `NANOS3_MASTER_KEY` | *(generated)* | The key every S3 secret derives from, as hex or base64 (≥32 bytes). Stored in the data directory when unset |
| `--show-password` | | | Print the stored admin password and exit |
| `--metrics` | `NANOS3_METRICS` | off | Serve unauthenticated Prometheus metrics at `/metrics` |
| `--region` | `NANOS3_REGION` | `earth-1` | Region reported to clients (any region signs OK) |
| `--scrub-interval` | `NANOS3_SCRUB_INTERVAL` | `0` (off) | Periodically re-read every object and verify its checksum, e.g. `24h` |
| `--multipart-ttl` | `NANOS3_MULTIPART_TTL` | `7d` | Auto-abort multipart uploads idle this long (`0` = never) |
| `--acme-host` | `NANOS3_ACME_HOST` | | Public hostname: fetch/renew Let's Encrypt certs automatically, listen on :443 (+ :80 for challenges) |
| `--acme-email` | `NANOS3_ACME_EMAIL` | | Contact email for Let's Encrypt |
| `--tailscale-tls` | `NANOS3_TAILSCALE_TLS` | off | Serve HTTPS with this node's `ts.net` cert, fetched from the local tailscaled |
| `--tailscale-socket` | `NANOS3_TAILSCALE_SOCKET` | platform default | tailscaled LocalAPI socket path override |
| `--tls-cert` / `--tls-key` | `NANOS3_TLS_CERT` / `_KEY` | | Serve HTTPS with your own certs |
| `--hostname` | `NANOS3_HOSTNAME` | | Public hostname; a `*.ts.net` name serves TLS from Tailscale, anything else from Let's Encrypt |
| `--ip-headers` | `NANOS3_IP_HEADERS` | | Forwarding headers to read the client address from, e.g. `CF-Connecting-IP`. Empty ignores them all |
| `--public-host` | `NANOS3_PUBLIC_HOST` | *(autodetected)* | Base URL clients use, e.g. `https://s3.example.com`; shown in the dashboard's connection snippets |
| `--log-level` | `NANOS3_LOG_LEVEL` | `info` | `debug` logs canonical requests on signature mismatches |

Everything above is also editable in the dashboard and stored in
`.nanos3/config.json`, so a bare `nanos3 --data <dir>` can be configured
entirely from the browser. A flag or environment variable that *is* set wins
for that run and shows in the dashboard as pinned, with the name you would have
to change it under — an explicitly declared container stays declarative.

These three are **defaults for newly created buckets**, prefilled into the
create form. Each bucket then owns its own copy, editable in the dashboard:

| Flag | Env | Default | Meaning |
|---|---|---|---|
| `--append-only` | `NANOS3_APPEND_ONLY` | off | Refuse overwrites and deletes of existing objects |
| `--max-size` | `NANOS3_MAX_SIZE` | `0` (unlimited) | Size cap (live + trash + multipart parts), e.g. `50GB`, `1TiB` |
| `--retain` | `NANOS3_RETAIN` | `0` (off) | Soft-delete window, e.g. `30d` |

`--append-only` with `--max-size` makes a bucket a ransomware-resistant backup
target: a leaked key can add data but can never destroy what is already there.
`--retain 30d` is the softer variant — normal S3 semantics, but every delete or
overwrite parks the previous version in a browsable `trash/` tree for 30 days.

## How credentials work

Secrets are never stored. Every S3 secret is derived on demand:

```
secret = base64url(HMAC-SHA256(master.key, "nanos3-s3-secret\0" + accessKeyID))
```

SigV4 requires the server to recompute the signature from the raw secret, so a
secret cannot be stored hashed the way a password can. Deriving instead of
storing gets the useful half of that anyway:

- `.nanos3/config.json` holds bucket settings and access key **IDs** only. It
  contains nothing sensitive and is safe to back up, diff or commit.
- `.nanos3/master.key` (32 random bytes, mode 0600) is the one secret in the
  installation. Supply it yourself with `NANOS3_MASTER_KEY` and nanos3 writes no
  key file at all — for a read-only container filesystem, or a systemd unit
  taking the value from a credential store.
- A lost secret can be re-derived and shown again in the dashboard, so a key is
  never stranded.
- **Losing `master.key` invalidates every key at once.** That is the intended
  blast radius; back it up separately from the data.

The same key signs dashboard session cookies, under a different HMAC context.
The admin password is deliberately *not* part of this tree: a typed password
carries far less entropy than 32 random bytes, and rooting key derivation in it
would make `config.json` brute-forceable and tie password rotation to
invalidating every bucket key. It is stored in the clear next to `master.key`,
which is honest — anyone who can read one can read the other and derive every
credential anyway, so hashing it would protect nothing while making a forgotten
password unrecoverable.

Keys are scoped to exactly one bucket. A credential for `photos` gets
`NoSuchBucket` for every other bucket — including from `ListBuckets`, which
reports only the bucket the key can reach — so one instance can serve several
untrusting clients. To rotate: add a key, move the client onto it, then revoke
the old one. Both work in between, so the bucket is never unreachable. Revoking
is immediate; the next request gets `InvalidAccessKeyId`.

## What's implemented

- **Auth**: SigV4 header auth, presigned URLs, and the signed/unsigned
  `aws-chunked` streaming payload variants, including signed-trailer
  verification. Any region is accepted; the service must be `s3`. Payload
  `x-amz-content-sha256`, applicable `Content-MD5`, and
  `x-amz-checksum-{crc32,crc32c,crc64nvme,sha1,sha256}` (header or trailer)
  are all verified when supplied.
- **Objects**: PUT / GET (Range, conditional requests, `response-*` overrides)
  / HEAD / DELETE, CopyObject, batch delete (`POST ?delete`), conditional PUT
  (`If-None-Match: *`, `If-Match`), standard HTTP metadata, and `x-amz-meta-*`.
  ETags are real MD5s (multipart: `md5-of-md5s-N`), so client-side integrity
  checks work.
- **Multipart**: create / upload part / UploadPartCopy (with ranges) /
  complete / abort / paginated list parts / paginated list uploads, including
  full-object and composite additional-checksum flows.
- **Listings**: ListObjectsV2 (continuation tokens, delimiters,
  `encoding-type=url`), ListObjects v1, ListObjectVersions (returns `null`
  version IDs, paginates with version markers, and `DELETE ?versionId=null`
  works).
- **Bucket**: HeadBucket, GetBucketLocation, GetBucketVersioning,
  ListBuckets, idempotent CreateBucket, plus correct "not configured"
  responses for lifecycle / CORS / tagging / policy / encryption /
  object-lock / replication queries so SDK probes don't trip.
- Path-style **and** virtual-host-style addressing (`bucket.host`).
- `GET /healthz` liveness endpoint (no auth).
- Graceful shutdown, request logging, TLS three ways: your own certs,
  automatic Let's Encrypt (`--acme-host`), or Tailscale node certs
  (`--tailscale-tls`).

Tested against rclone (including multipart uploads, server-side copy, and batch
delete), the AWS SDKs' signing modes, and
[SnapSiphon](https://github.com/jclement/SnapSiphon).

## Metrics

`--metrics` serves Prometheus text format at `/metrics`: requests by method,
status classes, auth failures, bytes in/out, and per-bucket gauges for live,
trash and multipart bytes, object counts, size caps and scrub results. All O(1)
reads — no tree walks.

The endpoint is **unauthenticated**, and its gauges are labelled by bucket, so
it reveals your bucket names and volumes to anyone who can reach it. Leave it
off unless the port is on a private network. Everything it reports is also on
the dashboard, which is not public.

## Access keys and roles

Creating a bucket mints **no credentials**. Add keys afterwards, one per client,
scoped to what that client actually does:

| Role | May |
|---|---|
| `rw` | read, write, overwrite, delete |
| `append` | read, and create objects that do not exist yet — never replace or delete one |
| `ro` | `GET` and `HEAD` |

`append` is the one worth reaching for on a backup target: an agent holding that
key cannot destroy what it already wrote, even if the machine running it is
compromised. It is enforced on every write path, including `CopyObject`,
multipart completion, and the `POST /?delete` batch endpoint.

That is a property of the **credential**. The bucket's own `appendOnly` setting
is a property of the **data**: it refuses every overwrite and delete regardless
of which key asks, so it survives a stolen read-write key. The two compose, and
for anything ransomware should not be able to reach, set both.

Secrets are derived from the master key rather than stored, so a key's secret
can be revealed again in the dashboard instead of being lost at creation.

## Building the dashboard

`/admin` is a React + Tailwind single-page app talking to a JSON API at
`/admin/api/v1`. Both are served by the same binary from the same origin — the
SPA is compiled into it with `//go:embed`, so distribution is still one file
with no runtime dependencies. Only the *build* gained a step.

```sh
mise run dev     # Vite hot-reloads React, air rebuilds and restarts Go
mise run build   # builds the bundle, then embeds it in the binary
```

`mise run dev` prints a Vite URL — open that one, not the Go port: the Go
process serves whatever bundle was last built, which during development is
stale by design.

## Deploying on a tailnet (Tailscale + TLS)

```sh
nanos3 --data /srv/nanos3 --tailscale-tls
```

nanos3 asks the local `tailscaled` for the node's `ts.net` certificate the way
Caddy does, listens on `:443`, and lets tailscaled handle renewal. The
dashboard and the S3 API are then both reachable only from your tailnet, over
real TLS, with no ports open to the internet.

See [examples/tailscale/](examples/tailscale/) for a Compose stack with a
Tailscale sidecar (or [examples/tailscale-serve/](examples/tailscale-serve/) to
let `tailscale serve` terminate TLS instead), [examples/systemd/](examples/systemd/) for a hardened unit,
and [examples/launchd/](examples/launchd/) for a Mac mini in a closet.

## Running behind a reverse proxy / Cloudflare Tunnel

Works as-is, including SigV4 streaming-chunked uploads: the `aws-chunked`
framing lives inside the request body, so proxies pass it through untouched,
and nanos3 only canonicalizes the headers the client actually signed — headers
a proxy adds (`CF-*`, `X-Forwarded-*`) don't affect verification. The `Host`
header must reach nanos3 unmodified. Note that Cloudflare proxies cap request
body size (100 MB on free plans), so very large uploads need a
multipart-capable client or higher limits.

One thing does need configuring. With TLS terminated upstream every request
arrives from the proxy, so without help nanos3 would attribute them all to one
address — putting every visitor into a single admin-login rate-limit bucket and
dropping the `Secure` flag from the dashboard session cookie. Name the header
your proxy sets:

```sh
nanos3 --data /srv/nanos3 --ip-headers CF-Connecting-IP
```

Setting this is a statement that **nanos3 is reachable only through that
proxy**. Anyone who can open a connection directly can forge the header, and
the address it yields is what gates admin login rate limiting — so bind to a
private network, publish no ports, or firewall the listener. It is off by
default and every such header is ignored until you name one.

The Settings page has a **This connection** panel showing the address nanos3
resolved for you and which header it came from, so you can confirm the setup
rather than guess at it.

See [examples/cloudflared/](examples/cloudflared/) for a Cloudflare Tunnel
stack and [examples/tailscale-serve/](examples/tailscale-serve/) for the
`tailscale serve` equivalent — both with no ports published at all.

The dashboard needs one extra thing from a proxy: **do not buffer responses**,
or the live event stream will arrive in one lump when you close the tab. nanos3
sets `X-Accel-Buffering: no`, which nginx honours; other proxies may need
telling.

## Deliberately out of scope

No S3-API bucket management (buckets are created and deleted in the dashboard),
no S3-API versioning (use retention instead; the version history in `trash/` is
filesystem-level, not exposed through the API), no ACL/policy/tag enforcement
beyond the read-write / append-only / read-only split, no website hosting, no notifications,
no multi-user admin. Mutating an unsupported feature returns `NotImplemented`;
it is never accepted and silently discarded.

Keys map to file paths, so `a` and `a/b` can't both exist, keys ending in `/`
(zero-byte "folder markers") are rejected, and backslashes are rejected for
identical safe behaviour on Windows. On Windows, object keys containing
characters NTFS forbids (`:`, `"`, `<`, `>`, `|`, `?`, `*`) cannot be stored,
and the filesystem remains case-insensitive.

nanos3 scales to exactly one machine. There is no clustering and no replication.

## Storage layout

```
<data>/
  .nanos3/config.json   bucket settings and access key IDs — no secrets
  .nanos3/master.key    the one secret; every S3 secret derives from it
  .nanos3/admin-password   the dashboard password, mode 0600
  .nanos3/acme/         cached Let's Encrypt certificates (with --acme-host)
  <bucket>/
    data/    objects at their key paths — browsable with plain tools
    meta/    sidecar JSON (content type, etag, md5) mirroring the key tree
    trash/   soft-deleted versions: trash/<key>/<timestamp>.data (with retention)
    tmp/     in-flight uploads and multipart parts
```

Object data and metadata are staged, synchronized, and committed under one
visibility lock. A small journal in `tmp/` finishes any interrupted two-file
commit before the server starts, so a crash cannot expose a partial object or
mismatched ETag.

Bucket names cannot begin with a dot, so `.nanos3` can never collide with one.
`admin`, `metrics` and `healthz` are refused as bucket names because they would
shadow nanos3's own paths.

To restore a soft-deleted object by hand, move both its timestamp-matched
`.data` and `.meta` files back to the corresponding `data/` and `meta/` paths
while nanos3 is stopped.

## Development

```sh
mise run setup      # zero to runnable
mise run dev        # hot reload: Vite for React, air for Go (open the Vite URL)
mise run dev:seed   # fill it with buckets and traffic to look at
mise run check      # lint + tests, the gate before calling anything done
```

See [DESIGN.md](DESIGN.md) for the architecture and the reasoning behind it.

## Releasing

`mise run release` bumps and pushes a tag; GitHub Actions runs goreleaser,
which publishes binaries to GitHub Releases, a formula to
`jclement/homebrew-tap`, and multi-arch images to `ghcr.io/jclement/nanos3`.
Requires a `HOMEBREW_TAP_TOKEN` repo secret (fine-grained PAT, contents:write
on the tap repo).

## License

MIT
