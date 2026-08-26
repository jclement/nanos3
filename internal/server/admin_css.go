package server

// adminCSS is the dashboard's whole stylesheet: slate greys with a single blue
// accent, dark by default and legible in light, numbers in tabular monospace so
// a column of them can be scanned rather than read.
const adminCSS = `
:root {
  color-scheme: dark light;
  /* Dark is the design; light is the courtesy. */
  --bg:      #0a0e13;
  --panel:   #111820;
  --panel-2: #161f2a;
  --sunk:    #0d141c;
  --line:    #1e2a37;
  --line-2:  #2a3a4a;
  --ink:     #e8eef5;
  --ink-2:   #9fb0c3;
  --muted:   #64788d;
  --accent:  #4c9aff;
  --accent-2:#1f6feb;
  --accent-dim: rgba(76,154,255,0.14);
  --good:    #3fb950;
  --warn:    #d29922;
  --crit:    #f85149;
  --shadow:  0 1px 2px rgba(0,0,0,.4), 0 8px 24px rgba(0,0,0,.22);
  --mono: ui-monospace, "SF Mono", SFMono-Regular, Menlo, "Cascadia Mono", monospace;
}
@media (prefers-color-scheme: light) {
  :root {
    --bg:      #eef2f6;
    --panel:   #ffffff;
    --panel-2: #f6f9fc;
    --sunk:    #eef3f8;
    --line:    #dbe3ec;
    --line-2:  #c6d2e0;
    --ink:     #0d1620;
    --ink-2:   #46586c;
    --muted:   #6b7f94;
    --accent:  #1f6feb;
    --accent-2:#1158c7;
    --accent-dim: rgba(31,111,235,0.10);
    --good:    #1a7f37;
    --warn:    #9a6700;
    --crit:    #cf222e;
    --shadow:  0 1px 2px rgba(16,32,48,.06), 0 6px 20px rgba(16,32,48,.06);
  }
}
* { box-sizing: border-box; margin: 0; }
html { -webkit-text-size-adjust: 100%; }
body {
  background:
    radial-gradient(1100px 520px at 12% -12%, var(--accent-dim), transparent 60%),
    var(--bg);
  background-attachment: fixed;
  color: var(--ink);
  font: 14.5px/1.5 system-ui, -apple-system, "Segoe UI", sans-serif;
  -webkit-font-smoothing: antialiased;
  min-height: 100vh;
}
.wrap { max-width: 1120px; margin: 0 auto; padding: 0 22px 90px; }
code, pre, .mono { font-family: var(--mono); font-variant-ligatures: none; }
a { color: var(--accent); }

/* ---------- top bar ---------- */
.topbar {
  display: flex; align-items: center; gap: 12px;
  padding: 18px 0 20px; margin-bottom: 4px;
  border-bottom: 1px solid var(--line);
}
.mark {
  display: inline-flex; align-items: center; gap: 9px;
  text-decoration: none; color: var(--ink); font-weight: 640; letter-spacing: -.01em;
}
.mark .dot {
  width: 9px; height: 9px; border-radius: 50%; background: var(--accent);
  box-shadow: 0 0 0 3px var(--accent-dim);
}
.crumb { color: var(--muted); }
.crumb::before { content: "/"; margin-right: 9px; color: var(--line-2); }
.crumb b { color: var(--ink-2); font-weight: 550; }
.spacer { flex: 1; }
.livedot {
  display: inline-flex; align-items: center; gap: 6px;
  font-size: 11.5px; color: var(--muted); letter-spacing: .03em; text-transform: uppercase;
}
.livedot i {
  width: 6px; height: 6px; border-radius: 50%; background: var(--muted); display: block;
}
.livedot.on i { background: var(--good); animation: pulse 2.4s ease-in-out infinite; }
.livedot.off i { background: var(--crit); }
@keyframes pulse { 0%,100% { opacity: 1 } 50% { opacity: .25 } }
@media (prefers-reduced-motion: reduce) { .livedot.on i { animation: none } }
.ver { color: var(--muted); font-size: 12px; font-family: var(--mono); }
.inline { display: inline; }
button.link {
  background: none; border: 0; padding: 0; cursor: pointer; font: inherit; font-size: 12.5px;
  color: var(--muted);
}
button.link:hover { color: var(--ink); }

/* ---------- layout ---------- */
section { margin-top: 26px; }
.sechead { display: flex; align-items: baseline; gap: 10px; margin-bottom: 11px; }
.sechead h2 {
  font-size: 11.5px; font-weight: 620; color: var(--muted);
  text-transform: uppercase; letter-spacing: .08em;
}
.sechead .note { font-size: 12px; color: var(--muted); margin-left: auto; }
.panel {
  background: var(--panel); border: 1px solid var(--line); border-radius: 12px;
  box-shadow: var(--shadow);
}
.panel.pad { padding: 20px; }
.panel.flush { overflow: hidden; }
.grid2 { display: grid; grid-template-columns: 1.35fr 1fr; gap: 14px; align-items: start; }
@media (max-width: 860px) { .grid2 { grid-template-columns: 1fr } }
.hint { color: var(--muted); font-size: 12.5px; margin-top: 10px; line-height: 1.55; }
.hint code, .inlinecode { background: var(--sunk); border: 1px solid var(--line); padding: .5px 5px; border-radius: 5px; font-size: 11.5px; }
.dim { color: var(--muted); }
.small { font-size: 12px; }
.right { text-align: right; }
.nowrap { white-space: nowrap; }

/* ---------- tiles ---------- */
.tiles { display: grid; grid-template-columns: repeat(auto-fit, minmax(168px, 1fr)); gap: 12px; }
.tile {
  background: var(--panel); border: 1px solid var(--line); border-radius: 12px;
  padding: 15px 16px 14px; box-shadow: var(--shadow); position: relative; overflow: hidden;
}
.tile::after {
  content: ""; position: absolute; inset: 0 0 auto 0; height: 1px;
  background: linear-gradient(90deg, transparent, var(--line-2), transparent);
}
.tile .label {
  font-size: 10.5px; color: var(--muted); text-transform: uppercase; letter-spacing: .09em; font-weight: 600;
}
.tile .value {
  font-family: var(--mono); font-size: 25px; font-weight: 600; letter-spacing: -.02em;
  margin: 6px 0 2px; font-variant-numeric: tabular-nums; line-height: 1.1;
}
.tile .sub { font-size: 12px; color: var(--ink-2); }
.tile .value.flash { animation: flash .5s ease-out; }
@keyframes flash { from { color: var(--accent) } to { color: var(--ink) } }
@media (prefers-reduced-motion: reduce) { .tile .value.flash { animation: none } }

/* ---------- meters ---------- */
.meter-track { height: 7px; border-radius: 4px; background: var(--sunk); border: 1px solid var(--line); overflow: hidden; }
.meter-fill { height: 100%; background: var(--accent); transition: width .5s ease; }
.meter-fill.warn { background: var(--warn); } .meter-fill.crit { background: var(--crit); }
.meter-line { display: flex; justify-content: space-between; margin-top: 9px; font-size: 12.5px; color: var(--ink-2); }
.meter-line .word { text-transform: uppercase; letter-spacing: .05em; font-size: 11px; }
.meter-line .word.ok { color: var(--good); } .meter-line .word.warn { color: var(--warn); } .meter-line .word.crit { color: var(--crit); }
.minibar { height: 3px; border-radius: 2px; background: var(--sunk); margin-top: 6px; overflow: hidden; }
.minifill { height: 100%; background: var(--accent); transition: width .5s ease; display: block; }
.minifill.warn { background: var(--warn); } .minifill.crit { background: var(--crit); }

/* ---------- sparkline ---------- */
.spark { width: 100%; height: 92px; display: block; }
.spark .bar { fill: var(--accent); opacity: .85; transition: height .4s ease, y .4s ease; }
.spark .bar.zero { fill: var(--line); opacity: 1; }
.spark .base { stroke: var(--line); stroke-width: 1; }
.sparkfoot { display: flex; justify-content: space-between; font-size: 11px; color: var(--muted); margin-top: 6px; font-family: var(--mono); }

/* ---------- status mix ---------- */
.mix { display: flex; height: 7px; border-radius: 4px; overflow: hidden; background: var(--sunk); border: 1px solid var(--line); }
.mix span { display: block; transition: width .5s ease; }
.mix .s2 { background: var(--good); } .mix .s3 { background: var(--accent); }
.mix .s4 { background: var(--warn); } .mix .s5 { background: var(--crit); }
.mixkey { display: flex; gap: 14px; margin-top: 10px; font-size: 12px; color: var(--ink-2); flex-wrap: wrap; }
.mixkey b { font-family: var(--mono); font-variant-numeric: tabular-nums; font-weight: 600; }
.mixkey i { width: 7px; height: 7px; border-radius: 2px; display: inline-block; margin-right: 6px; }

/* ---------- tables ---------- */
table { width: 100%; border-collapse: collapse; font-size: 13.5px; }
thead th {
  text-align: left; font-size: 10.5px; font-weight: 620; color: var(--muted);
  text-transform: uppercase; letter-spacing: .08em;
  padding: 12px 16px; background: var(--panel-2); border-bottom: 1px solid var(--line);
}
th.num, td.num { text-align: right; font-variant-numeric: tabular-nums; font-family: var(--mono); }
tbody td { padding: 12px 16px; border-bottom: 1px solid var(--line); vertical-align: middle; }
tbody tr:last-child td { border-bottom: 0; }
tbody tr { transition: background .15s ease; }
tbody tr:hover { background: var(--panel-2); }
td.pad { padding: 22px 16px; text-align: center; }
a.bname {
  font-weight: 600; text-decoration: none; color: var(--ink);
  display: inline-flex; align-items: center; gap: 7px;
}
a.bname::before {
  content: ""; width: 5px; height: 5px; border-radius: 1.5px; background: var(--accent); flex: none;
}
a.bname:hover { color: var(--accent); }
.keyid { font-size: 12.5px; color: var(--ink-2); }

/* ---------- activity feed ---------- */
.feed { max-height: 340px; overflow-y: auto; font-family: var(--mono); font-size: 12px; }
.feed .row {
  display: grid; grid-template-columns: 62px 52px 1fr 44px 62px;
  gap: 10px; padding: 7px 16px; border-bottom: 1px solid var(--line);
  align-items: baseline; white-space: nowrap;
}
.feed .row:last-child { border-bottom: 0; }
.feed .row.fresh { animation: slidein .35s ease-out; }
@keyframes slidein { from { opacity: 0; background: var(--accent-dim) } to { opacity: 1; background: transparent } }
@media (prefers-reduced-motion: reduce) { .feed .row.fresh { animation: none } }
.feed .t { color: var(--muted); }
.feed .m { font-weight: 600; font-size: 11px; letter-spacing: .03em; }
.feed .m.GET, .feed .m.HEAD { color: var(--accent); }
.feed .m.PUT, .feed .m.POST { color: var(--good); }
.feed .m.DELETE { color: var(--crit); }
.feed .k { overflow: hidden; text-overflow: ellipsis; color: var(--ink-2); }
.feed .k b { color: var(--ink); font-weight: 600; }
.feed .s { text-align: right; font-variant-numeric: tabular-nums; }
.feed .s.ok { color: var(--good); } .feed .s.err { color: var(--warn); } .feed .s.bad { color: var(--crit); }
.feed .d { text-align: right; color: var(--muted); font-variant-numeric: tabular-nums; }
.feed .empty { padding: 26px 16px; text-align: center; color: var(--muted); font-family: system-ui, sans-serif; font-size: 13px; }

/* ---------- pills ---------- */
.pill, .role {
  display: inline-block; font-size: 11px; padding: 2.5px 9px; border-radius: 100px;
  white-space: nowrap; letter-spacing: .02em;
}
.pill { background: var(--sunk); border: 1px solid var(--line-2); color: var(--ink-2); margin-right: 5px; }
.role { background: var(--accent); color: #fff; font-weight: 560; }
.role.ro { background: transparent; border: 1px solid var(--line-2); color: var(--ink-2); }

/* ---------- forms ---------- */
.field { display: block; min-width: 0; }
.field > span {
  display: block; font-size: 10.5px; color: var(--muted); text-transform: uppercase;
  letter-spacing: .08em; margin-bottom: 6px; font-weight: 600;
}
.field input, .field select {
  width: 100%; padding: 9px 11px; font: inherit; font-size: 13.5px;
  color: var(--ink); background: var(--sunk);
  border: 1px solid var(--line-2); border-radius: 8px;
}
.field input::placeholder { color: var(--muted); }
.field input:focus, .field select:focus {
  outline: none; border-color: var(--accent); box-shadow: 0 0 0 3px var(--accent-dim);
}
.field small { display: block; margin-top: 6px; font-size: 11.5px; color: var(--muted); }
.check { display: flex; align-items: center; gap: 9px; font-size: 13.5px; color: var(--ink-2); }
.check input { width: 15px; height: 15px; accent-color: var(--accent); }
.gform { display: grid; grid-template-columns: repeat(auto-fit, minmax(190px, 1fr)); gap: 16px; }
.gform .check, .gform .actions { grid-column: 1 / -1; }
.rform { display: flex; gap: 12px; align-items: flex-end; flex-wrap: wrap; }
.rform .field { flex: 1; min-width: 160px; }
.rform .field.narrow { flex: 0 0 140px; }

button.primary, button.danger-solid, button.ghost {
  font: inherit; font-size: 13.5px; padding: 9px 15px; border-radius: 8px; cursor: pointer;
  border: 1px solid transparent; transition: background .15s ease, border-color .15s ease;
}
button.primary { background: var(--accent-2); color: #fff; font-weight: 560; }
button.primary:hover { background: var(--accent); }
button.block { width: 100%; }
button.ghost {
  background: transparent; border-color: var(--line-2); color: var(--ink-2);
  font-size: 12.5px; padding: 6px 12px;
}
button.ghost:hover { color: var(--ink); border-color: var(--accent); }
button.ghost.danger:hover { color: var(--crit); border-color: var(--crit); }
button.danger-solid { background: var(--crit); color: #fff; font-weight: 560; }
button.danger-solid:hover:not(:disabled) { filter: brightness(1.1); }
button:disabled { opacity: .38; cursor: not-allowed; }

/* ---------- banners ---------- */
.banner {
  border-radius: 10px; padding: 12px 15px; font-size: 13.5px; margin: 18px 0 0;
  border: 1px solid var(--line-2); background: var(--panel); display: flex; gap: 10px; align-items: flex-start;
}
.banner::before { content: "●"; font-size: 9px; line-height: 1.7; }
.banner.ok { border-color: var(--good); } .banner.ok::before { color: var(--good); }
.banner.error { border-color: var(--crit); } .banner.error::before { color: var(--crit); }

/* ---------- credentials ---------- */
.panel.secrets { border-color: var(--accent); background: linear-gradient(180deg, var(--accent-dim), transparent 120px), var(--panel); }
.secret { padding-top: 15px; margin-top: 15px; border-top: 1px solid var(--line); }
.secret:first-of-type { border-top: 0; margin-top: 10px; padding-top: 0; }
.secret-head { display: flex; align-items: center; gap: 9px; margin-bottom: 11px; font-size: 12.5px; }
.secret dl { display: grid; grid-template-columns: 145px minmax(0,1fr); gap: 8px 14px; align-items: center; }
.secret dt { font-size: 10.5px; color: var(--muted); text-transform: uppercase; letter-spacing: .08em; font-weight: 600; }
.secret dd { display: flex; align-items: center; gap: 9px; min-width: 0; }
.secret dd code {
  font-size: 13px; background: var(--sunk); border: 1px solid var(--line);
  padding: 6px 10px; border-radius: 7px; overflow-wrap: anywhere; flex: 1; min-width: 0;
}
button.copy {
  font: inherit; font-size: 11px; padding: 4px 10px; border-radius: 100px; cursor: pointer;
  background: transparent; border: 1px solid var(--line-2); color: var(--ink-2); flex: none;
  letter-spacing: .04em; text-transform: uppercase;
}
button.copy:hover { color: var(--accent); border-color: var(--accent); }
button.copy.copied { color: var(--good); border-color: var(--good); }

/* ---------- misc ---------- */
pre {
  background: var(--sunk); border: 1px solid var(--line); border-radius: 9px; padding: 15px;
  font-size: 12px; line-height: 1.65; overflow-x: auto; color: var(--ink-2);
}
.panel.danger-zone { border-color: color-mix(in srgb, var(--crit) 45%, var(--line)); }
.panel.danger-zone > p { font-size: 13.5px; color: var(--ink-2); margin-bottom: 15px; }
.panel.danger-zone strong { color: var(--ink); }
.tagline { text-align: center; color: var(--muted); font-size: 12px; margin-top: 26px; font-style: italic; }

/* ---------- login ---------- */
.login { max-width: 372px; margin: 14vh auto 0; }
.login .brandline { display: flex; align-items: center; gap: 10px; justify-content: center; margin-bottom: 8px; }
.login h1 { font-size: 21px; font-weight: 640; letter-spacing: -.02em; }
.login .lede { color: var(--muted); font-size: 13px; text-align: center; margin-bottom: 22px; }
.login .field { margin-bottom: 16px; }
.login .tagline { margin-top: 20px; }
`
