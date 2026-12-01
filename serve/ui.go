package serve

// uiPage is the whole web client: one HTML document, no build step, no
// dependencies. It exists to prove the API is usable by a browser — start a
// run, follow its events, answer a permission question, read the result —
// and to be a starting point someone can replace.
//
// The event stream is read with fetch() and a stream reader rather than
// EventSource: EventSource cannot send an Authorization header, and putting
// the token in a query string would write it into every access log.
const uiPage = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>auto-harness</title>
<style>
  :root { color-scheme: light dark; --line: #8884; }
  body { font: 14px/1.5 ui-sans-serif, system-ui, sans-serif; margin: 0; padding: 20px; max-width: 1100px; }
  h1 { font-size: 18px; margin: 0 0 4px; }
  h2 { font-size: 13px; text-transform: uppercase; letter-spacing: .06em; opacity: .6; margin: 16px 0 6px; }
  .row { display: flex; gap: 8px; align-items: center; flex-wrap: wrap; }
  input, textarea, button { font: inherit; padding: 6px 8px; border: 1px solid var(--line); border-radius: 6px; background: canvas; color: inherit; }
  textarea { width: 100%; min-height: 64px; resize: vertical; }
  button { cursor: pointer; }
  button.primary { background: #2b6cb0; color: #fff; border-color: #2b6cb0; }
  main { display: grid; grid-template-columns: 2fr 1fr; gap: 20px; }
  pre { border: 1px solid var(--line); border-radius: 8px; padding: 10px; height: 52vh; overflow: auto; margin: 0; white-space: pre-wrap; word-break: break-word; }
  ul { list-style: none; padding: 0; margin: 0; display: grid; gap: 8px; }
  li { border: 1px solid var(--line); border-radius: 8px; padding: 10px; }
  .muted { opacity: .6; }
  .tag { font-size: 12px; padding: 1px 6px; border: 1px solid var(--line); border-radius: 999px; }
</style>
</head>
<body>
<h1>auto-harness</h1>
<div class="row muted">
  <span class="tag" id="status">idle</span>
  <span id="runid"></span>
</div>

<h2>Token</h2>
<div class="row">
  <input id="token" type="password" placeholder="bearer token (leave empty if the server has none)" style="flex:1">
</div>

<h2>Prompt</h2>
<textarea id="prompt" placeholder="Describe the task…"></textarea>
<div class="row" style="margin-top:8px">
  <button class="primary" id="start">Start run</button>
  <button id="abort" disabled>Abort</button>
</div>

<main>
  <section>
    <h2>Events</h2>
    <pre id="events"></pre>
  </section>
  <section>
    <h2>Sessions</h2>
    <ul id="sessions"><li class="muted">no sessions yet</li></ul>
    <h2>Approvals</h2>
    <ul id="approvals"><li class="muted">nothing waiting</li></ul>
  </section>
</main>

<script>
'use strict';
const $ = (id) => document.getElementById(id);
const tokenBox = $('token');
tokenBox.value = localStorage.getItem('harness-token') || '';
tokenBox.addEventListener('change', () => localStorage.setItem('harness-token', tokenBox.value));

function headers() {
  const bearer = tokenBox.value.trim();
  const out = { 'Content-Type': 'application/json' };
  if (bearer) out['Authorization'] = 'Bearer ' + bearer;
  return out;
}

let currentRun = '';
let controller = null;

function setStatus(text) { $('status').textContent = text; }
function log(line) {
  const box = $('events');
  box.textContent += line + '\n';
  box.scrollTop = box.scrollHeight;
}

async function startRun() {
  const prompt = $('prompt').value.trim();
  if (!prompt) return;
  setStatus('starting');
  const response = await fetch('/v1/runs', { method: 'POST', headers: headers(), body: JSON.stringify({ prompt }) });
  follow(response);
}

// resumeSession appends a run to a session this server already knows. The
// prompt box carries the new message; the history comes from the session file,
// not from this page.
async function resumeSession(sessionID) {
  const prompt = $('prompt').value.trim();
  if (!prompt) { setStatus('type a prompt to continue'); return; }
  setStatus('starting');
  const response = await fetch('/v1/sessions/' + encodeURIComponent(sessionID) + '/runs', {
    method: 'POST', headers: headers(), body: JSON.stringify({ prompt }),
  });
  follow(response);
}

// follow reads a start response and streams the run it names. A 409 means the
// session is busy with another run, a 404 that it no longer exists: both are
// shown where the events go instead of only in the console.
async function follow(response) {
  const body = await response.json();
  if (!response.ok) {
    log('error: ' + (body.error || response.status));
    setStatus(response.status === 409 ? 'session busy' : 'error');
    pollSessions();
    return;
  }
  currentRun = body.id;
  $('runid').textContent = 'run ' + body.id + ' · session ' + body.session_id;
  $('abort').disabled = false;
  $('events').textContent = '';
  setStatus('streaming');
  stream(body.events || ('/v1/runs/' + body.id + '/events'));
  pollSessions();
}

async function stream(path) {
  controller = new AbortController();
  const response = await fetch(path, { headers: headers(), signal: controller.signal });
  if (!response.ok || !response.body) { setStatus('stream closed'); return; }
  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  let buffer = '';
  while (true) {
    const { value, done } = await reader.read();
    if (done) break;
    buffer += decoder.decode(value, { stream: true });
    let index;
    while ((index = buffer.indexOf('\n\n')) >= 0) {
      const frame = buffer.slice(0, index);
      buffer = buffer.slice(index + 2);
      for (const line of frame.split('\n')) {
        if (line.startsWith('data: ')) showRecord(line.slice(6));
        if (line === 'event: end') { setStatus('finished'); $('abort').disabled = true; }
      }
    }
  }
  if ($('status').textContent === 'streaming') setStatus('finished');
}

// showRecord renders one JSONL record compactly: text deltas read as prose,
// everything else as a labelled line.
function showRecord(raw) {
  let record;
  try { record = JSON.parse(raw); } catch (err) { log(raw); return; }
  const type = record.type || record.event || 'event';
  if (type === 'message_update' && record.delta) { $('events').textContent += record.delta; return; }
  if (type === 'message_end' && record.message && record.message.text) { log('\n[' + type + '] ' + record.message.text); return; }
  if (type === 'tool_execution_start' || type === 'tool_execution_end') {
    log('[' + type + '] ' + (record.tool || record.name || ''));
    return;
  }
  log('(' + type + ') ' + JSON.stringify(record).slice(0, 400));
}

async function abortRun() {
  if (!currentRun) return;
  await fetch('/v1/runs/' + currentRun + '/abort', { method: 'POST', headers: headers() });
  setStatus('aborting');
}

async function pollApprovals() {
  try {
    const response = await fetch('/v1/approvals', { headers: headers() });
    if (!response.ok) return;
    const body = await response.json();
    const list = $('approvals');
    if (!body.approvals || body.approvals.length === 0) {
      list.innerHTML = '<li class="muted">nothing waiting</li>';
      return;
    }
    list.innerHTML = '';
    for (const item of body.approvals) {
      const li = document.createElement('li');
      const title = document.createElement('div');
      title.textContent = item.tool + (item.reason ? ' — ' + item.reason : '');
      const meta = document.createElement('div');
      meta.className = 'muted';
      meta.textContent = 'run ' + item.run_id + ' · asked ' + item.asked_at;
      const args = document.createElement('pre');
      args.style.height = 'auto';
      args.textContent = JSON.stringify(item.args || {}, null, 2);
      const allow = document.createElement('button');
      allow.className = 'primary';
      allow.textContent = 'Allow';
      allow.onclick = () => decide(item.id, true);
      const deny = document.createElement('button');
      deny.textContent = 'Deny';
      deny.onclick = () => decide(item.id, false);
      const row = document.createElement('div');
      row.className = 'row';
      row.append(allow, deny);
      li.append(title, meta, args, row);
      list.append(li);
    }
  } catch (err) { /* the server may be restarting */ }
}

// pollSessions renders the sessions this server knows, each with a Continue
// button: resuming is the point of the list, so the entry point lives on the
// row rather than behind another form. A session with a live run says so and
// its button still shows the 409 if someone tries.
async function pollSessions() {
  try {
    const response = await fetch('/v1/sessions', { headers: headers() });
    if (!response.ok) return;
    const body = await response.json();
    const list = $('sessions');
    const rows = body.sessions || [];
    if (rows.length === 0) {
      list.innerHTML = '<li class="muted">no sessions yet</li>';
      return;
    }
    list.innerHTML = '';
    for (const item of rows) {
      const li = document.createElement('li');
      const name = document.createElement('div');
      name.textContent = item.session_id;
      const meta = document.createElement('div');
      meta.className = 'muted';
      meta.textContent = 'run ' + item.run_id + (item.busy ? ' · running' : ' · idle');
      const resume = document.createElement('button');
      resume.textContent = 'Continue';
      resume.disabled = Boolean(item.busy);
      resume.onclick = () => resumeSession(item.session_id);
      const row = document.createElement('div');
      row.className = 'row';
      row.append(resume);
      li.append(name, meta, row);
      list.append(li);
    }
  } catch (err) { /* the server may be restarting */ }
}

async function decide(id, allow) {
  await fetch('/v1/approvals/' + id, { method: 'POST', headers: headers(), body: JSON.stringify({ allow }) });
  pollApprovals();
}

$('start').onclick = startRun;
$('abort').onclick = abortRun;
setInterval(pollApprovals, 2000);
setInterval(pollSessions, 2000);
pollApprovals();
pollSessions();
</script>
</body>
</html>
`
