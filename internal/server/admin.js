// Progressive enhancement for the nanos3 dashboard.
//
// Nothing here is required: every control is a real form posting to a real
// endpoint, and every number is server-rendered before this runs. What this
// adds is the live layer — an EventSource that patches the page in place — and
// two conveniences (copy buttons, typed delete confirmation).

// ---------------------------------------------------------------- utilities

function setText(id, value) {
  var el = document.getElementById(id);
  if (!el || value === undefined || el.textContent === value) return;
  el.textContent = value;
  // Flash only tiles, and only on a real change, so a quiet instance is still.
  if (el.classList.contains('value')) {
    el.classList.remove('flash');
    void el.offsetWidth; // restart the animation
    el.classList.add('flash');
  }
}

// ------------------------------------------------------- copy to clipboard

document.addEventListener('click', function (e) {
  var btn = e.target.closest('[data-copy]');
  if (!btn) return;
  e.preventDefault();
  var text = btn.getAttribute('data-copy');
  var done = function () {
    var was = btn.textContent;
    btn.textContent = 'copied';
    btn.classList.add('copied');
    setTimeout(function () {
      btn.textContent = was;
      btn.classList.remove('copied');
    }, 1200);
  };
  if (navigator.clipboard && window.isSecureContext) {
    navigator.clipboard.writeText(text).then(done, function () {});
    return;
  }
  // The clipboard API needs a secure context, and nanos3 is often reached over
  // plain HTTP on a LAN. Fall back to the old selection trick.
  var ta = document.createElement('textarea');
  ta.value = text;
  ta.setAttribute('readonly', '');
  ta.style.position = 'fixed';
  ta.style.opacity = '0';
  document.body.appendChild(ta);
  ta.select();
  try { document.execCommand('copy'); done(); } catch (err) { /* leave it selected */ }
  document.body.removeChild(ta);
});

// -------------------------------------------------- typed delete confirmation

document.addEventListener('input', function (e) {
  var input = e.target;
  if (!input.matches || !input.matches('[data-confirm-for]')) return;
  var button = document.getElementById(input.getAttribute('data-confirm-for'));
  if (button) button.disabled = input.value !== input.getAttribute('data-confirm-value');
});

// ----------------------------------------------------------------- the feed

var FEED_MAX = 60;

function statusClass(code) {
  if (code < 300) return 'ok';
  if (code < 500) return 'err';
  return 'bad';
}

function humanBytes(n) {
  if (n < 1000) return n + ' B';
  var units = ['KB', 'MB', 'GB', 'TB', 'PB'], i = -1;
  do { n /= 1000; i++; } while (n >= 1000 && i < units.length - 1);
  return (n >= 10 ? Math.round(n) : n.toFixed(1).replace(/\.0$/, '')) + ' ' + units[i];
}

function addOp(op, animate) {
  var feed = document.getElementById('feed');
  if (!feed) return;
  var empty = feed.querySelector('.empty');
  if (empty) empty.remove();

  var row = document.createElement('div');
  row.className = 'row' + (animate ? ' fresh' : '');

  var time = document.createElement('span');
  time.className = 't';
  time.textContent = op.at;

  var method = document.createElement('span');
  method.className = 'm ' + op.method;
  method.textContent = op.method;

  // Built as nodes rather than innerHTML: object keys are attacker-controlled
  // and must never be parsed as markup.
  var key = document.createElement('span');
  key.className = 'k';
  var bucket = document.createElement('b');
  bucket.textContent = op.bucket;
  key.appendChild(bucket);
  if (op.key) key.appendChild(document.createTextNode('/' + op.key));
  key.title = op.bucket + (op.key ? '/' + op.key : '');

  var status = document.createElement('span');
  status.className = 's ' + statusClass(op.status);
  status.textContent = op.status;

  var detail = document.createElement('span');
  detail.className = 'd';
  detail.textContent = op.bytes > 0 ? humanBytes(op.bytes) : op.ms + 'ms';

  row.append(time, method, key, status, detail);
  feed.prepend(row);

  while (feed.children.length > FEED_MAX) feed.lastElementChild.remove();
}

// ------------------------------------------------------------ the sparkline

