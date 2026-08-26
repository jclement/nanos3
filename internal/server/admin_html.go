package server

import (
	_ "embed"
	"html/template"
)

//go:embed admin.js
var adminJS []byte

// The dashboard is three pages sharing one shell. Each is defined twice:
// "<name>" is the whole document and "<name>Main" is just the region htmx
// swaps, so every action works identically with or without JavaScript. The
// live layer is additive on top: ids marked data-live are patched by the
// event stream, and the server-rendered values are what a browser with no
// EventSource keeps showing.
var adminTemplate = template.Must(template.New("admin").Parse(adminHTML))

const adminHTML = `
{{define "shellOpen"}}<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>nanos3{{if .Title}} · {{.Title}}{{end}}</title>
<style>` + adminCSS + `</style>
<script src="/admin/htmx.js?v={{.Version}}" defer></script>
<script src="/admin/app.js?v={{.Version}}" defer></script>
</head>
<body hx-target="#main" hx-swap="innerHTML" {{if .Live}}data-live="1"{{end}}>
<div class="wrap">
{{if .Nav}}
<header class="topbar">
  <a class="mark" href="/admin" hx-get="/admin" hx-push-url="true"><span class="dot"></span>nanos3</a>
  <span class="crumb"><b>{{.Title}}</b></span>
  <span class="spacer"></span>
  <span class="livedot" id="livedot"><i></i><span id="livetext">connecting</span></span>
  <span class="ver">{{.Version}}</span>
  <form method="post" action="/admin/logout" hx-post="/admin/logout" class="inline">
    <button class="link" type="submit">sign out</button>
  </form>
</header>
{{end}}
<main id="main">{{end}}

{{define "shellClose"}}</main>
{{if .Tagline}}<p class="tagline">{{.Tagline}}</p>{{end}}
</div>
</body>
</html>{{end}}

{{define "banner"}}{{with .Banner}}<div class="banner {{.Kind}}"><div>{{.Text}}</div></div>{{end}}{{end}}

{{define "tiles"}}<div class="tiles">{{range .}}
  <div class="tile">
    <div class="label">{{.Label}}</div>
    <div class="value"{{if .ID}} id="{{.ID}}"{{end}}>{{.Value}}</div>
    <div class="sub"{{if .ID}} id="{{.ID}}-sub"{{end}}>{{.Sub}}</div>
  </div>
{{end}}</div>{{end}}

{{define "meter"}}{{if .Show}}
<div class="meter-track"><div class="meter-fill {{.Class}}" style="width:{{printf "%.1f" .BarPct}}%"></div></div>
<div class="meter-line"><span>{{.Used}} of {{.Limit}}</span><span class="word {{.Class}}">{{.Word}}</span></div>
{{end}}{{end}}

{{/* ============================ login ============================ */}}

{{define "loginMain"}}
<div class="login">
  <div class="brandline"><span class="dot" style="width:9px;height:9px;border-radius:50%;background:var(--accent);box-shadow:0 0 0 3px var(--accent-dim)"></span><h1>nanos3</h1></div>
  <p class="lede">Object storage, {{.BucketCount}}.</p>
  <div class="panel pad">
    {{if .Error}}<div class="banner error" style="margin:0 0 16px"><div>{{.Error}}</div></div>{{end}}
    <form method="post" action="/admin/login" hx-post="/admin/login">
      <label class="field">
        <span>Admin password</span>
        <input type="password" name="password" autocomplete="current-password" autofocus required>
      </label>
      <button class="primary block" type="submit">Sign in</button>
    </form>
  </div>
  <p class="hint" style="text-align:center">Lost it? Run <code>nanos3 --show-password</code> on the server.</p>
</div>
{{end}}

{{define "login"}}{{template "shellOpen" .}}{{template "loginMain" .}}{{template "shellClose" .}}{{end}}

{{/* ========================== dashboard ========================== */}}

{{define "dashboardMain"}}
{{template "banner" .}}
{{template "tiles" .Tiles}}

<div class="grid2" style="margin-top:14px">
  <section style="margin-top:0">
    <div class="sechead"><h2>Requests</h2><span class="note">last 24 hours</span></div>
    <div class="panel pad">
      <svg class="spark" id="spark" viewBox="0 0 648 92" preserveAspectRatio="none" role="img" aria-label="Requests per hour over the last 24 hours">
        {{range .Hours}}<rect class="bar{{if eq .Count 0}} zero{{end}}" x="{{printf "%.1f" .X}}" y="{{printf "%.1f" .Y}}" width="21" height="{{printf "%.1f" .H}}" rx="2"><title>{{.Label}}</title></rect>{{end}}
        <line class="base" x1="0" y1="88" x2="648" y2="88"></line>
      </svg>
      <div class="sparkfoot"><span>24h ago</span><span id="sparkmax">peak {{.HourPeak}}</span><span>now</span></div>
    </div>
  </section>

  <section style="margin-top:0">
    <div class="sechead"><h2>Responses</h2></div>
    <div class="panel pad">
      <div class="mix" id="mix">
        <span class="s2" style="width:{{printf "%.2f" (index .MixPct 0)}}%"></span>
        <span class="s3" style="width:{{printf "%.2f" (index .MixPct 1)}}%"></span>
        <span class="s4" style="width:{{printf "%.2f" (index .MixPct 2)}}%"></span>
        <span class="s5" style="width:{{printf "%.2f" (index .MixPct 3)}}%"></span>
      </div>
      <div class="mixkey">
        <span><i style="background:var(--good)"></i>2xx <b id="mix-2">{{index .MixCount 0}}</b></span>
        <span><i style="background:var(--accent)"></i>3xx <b id="mix-3">{{index .MixCount 1}}</b></span>
        <span><i style="background:var(--warn)"></i>4xx <b id="mix-4">{{index .MixCount 2}}</b></span>
        <span><i style="background:var(--crit)"></i>5xx <b id="mix-5">{{index .MixCount 3}}</b></span>
      </div>
      <p class="hint">{{.TrafficLine}}</p>
    </div>
  </section>
</div>

<section>
  <div class="sechead"><h2>Activity</h2><span class="note">live</span></div>
  <div class="panel flush">
    <div class="feed" id="feed"><div class="empty">Waiting for S3 traffic…</div></div>
  </div>
</section>

<section>
  <div class="sechead"><h2>Buckets</h2><span class="note" id="bucketnote">{{.BucketNote}}</span></div>
  {{if .Empty}}
  <div class="panel pad">
    <p class="dim">No buckets yet — create one below and nanos3 will mint its first pair of keys.</p>
  </div>
  {{else}}
  <div class="panel flush">
    <table>
      <thead><tr>
        <th>Bucket</th><th class="num">Objects</th><th class="num">Size</th>
        <th class="num">Trash</th><th class="num">Keys</th><th>Policy</th>
      </tr></thead>
      <tbody id="buckets">
      {{range .Buckets}}
      <tr data-bucket="{{.Name}}">
        <td><a class="bname" href="/admin/b/{{.Name}}" hx-get="/admin/b/{{.Name}}" hx-push-url="true">{{.Name}}</a></td>
        <td class="num" data-f="objects">{{.Objects}}</td>
        <td class="num">
          <span data-f="size">{{.Size}}</span>
          <span class="minibar" data-f="bar" {{if not .Capacity.Show}}hidden{{end}}><span class="minifill {{.Capacity.Class}}" style="width:{{printf "%.1f" .Capacity.BarPct}}%"></span></span>
        </td>
        <td class="num dim" data-f="trash">{{.Trash}}</td>
        <td class="num">{{.Keys}}</td>
        <td>{{range .Flags}}<span class="pill">{{.}}</span>{{else}}<span class="dim">—</span>{{end}}</td>
      </tr>
      {{end}}
      </tbody>
    </table>
  </div>
  {{end}}
</section>

<section>
  <div class="sechead"><h2>New bucket</h2></div>
  <div class="panel pad">
    <form method="post" action="/admin/buckets" hx-post="/admin/buckets" class="gform">
      <label class="field">
        <span>Name</span>
        <input name="name" placeholder="photos" pattern="[a-z0-9][a-z0-9.\-]{1,61}[a-z0-9]" required>
        <small>3–63 chars: lowercase, digits, dots, hyphens.</small>
      </label>
      <label class="field">
        <span>Size cap</span>
        <input name="maxSize" value="{{.Defaults.MaxSize}}" placeholder="0">
        <small>e.g. <code>50GB</code>, <code>1TiB</code>. <code>0</code> = unlimited.</small>
      </label>
      <label class="field">
        <span>Retain deleted</span>
        <input name="retain" value="{{.Defaults.Retain}}" placeholder="0">
        <small>e.g. <code>30d</code>. <code>0</code> = delete immediately.</small>
      </label>
      <label class="check">
        <input type="checkbox" name="appendOnly" value="1" {{if .Defaults.AppendOnly}}checked{{end}}>
        <span>Append-only — refuse every overwrite and delete</span>
      </label>
      <div class="actions"><button class="primary" type="submit">Create bucket</button></div>
    </form>
  </div>
</section>

<section>
  <div class="sechead"><h2>Admin password</h2></div>
  <div class="panel pad">
    {{if .PasswordFixed}}
    <p class="dim small">Set by <code class="inlinecode">--admin-password</code> / <code class="inlinecode">NANOS3_ADMIN_PASSWORD</code>. Change it there and restart.</p>
    {{else}}
    <form method="post" action="/admin/password" hx-post="/admin/password" class="rform">
      <label class="field"><span>Current</span><input type="password" name="current" autocomplete="current-password" required></label>
      <label class="field"><span>New</span><input type="password" name="next" autocomplete="new-password" minlength="8" required></label>
      <label class="field"><span>Confirm</span><input type="password" name="confirm" autocomplete="new-password" minlength="8" required></label>
      <button class="primary" type="submit">Change</button>
    </form>
    <p class="hint">Changing it signs out every browser, including this one.</p>
    {{end}}
  </div>
</section>
{{end}}

{{define "dashboard"}}{{template "shellOpen" .}}{{template "dashboardMain" .}}{{template "shellClose" .}}{{end}}

{{/* ========================== one bucket ========================== */}}

{{define "bucketMain"}}
{{template "banner" .}}

{{if .Fresh}}
<section style="margin-top:18px">
  <div class="sechead"><h2>{{if (index .Fresh 0).Revealed}}Access key{{else}}Save these credentials{{end}}</h2></div>
  <div class="panel pad secrets">
    {{range .Fresh}}
    <div class="secret">
      <div class="secret-head">
        <span class="role {{if eq .RoleWord "read-only"}}ro{{end}}">{{.RoleWord}}</span>
        {{if .Label}}<span class="dim">{{.Label}}</span>{{end}}
      </div>
      <dl>
        <dt>Access key ID</dt>
        <dd><code>{{.ID}}</code><button class="copy" type="button" data-copy="{{.ID}}">copy</button></dd>
        <dt>Secret access key</dt>
        <dd><code>{{.Secret}}</code><button class="copy" type="button" data-copy="{{.Secret}}">copy</button></dd>
      </dl>
    </div>
    {{end}}
    <p class="hint">nanos3 derives secrets from its master key rather than storing them, so you can
    reveal this again later. Treat it like any other password.</p>
  </div>
</section>
{{end}}

{{template "tiles" .Tiles}}

{{if .Capacity.Show}}
<section>
  <div class="sechead"><h2>Capacity</h2></div>
  <div class="panel pad">{{template "meter" .Capacity}}</div>
</section>
{{end}}

<section>
  <div class="sechead"><h2>Access keys</h2><span class="note">scoped to {{.Name}}</span></div>
  <div class="panel flush">
    <table>
      <thead><tr><th>Key</th><th>Role</th><th>Created</th><th>Last used</th><th class="right">Actions</th></tr></thead>
      <tbody>
      {{range .Keys}}
      <tr>
        <td><code class="keyid">{{.ID}}</code>{{if .Label}}<div class="dim small">{{.Label}}</div>{{end}}</td>
        <td><span class="role {{if eq .Role "ro"}}ro{{end}}">{{.RoleWord}}</span></td>
        <td class="dim">{{.Created}}</td>
        <td class="dim">{{.LastUsed}}</td>
        <td class="right nowrap">
          <form method="post" action="/admin/b/{{$.Name}}/keys/reveal" hx-post="/admin/b/{{$.Name}}/keys/reveal" class="inline">
            <input type="hidden" name="id" value="{{.ID}}">
            <button class="ghost" type="submit">Reveal</button>
          </form>
          <form method="post" action="/admin/b/{{$.Name}}/keys/revoke" hx-post="/admin/b/{{$.Name}}/keys/revoke"
                hx-confirm="Revoke {{.ID}}? Any client using it stops working immediately." class="inline">
            <input type="hidden" name="id" value="{{.ID}}">
            <button class="ghost danger" type="submit">Revoke</button>
          </form>
        </td>
      </tr>
      {{else}}
      <tr><td colspan="5" class="pad dim">No keys — nothing can reach this bucket over S3.</td></tr>
      {{end}}
      </tbody>
    </table>
  </div>
  <div class="panel pad" style="margin-top:12px">
    <form method="post" action="/admin/b/{{.Name}}/keys" hx-post="/admin/b/{{.Name}}/keys" class="rform">
      <label class="field">
        <span>Label</span>
        <input name="label" placeholder="rclone on the NAS" maxlength="60">
      </label>
      <label class="field narrow">
        <span>Role</span>
        <select name="role">
          <option value="rw">read-write</option>
          <option value="ro">read-only</option>
        </select>
      </label>
      <button class="primary" type="submit">Add key</button>
    </form>
    <p class="hint">To rotate: add a key, move the client onto it, then revoke the old one. Both work
    in between, so the bucket is never unreachable.</p>
  </div>
</section>

<section>
  <div class="sechead"><h2>Connecting</h2></div>
  <div class="panel pad"><pre>{{.Example}}</pre></div>
</section>

<section>
  <div class="sechead"><h2>Settings</h2></div>
  <div class="panel pad">
    <form method="post" action="/admin/b/{{.Name}}/settings" hx-post="/admin/b/{{.Name}}/settings" class="gform">
      <label class="field">
        <span>Size cap</span>
        <input name="maxSize" value="{{.Settings.MaxSize}}">
        <small>Counts live objects, trash and multipart parts.</small>
      </label>
      <label class="field">
        <span>Retain deleted</span>
        <input name="retain" value="{{.Settings.Retain}}">
        <small>Old versions park in <code>trash/</code> this long.</small>
      </label>
      <label class="check">
        <input type="checkbox" name="appendOnly" value="1" {{if .Settings.AppendOnly}}checked{{end}}>
        <span>Append-only — refuse every overwrite and delete</span>
      </label>
      <div class="actions"><button class="primary" type="submit">Save settings</button></div>
    </form>
  </div>
</section>

<section>
  <div class="sechead"><h2>Danger zone</h2></div>
  <div class="panel pad danger-zone">
    <p><strong>Delete {{.Name}}</strong> — removes the bucket, its keys, and every object, trashed
    version and multipart part under it. This cannot be undone.</p>
    <form method="post" action="/admin/b/{{.Name}}/delete" hx-post="/admin/b/{{.Name}}/delete" class="rform">
      <label class="field">
        <span>Type <code class="inlinecode">{{.Name}}</code> to confirm</span>
        <input name="confirm" autocomplete="off" data-confirm-for="delete-btn" data-confirm-value="{{.Name}}" required>
      </label>
      <button id="delete-btn" class="danger-solid" type="submit" disabled>Delete bucket</button>
    </form>
  </div>
</section>
{{end}}

{{define "bucket"}}{{template "shellOpen" .}}{{template "bucketMain" .}}{{template "shellClose" .}}{{end}}
`
