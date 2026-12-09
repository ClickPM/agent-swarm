package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRound2IndexAuthTokenAndQueuedLogicNodeVerified(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node unavailable")
	}
	dir := t.TempDir()
	indexPath := filepath.Join(dir, "index.html")
	if err := os.WriteFile(indexPath, []byte(IndexHTML), 0o644); err != nil {
		t.Fatal(err)
	}
	harness := `
const fs = require('fs');
const vm = require('vm');
const assert = require('assert');
const html = fs.readFileSync(process.argv[2], 'utf8');
const match = html.match(/<script>\s*([\s\S]*)<\/script>\s*<\/body>/);
assert(match, 'main script not found');
const js = match[1];
new vm.Script(js); // parse the complete browser script

function extractFunction(src, signature) {
  const start = src.indexOf(signature);
  assert(start >= 0, signature + ' missing');
  const open = src.indexOf('{', start);
  let depth = 0;
  for (let i = open; i < src.length; i++) {
    if (src[i] === '{') depth++;
    else if (src[i] === '}') {
      depth--;
      if (depth === 0) return src.slice(start, i + 1);
    }
  }
  throw new Error('unterminated function ' + signature);
}
function storage() {
  const data = new Map();
  return {
    data,
    getItem(k) { return data.has(k) ? data.get(k) : null; },
    setItem(k, v) { data.set(k, String(v)); },
    removeItem(k) { data.delete(k); },
  };
}
function runConfig(search, sessionStorage, replaced) {
  const start = js.indexOf('const params = new URLSearchParams');
  const endMark = 'const CAN_LIVE = !!TOKEN && IS_HTTP && !WANT_SAMPLE;';
  const end = js.indexOf(endMark, start);
  assert(start >= 0 && end >= 0, 'config block missing');
  const code = js.slice(start, end + endMark.length) + '\n;({TOKEN, RUN, CAN_LIVE, EXPECT_LIVE, WANT_SAMPLE})';
  const ctx = {
    URLSearchParams,
    location: {search, pathname: '/index.html', hash: '', protocol: 'http:'},
    history: {replaceState(_a, _b, url) { replaced.push(url); }},
    sessionStorage,
    window: {},
  };
  return vm.runInNewContext(code, ctx);
}
const ss = storage();
const replaced = [];
const first = runConfig('?run=r1&token=secret-token', ss, replaced);
assert.strictEqual(first.TOKEN, 'secret-token');
assert.strictEqual(ss.getItem('swarm.token.r1'), 'secret-token');
assert.strictEqual(replaced.length, 1);
assert(!replaced[0].includes('token='), 'token was not scrubbed from URL: ' + replaced[0]);
assert(replaced[0].includes('run=r1'));
const second = runConfig('?run=r1', ss, []);
assert.strictEqual(second.TOKEN, 'secret-token', 'reload did not recover session token');
assert.strictEqual(second.CAN_LIVE, true);

async function bootCases() {
  const showAuth = extractFunction(js, 'function showAuthBanner');
  const clearTok = extractFunction(js, 'function clearSessionToken');
  const bootSrc = extractFunction(js, 'async function boot');

  async function runBoot(opts) {
    const banner = {textContent: '', hidden: true};
    const calls = {sample: 0, render: 0, subscribe: 0, conn: []};
    const ctx = {
      console,
      CAN_LIVE: opts.canLive,
      EXPECT_LIVE: opts.expectLive,
      TOKEN_KEY: 'swarm.token.r1',
      sessionStorage: opts.sessionStorage,
      $: id => id === 'authBanner' ? banner : ({}),
      S: {mode: 'sample'},
      setConn: (a, b) => calls.conn.push([a, b]),
      render: () => { calls.render++; },
      subscribe: () => { calls.subscribe++; },
      applySnap: x => x,
      loadSample: () => { calls.sample++; return {}; },
      hideAuthBanner: () => { banner.hidden = true; },
      api: opts.api,
    };
    vm.runInNewContext(showAuth + '\n' + clearTok + '\n' + bootSrc + '\nthis.__boot = boot;', ctx);
    await ctx.__boot();
    return {banner, calls, mode: ctx.S.mode};
  }

  const missing = await runBoot({
    canLive: false,
    expectLive: true,
    sessionStorage: storage(),
    api: async () => { throw new Error('must not fetch'); },
  });
  assert.strictEqual(missing.banner.textContent, 'Authentication Required · Token Missing');
  assert.strictEqual(missing.mode, 'auth_error');
  assert.strictEqual(missing.calls.sample, 0, 'missing token loaded sample data');

  const authStorage = storage();
  authStorage.setItem('swarm.token.r1', 'secret-token');
  const unauthorized = await runBoot({
    canLive: true,
    expectLive: true,
    sessionStorage: authStorage,
    api: async () => { const e = new Error('unauthorized'); e.status = 401; throw e; },
  });
  assert.strictEqual(unauthorized.banner.textContent, 'Authentication Required · Token Missing or Invalid');
  assert.strictEqual(unauthorized.mode, 'auth_error');
  assert.strictEqual(authStorage.getItem('swarm.token.r1'), null, '401 did not clear session token');
  assert.strictEqual(unauthorized.calls.sample, 0, '401 loaded sample data');
}
(async () => {
  await bootCases();
  assert(js.includes("status('Queued · '"), 'honest queued composer status missing');
  assert(js.includes('queued: !!(d.queued || d.status ==='), 'queued delivery state not tracked');
  assert(js.includes("+ (activeDlv && activeDlv.queued ? ' (queued)' : '')"), 'queued delivery label missing');
  assert(js.includes("S.mode === 'auth_error' || S.mode === 'offline'"), 'composer not disabled for auth/offline modes');
  console.log('web regression ok');
})().catch(err => { console.error(err && err.stack || err); process.exit(1); });
`
	harnessPath := filepath.Join(dir, "harness.js")
	if err := os.WriteFile(harnessPath, []byte(harness), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("node", harnessPath, indexPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node web regression failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "web regression ok") {
		t.Fatalf("unexpected node output: %s", out)
	}
}
