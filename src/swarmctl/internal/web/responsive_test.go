package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestResponsiveLayoutEngineAndStructureNodeVerified(t *testing.T) {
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
const lm = html.match(/<script(?: id="swarm-layout-engine")?>\s*([\s\S]*?)<\/script>\s*<\/head>/);
assert(lm, 'synchronous layout engine missing before </head>');
const layoutSrc = lm[1];
new vm.Script(layoutSrc);
const mm = html.match(/<script>\s*([\s\S]*)<\/script>\s*<\/body>/);
assert(mm, 'main script not found');
const mainSrc = mm[1];
new vm.Script(mainSrc);

for (const needle of [
  '<!-- SWARM_CONFIG -->',
  '.top{grid-row:1}', '.strip{grid-row:2}', '.body{grid-row:3}', '.comp{grid-row:4}',
  '@container top (max-width:720px)', '@container top (max-width:600px)',
  '.pin:not([hidden])+.feedw{border-top:1px solid var(--line)}',
  'id="lay"', 'id="strip"', 'id="drawer"', 'class: \'olist\'', 'scroll own-matrix',
  '"seq":24'
]) assert(html.includes(needle), 'missing structure: ' + needle);
assert(!html.includes('id="tab-roster"'), 'roster tab still present');
assert(!html.includes('id="v-roster"'), 'roster view still present');

function storage(seed, throwing) {
  const data = new Map(Object.entries(seed || {}));
  return {
    data,
    getItem(k) { if (throwing) throw new Error('denied'); return data.has(k) ? data.get(k) : null; },
    setItem(k, v) { if (throwing) throw new Error('denied'); data.set(k, String(v)); },
    removeItem(k) { if (throwing) throw new Error('denied'); data.delete(k); },
  };
}
function CustomEvent(type, opts) { this.type = type; this.detail = opts && opts.detail; }
function createEnv(w, h, search, hash, stored, throwingStorage) {
  const root = {
    clientWidth: w,
    clientHeight: h,
    dataset: {},
    style: {props: {}, setProperty(k, v) { this.props[k] = v; }},
  };
  const location = {search: search || '', pathname: '/index.html', hash: hash || '', protocol: 'http:'};
  const replaced = [];
  const history = {replaceState(_a, _b, url) {
    replaced.push(url);
    const match = String(url).match(/^[^?#]*(\?[^#]*)?(#.*)?$/);
    location.search = match[1] || '';
    location.hash = match[2] || '';
  }};
  const events = [];
  const window = {
    innerWidth: w,
    innerHeight: h,
    addEventListener() {},
    dispatchEvent(ev) { events.push(ev); },
  };
  const localStorage = storage(stored, throwingStorage);
  const ctx = {
    window,
    document: {documentElement: root, body: null, addEventListener() {}},
    location,
    history,
    localStorage,
    URLSearchParams,
    CustomEvent,
    setTimeout,
    clearTimeout,
    Date,
    console,
  };
  vm.createContext(ctx);
  new vm.Script(layoutSrc).runInContext(ctx);
  return {ctx, root, window, location, history, replaced, events, localStorage, api: window.SwarmLayout};
}
function resize(env, w, h) {
  env.root.clientWidth = w;
  env.root.clientHeight = h;
  env.window.innerWidth = w;
  env.window.innerHeight = h;
  env.api.refresh();
  return env.api.layout;
}
function runTokenConfig(env) {
  const start = mainSrc.indexOf('const params = new URLSearchParams');
  const endMark = 'const CAN_LIVE = !!TOKEN && IS_HTTP && !WANT_SAMPLE;';
  const end = mainSrc.indexOf(endMark, start);
  assert(start >= 0 && end >= 0, 'token config block missing');
  env.ctx.sessionStorage = storage();
  new vm.Script(mainSrc.slice(start, end + endMark.length)).runInContext(env.ctx);
}

(async () => {
  const matrix = [
    [640, 1040, 'portrait'], [420, 900, 'compact'], [360, 800, 'compact'],
    [900, 1200, 'portrait'], [1000, 980, 'portrait'], [700, 600, 'portrait'],
    [1100, 700, 'landscape'], [1280, 800, 'landscape'], [1707, 1067, 'landscape'],
  ];
  for (const [w, h, want] of matrix) {
    const env = createEnv(w, h, '', '', {});
    assert.strictEqual(env.api.layout, want, w + 'x' + h + ' resolved ' + env.api.layout);
  }
  let env = createEnv(1100, 700, '', '', {});
  assert.strictEqual(resize(env, 0, 0), 'landscape', 'zero size did not preserve previous layout');
  assert.strictEqual(createEnv(0, 0, '', '', {}).api.layout, 'portrait', 'zero-size initial default');

  env = createEnv(1100, 700, '', '', {});
  assert.strictEqual(resize(env, 880, 800), 'landscape');
  assert.strictEqual(resize(env, 850, 800), 'portrait');
  assert.strictEqual(resize(env, 880, 800), 'portrait');
  assert.strictEqual(resize(env, 900, 800), 'landscape');
  env = createEnv(1000, 800, '', '', {});
  assert.strictEqual(env.api.layout, 'landscape');
  assert.strictEqual(resize(env, 1000, 1020), 'landscape');
  assert.strictEqual(resize(env, 1000, 1100), 'portrait');
  env = createEnv(510, 900, '', '', {});
  assert.strictEqual(env.api.layout, 'compact');
  assert.strictEqual(resize(env, 535, 900), 'compact');
  assert.strictEqual(resize(env, 544, 900), 'portrait');

  env = createEnv(1000, 800, '', '', {});
  assert.strictEqual(env.api.layout, 'landscape');
  assert.strictEqual(resize(env, 800, 800), 'portrait');
  assert.strictEqual(resize(env, 1000, 800), 'landscape');
  assert.strictEqual(resize(env, 800, 800), 'portrait');
  assert.strictEqual(resize(env, 1000, 800), 'portrait', 'fourth rapid flip should be deferred by flap guard');
  await new Promise(resolve => setTimeout(resolve, 930));
  assert.strictEqual(env.api.layout, 'landscape', 'deferred flip did not apply after holdUntil');

  env = createEnv(1280, 800, '?layout=portrait', '', {'swarm.layout': 'landscape'});
  assert.strictEqual(env.api.mode, 'portrait');
  assert.strictEqual(env.api.source, 'url');
  assert.strictEqual(env.localStorage.getItem('swarm.layout'), 'landscape', 'URL mode overwrote storage');
  env = createEnv(1280, 800, '', '', {'swarm.layout': 'portrait'});
  assert.strictEqual(env.api.mode, 'portrait');
  assert.strictEqual(env.api.source, 'storage');
  env = createEnv(1707, 1067, '?layout=portrait&col=480', '', {});
  assert.strictEqual(env.api.layout, 'compact', 'forced portrait col width did not drive compact');
  assert.strictEqual(env.api.state().pcol, 480);
  env = createEnv(1000, 800, '?layout=portrait&col=5000', '', {});
  assert.strictEqual(env.root.style.props['--pcol'], '1200px');
  env = createEnv(1000, 800, '?layout=portrait&col=10', '', {});
  assert.strictEqual(env.root.style.props['--pcol'], '360px');
  env = createEnv(1000, 800, '', '', {}, true);
  env.api.setMode('portrait');
  assert.strictEqual(env.api.mode, 'portrait', 'throwing localStorage crashed setMode');

  env = createEnv(1280, 800, '?run=r1&token=secret-token&layout=portrait', '#board', {});
  runTokenConfig(env);
  assert.strictEqual(env.location.search, '?run=r1&layout=portrait', 'token scrub precondition failed: ' + env.location.search);
  env.api.setMode('auto');
  let url = env.replaced[env.replaced.length - 1];
  assert(url.includes('run=r1'), 'rewritten URL lost run: ' + url);
  assert(url.includes('#board'), 'rewritten URL lost hash: ' + url);
  assert(!url.includes('layout='), 'rewritten URL kept layout: ' + url);
  assert(!url.includes('token='), 'rewritten URL leaked token: ' + url);
  assert.strictEqual(env.localStorage.getItem('swarm.layout'), null);

  env = createEnv(1280, 800, '?run=r1&token=secret-token&layout=landscape', '#board', {});
  env.api.setMode('auto');
  url = env.replaced[env.replaced.length - 1];
  assert(url.includes('run=r1'), 'unscrubbed rewrite lost run: ' + url);
  assert(!url.includes('layout='), 'unscrubbed rewrite kept layout: ' + url);
  assert(!url.includes('token='), 'unscrubbed rewrite leaked token: ' + url);

  console.log('responsive web ok');
})().catch(err => { console.error(err && err.stack || err); process.exit(1); });
`
	harnessPath := filepath.Join(dir, "harness.js")
	if err := os.WriteFile(harnessPath, []byte(harness), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("node", harnessPath, indexPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node responsive regression failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "responsive web ok") {
		t.Fatalf("unexpected node output: %s", out)
	}
}

func writeNodeHarness(t *testing.T, dir, name, harness string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(harness), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestWebURLRewritesNeverLeakTokenNodeVerified(t *testing.T) {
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
const lm = html.match(/<script(?: id="swarm-layout-engine")?>\s*([\s\S]*?)<\/script>\s*<\/head>/);
assert(lm, 'layout engine missing');
const layoutSrc = lm[1];
const mm = html.match(/<script>\s*([\s\S]*)<\/script>\s*<\/body>/);
assert(mm, 'main script not found');
const mainSrc = mm[1];

function storage() {
  const data = new Map();
  return {
    data,
    getItem(k) { return data.has(k) ? data.get(k) : null; },
    setItem(k, v) { data.set(k, String(v)); },
    removeItem(k) { data.delete(k); },
  };
}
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
function createEnv(w, h, search, hash, failures) {
  const root = {clientWidth: w, clientHeight: h, dataset: {}, style: {props: {}, setProperty(k, v) { this.props[k] = v; }}};
  const location = {search: search || '', pathname: '/index.html', hash: hash || '', protocol: 'http:'};
  const replaced = [];
  let failuresLeft = failures || 0;
  const history = {replaceState(_a, _b, url) {
    if (failuresLeft > 0) { failuresLeft--; throw new Error('replaceState denied'); }
    replaced.push(String(url));
    const match = String(url).match(/^[^?#]*(\?[^#]*)?(#.*)?$/);
    location.search = match[1] || '';
    location.hash = match[2] || '';
  }};
  const window = {innerWidth: w, innerHeight: h, addEventListener() {}, dispatchEvent() {}};
  const localStorage = storage();
  const ctx = {
    window,
    document: {documentElement: root, body: null, addEventListener() {}, querySelectorAll() { return []; }},
    location,
    history,
    localStorage,
    sessionStorage: storage(),
    URLSearchParams,
    CustomEvent: function CustomEvent(type, opts) { this.type = type; this.detail = opts && opts.detail; },
    setTimeout,
    clearTimeout,
    Date,
    console,
  };
  vm.createContext(ctx);
  new vm.Script(layoutSrc).runInContext(ctx);
  return {ctx, root, window, location, history, replaced, localStorage, api: window.SwarmLayout};
}
function runTokenConfig(env) {
  const start = mainSrc.indexOf('const params = new URLSearchParams');
  const endMark = 'const CAN_LIVE = !!TOKEN && IS_HTTP && !WANT_SAMPLE;';
  const end = mainSrc.indexOf(endMark, start);
  assert(start >= 0 && end >= 0, 'token config block missing');
  new vm.Script(mainSrc.slice(start, end + endMark.length)).runInContext(env.ctx);
}
function installSetView(env) {
  const src = extractFunction(mainSrc, 'function setView');
  env.ctx.S = {view: 'board', follow: false};
  env.ctx.VIEWS = ['board', 'overview', 'graph'];
  env.ctx.$ = () => ({hidden: false});
  env.ctx.drawGraph = () => {};
  env.ctx.toBottom = () => {};
  new vm.Script(src + '\nthis.__setView = setView;').runInContext(env.ctx);
  return env.ctx.__setView;
}
function assertClean(url, label) {
  assert(!url.includes('token='), label + ' leaked token: ' + url);
  assert(url.includes('run=r1'), label + ' lost run: ' + url);
}

const initial = '?run=r1&token=secret&layout=portrait';

// Scenario A: normal startup scrub, then view and layout rewrites must never reintroduce token.
let env = createEnv(1280, 800, initial, '#board', 0);
runTokenConfig(env);
const setViewA = installSetView(env);
setViewA('graph');
setViewA('overview');
env.api.setMode('auto');
env.api.setMode('landscape');
assert(env.replaced.length >= 3, 'scenario A did not rewrite URLs');
for (const url of env.replaced) assertClean(url, 'scenario A rewrite');
assert.strictEqual(env.location.search, '?run=r1', 'scenario A final search: ' + env.location.search);
assert.strictEqual(env.location.hash, '#overview', 'scenario A final hash: ' + env.location.hash);

// Scenario B: startup scrub fails, so the next view rewrite must remove token; layout rewrite removes layout too.
env = createEnv(1280, 800, initial, '#board', 1);
runTokenConfig(env);
assert.strictEqual(env.location.search, initial, 'scenario B failed-scrub precondition missing');
const setViewB = installSetView(env);
setViewB('graph');
let url = env.replaced[env.replaced.length - 1];
assertClean(url, 'scenario B setView rewrite');
assert.strictEqual(new URLSearchParams(env.location.search).get('layout'), 'portrait', 'scenario B setView should not drop layout yet: ' + env.location.search);
assert.strictEqual(env.location.hash, '#graph', 'scenario B setView hash: ' + env.location.hash);
env.api.setMode('auto');
url = env.replaced[env.replaced.length - 1];
assertClean(url, 'scenario B setMode rewrite');
assert(!url.includes('layout='), 'scenario B setMode kept layout: ' + url);
assert(url.includes('#graph'), 'scenario B setMode lost hash: ' + url);
assert.strictEqual(env.location.search, '?run=r1', 'scenario B final search: ' + env.location.search);

// Scenario C: token without layout must still make setMode rewrite and scrub the URL.
env = createEnv(1280, 800, '?run=r1&token=secret', '#board', 1);
runTokenConfig(env);
env.api.setMode('portrait');
url = env.replaced[env.replaced.length - 1];
assertClean(url, 'scenario C setMode rewrite');
assert.strictEqual(env.location.search, '?run=r1', 'scenario C final search: ' + env.location.search);

// Scenario D: even a same-view setView call must scrub a token left in location.search.
env = createEnv(1280, 800, '?run=r1&token=secret', '#board', 0);
const setViewD = installSetView(env);
setViewD('board');
url = env.replaced[env.replaced.length - 1];
assertClean(url, 'scenario D same-view setView rewrite');
assert.strictEqual(env.location.search, '?run=r1', 'scenario D final search: ' + env.location.search);
assert.strictEqual(env.location.hash, '#board', 'scenario D final hash: ' + env.location.hash);

console.log('url rewrite token scrub ok');
`
	harnessPath := writeNodeHarness(t, dir, "url-harness.js", harness)
	for _, tc := range []struct {
		name string
		path string
	}{
		{name: "IndexHTML", path: indexPath},
	} {
		cmd := exec.Command("node", harnessPath, tc.path)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s node URL rewrite regression failed: %v\n%s", tc.name, err, out)
		}
		if !strings.Contains(string(out), "url rewrite token scrub ok") {
			t.Fatalf("%s unexpected node output: %s", tc.name, out)
		}
	}
	mockPath := filepath.Join("..", "..", "..", "..", "design", "board-mockup-responsive.html")
	if data, err := os.ReadFile(mockPath); err == nil {
		copyPath := filepath.Join(dir, "board-mockup-responsive.html")
		if err := os.WriteFile(copyPath, data, 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("node", harnessPath, copyPath)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("board mockup node URL rewrite regression failed: %v\n%s", err, out)
		}
		if !strings.Contains(string(out), "url rewrite token scrub ok") {
			t.Fatalf("board mockup unexpected node output: %s", out)
		}
	}
}

func TestWebCompactGraphLabelTruncationNodeVerified(t *testing.T) {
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
const mm = html.match(/<script>\s*([\s\S]*)<\/script>\s*<\/body>/);
assert(mm, 'main script not found');
const mainSrc = mm[1];
assert(!mainSrc.includes('W < 420'), 'graph truncation still depends on W < 420');
assert(mainSrc.includes('text: labelText(id)'), 'drawGraph does not render labelText(id)');
assert(!mainSrc.includes('labelText(id, W)'), 'a graph call site still passes W to labelText');

const start = mainSrc.indexOf('const LABEL_CH');
const end = mainSrc.indexOf('function drawGraph()', start);
assert(start >= 0 && end > start, 'graph layout block missing');
const graphSrc = mainSrc.slice(start, end) + '\nthis.__g = {labelText, layout, fitViewBox, isCompactGraph};';
const root = {dataset: {layout: 'compact'}};
const ctx = {
  root,
  ROLE_ORDER: ['coordinator','designer','writer','implementer','verifier','tester','explorer'],
  roleOf: () => 'implementer',
  Math,
};
vm.createContext(ctx);
new vm.Script(graphSrc).runInContext(ctx);
const g = ctx.__g;
assert(g && g.labelText && g.layout && g.fitViewBox, 'graph functions were not exported');

const longID = 'very-long-implementer-agent-id';
function expectLabel(layoutMode, len) {
  root.dataset.layout = layoutMode;
  const label = g.labelText(longID);
  assert.strictEqual(label.length, len, layoutMode + ' long label: ' + label);
  assert(label.endsWith('…'), layoutMode + ' long label lacks ellipsis: ' + label);
}
expectLabel('compact', 13);
root.dataset.layout = 'compact';
assert.strictEqual(g.labelText(longID), '@very-long-i…');
assert.strictEqual(g.labelText('123456789012'), '@123456789012');
assert.strictEqual(g.labelText('1234567890123'), '@12345678901…');
for (const mode of ['portrait', 'landscape']) expectLabel(mode, 18);

const LABEL_CH = 6.95, NODE_MAX = 32;
function expectedRx(maxLen) {
  const halfLab = maxLen * LABEL_CH / 2;
  const padX = Math.max(halfLab, NODE_MAX) + 8;
  const padY = NODE_MAX + 22 + 6;
  let rx = Math.max(50, 480 / 2 - padX), ry = Math.max(50, 320 / 2 - padY);
  ry = Math.min(ry, rx * 1.25);
  rx = Math.min(rx, ry * 1.7);
  return rx;
}
function rxFor(mode) {
  root.dataset.layout = mode;
  const pos = g.layout(['aa', 'bb', longID], 480, 320);
  let maxX = 0;
  for (const id in pos) maxX = Math.max(maxX, Math.abs(pos[id].x - 240));
  return maxX / Math.cos(Math.PI / 6);
}
const compactRx = rxFor('compact');
const portraitRx = rxFor('portrait');
assert(compactRx > portraitRx, 'compact rx ' + compactRx + ' not larger than portrait rx ' + portraitRx);
assert(Math.abs(compactRx - expectedRx(13)) < 1e-9, 'compact rx does not match 13-char label padding: ' + compactRx + ' vs ' + expectedRx(13));
assert(Math.abs(portraitRx - expectedRx(18)) < 1e-9, 'portrait rx does not match 18-char label padding: ' + portraitRx + ' vs ' + expectedRx(18));

function fitWidth(mode) {
  root.dataset.layout = mode;
  const pos = {};
  pos[longID] = {x: 20, y: 160, up: false};
  pos.short = {x: 460, y: 160, up: false};
  const parts = g.fitViewBox(pos, () => 13, 480, 320).split(' ').map(Number);
  return parts[2];
}
const compactFit = fitWidth('compact');
const portraitFit = fitWidth('portrait');
assert(compactFit < portraitFit, 'compact fit width ' + compactFit + ' not narrower than portrait ' + portraitFit);
const expectedDelta = (18 - 13) * LABEL_CH / 2;
assert(Math.abs((portraitFit - compactFit) - expectedDelta) < 0.100001, 'fit width delta ' + (portraitFit - compactFit) + ' does not match label half-width delta ' + expectedDelta);

console.log('compact graph labels ok');
`
	harnessPath := writeNodeHarness(t, dir, "graph-harness.js", harness)
	cmd := exec.Command("node", harnessPath, indexPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node compact graph regression failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "compact graph labels ok") {
		t.Fatalf("unexpected node output: %s", out)
	}
}
