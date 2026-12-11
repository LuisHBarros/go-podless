// Load tests from the dashboard (the gateway's /control/apps/{ns}/{name}/loadtest routes).
//
// Unlocked with the same control token as manual scaling. The gateway does the work: it sends the
// requests to its own app port with the app's host, runs one test at a time (stopping it after its
// maximum length; the count itself has no upper limit) and keeps the last result, so a reloaded page finds the run again. This module only asks for a run,
// polls its progress once a second while it goes, and draws the result.

import { esc } from './iso.js';
import { t, fmtNum } from './i18n.js';

const $ = (id) => document.getElementById(id);
const POLL_MS = 1000;
// Above this, the page asks once more before it starts the run.
const CONFIRM_ABOVE = 10000;

const n0 = (v) => fmtNum(Math.round(v));
const msTxt = (v) => (v >= 1000 ? `${fmtNum(v / 1000, { maximumFractionDigits: 2 })} s` : `${fmtNum(v, { maximumFractionDigits: v < 10 ? 2 : 0 })} ms`);
const clock = (s) => `${Math.floor(s / 60)}:${String(Math.floor(s % 60)).padStart(2, '0')}`;

/**
 * Wires the load-test dialog and the result panel. ctl is the controller from control.js;
 * onAuthLost runs when the gateway stops accepting the token; redraw redraws the apps table, whose
 * buttons are disabled while a run goes.
 */
export function loadTestUI(ctl, { onAuthLost, redraw }) {
  let state = null; // last answer of GET /control/loadtest
  let loaded = false; // asked the gateway at least once since the unlock
  let timer = 0;
  let target = null; // app the dialog is open for
  let lastLen = { requests: 1000, concurrency: 50, path: '/' };
  let stopping = 0; // id of the run Stop was pressed for, until the gateway reports it ended

  const running = () => state?.state === 'running';

  function fail(e) {
    if (e.status === 401) { reset(); onAuthLost(); return; }
    say(t('lt.err', { msg: e.message }), true);
  }

  function say(msg, bad = false) {
    const el = $('lt-msg');
    el.hidden = !msg; el.textContent = msg || ''; el.classList.toggle('warn', bad);
  }

  function schedule() {
    clearTimeout(timer);
    if (running()) timer = setTimeout(() => void refresh(), POLL_MS);
  }

  async function refresh() {
    if (!ctl.unlocked) return;
    const was = running();
    try {
      state = await ctl.loadState();
      loaded = true;
    } catch (e) {
      // A gateway from before load tests has no such route: leave the panel hidden.
      if (e.status === 404) { state = null; draw(); return; }
      fail(e); return;
    }
    draw();
    if (was !== running()) redraw();
    schedule();
  }

  function reset() {
    clearTimeout(timer);
    state = null; loaded = false;
    draw(); say('');
  }

  /** The button for one app's row. Disabled while any run goes, since the gateway runs one at a time. */
  function button(a) {
    const busy = running() ? ' disabled title="' + esc(t('lt.busy')) + '"' : '';
    return `<button type="button" data-act="load" aria-label="${esc(t('lt.btn.aria', { app: a.name }))}"${busy}>${esc(t('lt.btn'))}</button>`;
  }

  /** Called whenever the table is drawn with the controls shown: draws the panel, and loads the last run once. */
  function shown() {
    draw();
    if (!loaded && ctl.unlocked) { loaded = true; void refresh(); }
  }

  /** Hides the panel while the controls are not shown (locked, or another /status on screen). */
  function hide() { $('lt').hidden = true; }

  function open(a) {
    target = a;
    const maxC = state?.maxConcurrency ?? 200, maxMin = Math.round((state?.maxSeconds ?? 900) / 60);
    $('lt-title').textContent = t('lt.title', { app: a.name });
    $('lt-host').textContent = a.host;
    $('lt-n').value = String(lastLen.requests);
    $('lt-n-hint').textContent = t('lt.n.hint', { minutes: n0(maxMin) });
    $('lt-c').max = String(maxC); $('lt-c').value = String(Math.min(lastLen.concurrency, maxC));
    $('lt-path').value = lastLen.path;
    $('lt-form-msg').textContent = '';
    $('lt-dialog').showModal();
    $('lt-n').select();
  }

  // Whole numbers in range; the gateway checks again, this only saves a round trip.
  function whole(id, max) {
    const raw = $(id).value.trim();
    if (!/^\d+$/.test(raw)) return null;
    const v = Number(raw);
    return v >= 1 && v <= max ? v : null;
  }

  async function submit(e) {
    e.preventDefault();
    const a = target, maxC = Number($('lt-c').max);
    // No upper limit on the count; MAX_SAFE_INTEGER only keeps the number exact in JSON.
    const requests = whole('lt-n', Number.MAX_SAFE_INTEGER), concurrency = whole('lt-c', maxC);
    const path = $('lt-path').value.trim() || '/';
    if (requests == null) { $('lt-form-msg').textContent = t('lt.bad.n'); return; }
    if (concurrency == null) { $('lt-form-msg').textContent = t('lt.bad.c', { max: n0(maxC) }); return; }
    if (!path.startsWith('/') || path.startsWith('//')) { $('lt-form-msg').textContent = t('lt.bad.path'); return; }
    if (requests > CONFIRM_ABOVE && !confirm(t('lt.confirm', { n: n0(requests), app: a.name }))) return;
    const btn = e.submitter;
    if (btn) btn.disabled = true;
    try {
      state = await ctl.loadStart(a, { requests, concurrency, path });
      lastLen = { requests, concurrency, path };
      $('lt-dialog').close();
      say('');
      draw(); redraw(); schedule();
    } catch (err) {
      if (err.status === 401) { $('lt-dialog').close(); reset(); onAuthLost(); return; }
      $('lt-form-msg').textContent = err.status === 409 ? t('lt.busy') : t('lt.err', { msg: err.message });
      if (err.status === 409) void refresh();
    } finally {
      if (btn) btn.disabled = false;
    }
  }

  async function stop() {
    stopping = state?.id ?? 0;
    draw();
    try {
      state = await ctl.loadStop();
    } catch (e) { fail(e); return; }
    draw(); schedule();
  }

  let drawn = ''; // the panel's markup, so an unchanged panel is not rebuilt (that would drop focus from Stop)
  function draw() {
    const box = $('lt');
    let html = '';
    if (ctl.unlocked && state && state.state !== 'idle') {
      html = head(state) + (state.state === 'running' ? progress(state) : result(state));
    }
    box.hidden = !html;
    if (html !== drawn) { box.innerHTML = html; drawn = html; }
  }

  function head(s) {
    const tone = { running: 'wake', done: 'run', stopped: 'stop' }[s.state];
    const label = t(`lt.state.${s.state}`);
    return `<div class="lt-head"><h3>${esc(t('lt.head', { app: s.name }))}</h3>`
      + `<span class="chip c-${tone}">${esc(label)}</span>${stopButton(s)}</div>`
      + `<p class="lt-what muted">${esc(t('lt.what', { n: n0(s.requests), c: n0(s.concurrency), host: s.host, path: s.path }))}</p>`;
  }

  function stopButton(s) {
    if (s.state !== 'running') return '';
    const asked = stopping === s.id;
    const attr = asked ? ' disabled' : '';
    const label = t(asked ? 'lt.stopping' : 'lt.stop');
    return `<button type="button" data-lt="stop"${attr}>${esc(label)}</button>`;
  }

  $('lt-form').addEventListener('submit', (e) => void submit(e));
  $('lt-cancel').addEventListener('click', () => $('lt-dialog').close());
  $('lt').addEventListener('click', (e) => { if (e.target.closest('button[data-lt="stop"]')) void stop(); });

  return { button, open, shown, hide, reset, get running() { return running(); } };
}

