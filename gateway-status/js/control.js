// Manual scaling from the dashboard (the gateway's /control/ routes).
//
// The page stays read-only for everyone. Someone with the control token can unlock the controls;
// the token is kept in sessionStorage, so it goes away when the tab is closed, and it is only ever
// sent to /control/ on this page's own origin. The address bar can point the page at another
// /status (?status=...), but never at another control URL: that would hand the token to whoever
// wrote the link.

const KEY = 'go-podless:control-token';

/** The /control/ base URL: <meta name="control-url"> or /control/, and only on this origin. */
export function controlBase() {
  const meta = document.querySelector('meta[name="control-url"]')?.content || '/control/';
  try {
    const u = new URL(meta.endsWith('/') ? meta : `${meta}/`, location.href);
    return u.origin === location.origin ? u : null;
  } catch { return null; }
}

const read = () => { try { return sessionStorage.getItem(KEY) || ''; } catch { return ''; } };
const write = (v) => { try { v ? sessionStorage.setItem(KEY, v) : sessionStorage.removeItem(KEY); } catch { /* storage off */ } };

/** Thrown for any answer other than success; status 401 means the token is no longer valid. */
export class ControlError extends Error {
  constructor(status, message) { super(message); this.status = status; }
}

async function call(base, token, method, path, body) {
  // Not Authorization: a proxy's basic_auth in front of the dashboard may need that one.
  const headers = { 'X-Control-Token': token };
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  const r = await fetch(new URL(path, base), {
    method, headers, body: body === undefined ? undefined : JSON.stringify(body),
    cache: 'no-store', credentials: 'omit', redirect: 'error',
  });
  if (r.ok) return r.status === 204 ? null : r.json();
  let msg = `HTTP ${r.status}`;
  try { msg = (await r.json()).error || msg; } catch { /* not JSON */ }
  throw new ControlError(r.status, msg);
}

/** The controls' state: whether they are unlocked, and the calls that need the token. */
export function controller(base = controlBase()) {
  let token = base ? read() : '';
  const app = (a) => `apps/${encodeURIComponent(a.namespace)}/${encodeURIComponent(a.name)}/replicas`;
  const guard = async (p) => {
    try { return await p; } catch (e) { if (e.status === 401) { token = ''; write(''); } throw e; }
  };
  return {
    get available() { return base != null; },
    get unlocked() { return token !== ''; },
    /** Checks the token with the gateway and keeps it if it is right. */
    async unlock(candidate) {
      const tok = String(candidate || '').trim();
      if (!base || !tok) throw new ControlError(401, 'no token');
      await call(base, tok, 'GET', 'session');
      token = tok; write(tok);
    },
    lock() { token = ''; write(''); },
    /** Scales the app to n replicas and holds it there. */
    hold(a, n) { return guard(call(base, token, 'PUT', app(a), { replicas: n })); },
    /** Hands the app back to the gateway's own scaling. */
    release(a) { return guard(call(base, token, 'DELETE', app(a))); },
    /** Starts a load test against the app: { requests, concurrency, path }. The gateway checks the values. */
    loadStart(a, opts) {
      const p = `apps/${encodeURIComponent(a.namespace)}/${encodeURIComponent(a.name)}/loadtest`;
      return guard(call(base, token, 'POST', p, opts));
    },
    /** The load test in progress, or the last one. */
    loadState() { return guard(call(base, token, 'GET', 'loadtest')); },
    /** Stops the load test in progress. */
    loadStop() { return guard(call(base, token, 'DELETE', 'loadtest')); },
  };
}
