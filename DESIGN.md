# nanos3 — design

For someone changing it. [README.md](README.md) is for someone running it.

## What this is

An S3-compatible object store for one machine, several buckets, and one
operator. It exists because the two things people actually want from "S3 at
home" pull in opposite directions:

- A **backup target**: fully declarative, no mutable state, no web surface that
  could delete anything. That is [picos3](https://github.com/jclement/picos3) —
  one bucket, keys on the command line, no UI.
- A **place to put things**: several buckets, keys handed out and rotated over
  time, somewhere to see what is going on. That is nanos3.

They share an object-store core. nanos3 is that core plus a registry and a
dashboard, with single-bucket mode removed rather than made optional — a mode
flag would have meant every request path carrying a branch that is dead in
whichever deployment you actually have.

## Architecture

```
main.go                    flags, TLS selection, housekeeping goroutines
internal/store/            one bucket on disk: objects, metadata, trash, multipart
  store.go                 put/get/delete/list, crash-safe two-file commit
  multipart.go             multipart uploads and their durable parts
  maintenance.go           trash purge, stale-upload cleanup, checksum scrub
  stats.go                 per-store figures and the size histogram
internal/buckets/          the registry: what buckets exist and who may reach them
  config.go                config.json, master.key, secret derivation
  registry.go              live state: bucket set, open stores, key lookup
  password.go              the admin password
  parse.go                 "50GB" / "30d" — shared by flags and the dashboard form
internal/server/           HTTP: the S3 API and the dashboard
  server.go                routing, bucket resolution, S3 object/bucket handlers
  sigv4.go                 signature verification, credential resolution
  body.go                  aws-chunked streaming payloads and checksums
  xml.go                   S3 wire types
  stats.go                 request counters, cross-bucket aggregation, /metrics
  events.go                the SSE hub: live stats frames and the operation feed
  admin*.go                the dashboard: routing, sessions, views, templates, CSS
  admin.js, htmx.min.js    embedded; the page loads nothing from the network
```

Request flow for an S3 call:

```
ServeHTTP  ─ statusRecorder wraps the writer (status, bytes, Flush)
   route   ─ nanos3's own paths first (/healthz, /metrics, /admin)
           ─ virtualHostBucket: is this bucket.host addressing?
           ─ verifyRequest: SigV4, resolving the key through the registry
           ─ the key's bucket must match the requested one, or NoSuchBucket
           ─ bucketFor(name) -> bucketCtx{Server, name, store}
  bucketCtx.objectOp / bucketOp
           ─ metrics.record + the activity feed
```

`bucketCtx` embeds `*Server`, so handlers reach shared things (`b.log`,
`b.writeError`, `b.cfg`) unchanged while `b.st` and `b.name` are per-request.
That is what let the single-bucket handlers become multi-bucket ones without
rewriting them.

## Key decisions

**1. Secrets are derived, not stored.**
`secret = HMAC-SHA256(master.key, "nanos3-s3-secret\0" + accessKeyID)`.

SigV4 needs the raw secret on every request to recompute the signature, so the
password trick — store a hash, compare — is unavailable. Deriving gets the
useful part anyway: `config.json` holds only key IDs and is safe to back up or
commit, a lost secret is recoverable rather than stranded, and there is exactly
one file in the installation worth protecting. Revoking a key is deleting its
ID; there is no residue.

The cost is a single point of failure: lose `master.key` and every credential
dies at once. That is documented as the intended blast radius rather than
mitigated, because the alternative (per-key stored secrets) makes the config
file sensitive and buys nothing else.

**2. The admin password is not part of the derivation tree.**
It would have been tidy — one secret for everything. It is wrong: a typed
password has perhaps 50 bits of entropy against the key file's 256, so rooting
derivation in it would let anyone holding a `config.json` backup brute-force it
offline and derive every bucket credential. It would also make rotating the
password mean invalidating every key.

It *is* stored in the clear, next to `master.key`, mode 0600. Hashing it would
protect nothing — anyone who can read that directory can read the master key and
derive every credential regardless — while making `--show-password` impossible
and a forgotten password unrecoverable.

**3. Keys are scoped to one bucket.**
Not a policy language, not a grant matrix: a key belongs to a bucket and is
read-write or read-only. `ListBuckets` reports only the caller's own bucket, and
reaching another one returns `NoSuchBucket` rather than `AccessDenied`, so error
codes cannot be used to enumerate what exists. This is enough to hand a NAS a
key for `backups` without giving it `photos`, and stops well short of IAM.

**4. Buckets are managed only in the dashboard.**
`CreateBucket` over S3 is an idempotent success for a bucket that exists, and
`DeleteBucket` is refused. A leaked S3 key therefore cannot change the shape of
the installation, only the contents of its own bucket. It also means the
registry has exactly one writer, which is why its locking stays simple.

**5. Storage policy is per bucket and live.**
`appendOnly`, `maxSize` and `retain` live in `config.json` per bucket; the
command-line flags only seed the create form. Editing them calls
`store.SetOptions`, which writes three atomics — so a change takes effect
without a restart, and a write already in flight keeps the policy it started
under. That is the only defensible reading of a mid-upload change, and it is why
those three fields are atomics rather than plain fields behind the store mutex:
`maxSize` is consulted on every chunk written.

**6. The dashboard is server-rendered, with a live layer bolted on.**
Every control is a real `<form>` posting to a real endpoint. htmx (vendored,
~50 KB) upgrades those to in-place swaps by adding `hx-post`; handlers check the
`HX-Request` header and return either the whole document or just the `#main`
fragment, from the same template defined twice. With JavaScript off, everything
still works via POST-redirect-GET.

The live layer is additive on top: `/admin/events` is an SSE stream carrying a
`stats` frame every two seconds and an `op` frame per S3 request. The browser
patches numbers, bar heights and table cells in place. Server-rendered values
are what a browser without `EventSource` keeps showing, so the page is never
blank — the stream only ever makes it fresher.

SSE rather than WebSockets because the traffic is entirely one-directional, it
survives proxies as ordinary HTTP, and `EventSource` reconnects on its own. The
hub drops frames for a subscriber that has fallen behind rather than blocking:
an S3 upload must never wait on a browser.

**7. No unauthenticated status page.**
picos3 has one; nanos3 deliberately does not. With several buckets, a public
page either leaks the bucket topology or is too vague to be worth loading, and
the dashboard already shows everything. `/metrics` remains available and
explicitly opt-in, with a README note that it is public and bucket-labelled.

**8. The filesystem is the database.**
Objects are files at their key paths, metadata is a sidecar JSON tree beside
them. This is the decision everything else is downstream of: it makes the store
inspectable with `find`, restorable with `cp`, and readable in twenty years — at
the cost of the constraint that `a` and `a/b` cannot both exist, since one is a
file and the other a directory. Keys ending in `/` are rejected for the same
reason. That trade is stated in the README rather than worked around.

**9. Crash safety is a journal, not a transaction log.**
An object commit writes two files (data and meta) that must become visible
together. A small journal in `tmp/` records the intent; `recoverCommits` on
startup finishes or discards any commit interrupted by a crash, before the
listener opens. Directories are fsynced after rename. This is enough for
single-machine durability and does not pretend to be more.

## Data model

`.nanos3/config.json` is the whole registry:

```json
{
  "version": 1,
  "buckets": [
    {
      "name": "photos",
      "created": "2026-08-26T00:03:43Z",
      "appendOnly": false,
      "maxSize": 200000000000,
      "retainSecs": 2592000,
      "keys": [
        {"id": "NANO…", "role": "rw", "label": "rclone on the NAS",
         "created": "2026-08-26T00:03:43Z", "lastUsed": "2026-08-26T14:12:00Z"}
      ]
    }
  ]
}
```

Written atomically (temp file, fsync, rename, fsync the directory) because a
half-written config would lock the operator out of every bucket at once.
`lastUsed` is recorded at most hourly per key: the staleness check happens under
a read lock, so the common path is a map lookup, and the write lock is taken
once an hour at most.

`version` is checked on load and a mismatch is a startup error rather than a
best-effort parse — a config from a future nanos3 must not be silently
half-understood.

## Concurrency

- `store.Store` guards its size accounting and the visibility of a commit with
  `mu`; multipart state has its own `mpMu`. Policy fields are atomics (see
  decision 5).
- `buckets.Registry` uses an `RWMutex`. Reads (`Store`, `Has`, `Lookup`) take
  the read lock and are on the request hot path; writes (create, delete, key
  changes) take the write lock and also persist, so they are rare.
- `server.hub` has its own mutex around the subscriber set and the op ring.
  `publish` never blocks: a full subscriber channel means that frame is dropped
  for that browser, which the next two-second tick corrects.
- Deleting a bucket removes it from the registry (and persists) *before*
  removing its directory tree. If the `RemoveAll` fails, the bucket is already
  gone as far as clients are concerned and the leftover directory is disk to
  reclaim by hand — reported, not hidden.

## Security posture

- Dashboard sessions are random nonces held in memory, HMAC-signed into a
  cookie so a forged nonce is rejected without touching the map. A restart signs
  everyone out. Cookies are `HttpOnly`, `SameSite=Strict`, `Secure` under TLS.
- Login is rate limited per client address (5/minute), and the limit applies to
  the correct password too — otherwise it is only a speed bump.
- State-changing requests check `Origin`, on top of `SameSite=Strict`.
- CSP is `default-src 'none'` with `script-src 'self'` and `connect-src 'self'`;
  there is no CDN, no external font, no telemetry. Object keys reaching the
  activity feed are inserted as text nodes, never parsed as markup.
- Changing the password ends every session, including the one that changed it.
- `/healthz` is the only unauthenticated endpoint by default; `/metrics` joins
  it when explicitly enabled.

## Known limitations

- **One machine.** No clustering, no replication, no failover. Durability is
  whatever your disk and your backups provide.
- **`master.key` is a single point of failure.** Lose it and every S3 credential
  is gone. Back it up separately from the data.
- **One operator.** A single password, no accounts, no audit log beyond the
  request log and a few `Warn` lines for password changes and bucket deletion.
- **No S3-API versioning.** Retention gives time-boxed history in `trash/`, but
  it is filesystem-level and not addressable through the API.
- **Key/path collisions.** `a` and `a/b` cannot both exist. Inherent to storing
  objects as files; see decision 8.
- **The activity feed is not an audit trail.** It is a bounded in-memory ring
  (40 entries) that does not survive a restart.
- **`lastUsed` is hourly.** A key used five minutes ago and one used fifty
  minutes ago look the same. Good enough for "is anything still using this",
  not for forensics.
- **The size histogram walks the tree.** Cached for five minutes per bucket. On
  a store with millions of objects that walk is not free.