function progress(s) {
  const pct = s.requests ? (s.done / s.requests) * 100 : 0;
  const rate = s.elapsedSeconds > 0 ? s.done / s.elapsedSeconds : 0;
  return `<div class="lt-bar"><span class="meter"><i style="width:${Math.max(1, Math.min(100, pct)).toFixed(1)}%"></i></span>`
    + `<span class="num">${esc(t('lt.progress', { done: n0(s.done), total: n0(s.requests) }))}</span></div>`
    + `<p class="muted">${esc(t('lt.running', { t: clock(s.elapsedSeconds), rps: n0(rate) }))}</p>`;
}

function chip(tone, text) {
  return `<span class="chip ${tone}">${esc(text)}</span>`;
}

function firstText(f) {
  if (f.error) return t('lt.first.err', { err: f.error });
  return t('lt.first.ok', { code: f.status, t: msTxt(f.ms) });
}

function cell([k, v, bad]) {
  const cls = bad ? 'warn' : '';
  return `<div><dt>${esc(k)}</dt><dd class="${cls}">${esc(v)}</dd></div>`;
}

function result(s) {
  const r = s.result;
  if (!r) return '';
  const codes = Object.entries(r.statuses).sort(([a], [b]) => a - b)
    .map(([code, n]) => chip(code < 400 ? 'c-run' : 'c-wake', `HTTP ${code} · ${n0(n)}`));
  const errs = Object.entries(r.errors).sort(([, a], [, b]) => b - a)
    .map(([kind, n]) => chip('c-wake', `${kind} · ${n0(n)}`));
  const cells = [
    [t('lt.sent'), t('lt.sent.v', { sent: n0(r.sent), total: n0(s.requests) })],
    [t('lt.failed'), n0(r.failed), r.failed > 0],
    [t('lt.first'), firstText(r.first), !!r.first.error || r.first.status >= 400],
    ['p50', msTxt(r.latencyMs.p50)], ['p95', msTxt(r.latencyMs.p95)], ['p99', msTxt(r.latencyMs.p99)], ['max', msTxt(r.latencyMs.max)],
    [t('lt.rps'), t('lt.rps.v', { rps: n0(r.requestsPerSecond) })],
    [t('lt.took'), clock(s.elapsedSeconds)],
  ];
  const chips = codes.concat(errs).join('') || `<span class="muted">${esc(t('lt.none'))}</span>`;
  return `<dl class="lt-grid">${cells.map(cell).join('')}</dl>`
    + `<div class="lt-codes">${chips}</div>`
    + `<p class="muted lt-note">${esc(t('lt.note'))}</p>`;
}