function drawSpark(hours) {
  var svg = document.getElementById('spark');
  if (!svg || !hours) return;
  var bars = svg.querySelectorAll('.bar');
  if (bars.length !== hours.length) return;
  var peak = Math.max.apply(null, hours);
  for (var i = 0; i < hours.length; i++) {
    var h = 1;
    if (peak > 0 && hours[i] > 0) h = Math.max(hours[i] / peak * 80, 2);
    bars[i].setAttribute('y', (88 - h).toFixed(1));
    bars[i].setAttribute('height', h.toFixed(1));
    bars[i].classList.toggle('zero', hours[i] === 0);
    var title = bars[i].querySelector('title');
    if (title) {
      title.textContent = title.textContent.replace(/·.*/, '· ' + hours[i] +
        (hours[i] === 1 ? ' request' : ' requests'));
    }
  }
  setText('sparkmax', 'peak ' + peak);
}

function drawMix(mix) {
  var bar = document.getElementById('mix');
  if (!bar || !mix) return;
  var total = mix.reduce(function (a, b) { return a + b; }, 0);
  var spans = bar.children;
  for (var i = 0; i < spans.length && i < mix.length; i++) {
    spans[i].style.width = (total ? mix[i] / total * 100 : 0).toFixed(2) + '%';
  }
  ['2', '3', '4', '5'].forEach(function (cls, i) {
    setText('mix-' + cls, String(mix[i]));
  });
}

// ------------------------------------------------------------- bucket rows

function updateRows(rows) {
  if (!rows) return;
  rows.forEach(function (row) {
    var tr = document.querySelector('tr[data-bucket="' + CSS.escape(row.name) + '"]');
    if (!tr) return;
    var set = function (field, value) {
      var cell = tr.querySelector('[data-f="' + field + '"]');
      if (cell && cell.textContent !== value) cell.textContent = value;
    };
    set('objects', row.objects);
    set('size', row.size);
    set('trash', row.trash);
    var bar = tr.querySelector('[data-f="bar"]');
    if (bar) {
      if (row.pct < 0) {
        bar.hidden = true;
      } else {
        bar.hidden = false;
        var fill = bar.firstElementChild;
        fill.style.width = row.pct.toFixed(1) + '%';
        fill.className = 'minifill' + (row.class && row.class !== 'ok' ? ' ' + row.class : '');
      }
    }
  });
}

// --------------------------------------------------------------- the stream

var stream = null;

function liveState(state, label) {
  var dot = document.getElementById('livedot');
  if (dot) dot.className = 'livedot ' + state;
  setText('livetext', label);
}

function applyStats(s) {
  setText('stored', s.stored);
  setText('stored-sub', s.overhead + ' trash & parts');
  setText('objects', s.objects);
  setText('requests', s.requests);
  setText('requests-sub', s.authFails + ' auth failures');
  setText('uptime', s.uptime);
  drawSpark(s.hours);
  drawMix(s.statusMix);
  updateRows(s.rows);
}

function connect() {
  if (stream || !document.body.hasAttribute('data-live')) return;
  stream = new EventSource('/admin/events');

  stream.addEventListener('open', function () { liveState('on', 'live'); });

  stream.addEventListener('stats', function (e) {
    liveState('on', 'live');
    try { applyStats(JSON.parse(e.data)); } catch (err) { /* skip a bad frame */ }
  });

  // The seed burst arrives oldest-first and should not animate; anything after
  // the page has settled is a real event and should.
  var settled = false;
  setTimeout(function () { settled = true; }, 400);
  stream.addEventListener('op', function (e) {
    try { addOp(JSON.parse(e.data), settled); } catch (err) { /* skip a bad frame */ }
  });

  // EventSource reconnects on its own; this only reflects that in the UI.
  stream.addEventListener('error', function () {
    liveState('off', 'reconnecting');
  });
}

function disconnect() {
  if (!stream) return;
  stream.close();
  stream = null;
}

// htmx swaps #main without reloading, so the stream is torn down and rebuilt
// around each navigation — the dashboard has live targets and the bucket page
// does not.
document.addEventListener('htmx:beforeSwap', disconnect);
document.addEventListener('htmx:afterSettle', function () {
  if (document.getElementById('feed')) connect();
});

// A backgrounded tab does not need a stream held open for it.
document.addEventListener('visibilitychange', function () {
  if (document.hidden) { disconnect(); liveState('', 'paused'); }
  else if (document.getElementById('feed')) connect();
});

if (document.readyState === 'loading') {
  document.addEventListener('DOMContentLoaded', connect);
} else {
  connect();
}
