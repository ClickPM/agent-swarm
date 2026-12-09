package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestScrollOptimizationAndI18nToggleNodeVerified(t *testing.T) {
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

// 1. Scroll & compositing optimization invariants
assert(html.includes('.feed{position:absolute;inset:0;overflow:auto;background:var(--bg);') && html.includes('contain:strict}'),
  '.feed must declare opaque background and contain:strict');
assert(html.includes('.view{position:absolute;inset:0;overflow:auto;background:var(--bg);overscroll-behavior:contain;contain:strict}'),
  '.view must declare opaque background, overscroll-behavior:contain, and contain:strict');
assert(!html.includes('mask-image:'), 'mask-image layers should be replaced by gradient pseudo-elements');
assert(!html.includes('@keyframes pulse{0%{box-shadow:'), '@keyframes pulse must not animate box-shadow');
assert(html.includes('{passive: true}'), 'feed scroll listener must be passive');
assert(html.includes("behavior: 'auto'"), 'jumpTo should avoid slow smooth scroll blur frames');

// 2. Language toggle button positioned directly after themeBtn inside header
const themePos = html.indexOf('id="themeBtn"');
const langPos = html.indexOf('id="langBtn"');
const headerEnd = html.indexOf('</header>');
assert(themePos > 0 && langPos > themePos && langPos < headerEnd,
  'langBtn must be placed to the right of themeBtn inside <header>');

// 3. Extract and execute i18n helpers in Node
const mm = html.match(/<script>\s*([\s\S]*)<\/script>\s*<\/body>/);
assert(mm, 'main script not found');
const js = mm[1];
new vm.Script(js);

const dictStart = js.indexOf('const DLV =');
const dictEnd = js.indexOf('const root = document.documentElement;', dictStart);
assert(dictStart >= 0 && dictEnd > dictStart, 'i18n dicts missing');

const i18nStart = js.indexOf('/* ---------- i18n ---------- */');
const i18nEnd = js.indexOf("$('langBtn').addEventListener", i18nStart);
assert(i18nStart >= 0 && i18nEnd > i18nStart, 'i18n helpers missing');

function makeEl(id) {
  const span = {textContent: ''};
  const tl = {textContent: ''};
  return {
    id,
    textContent: '',
    placeholder: '',
    title: '',
    hidden: false,
    dataset: {},
    attrs: {},
    setAttribute(k, v) { this.attrs[k] = v; },
    querySelector(sel) { return sel === '.tl' ? tl : span; },
    _span: span,
    _tl: tl,
  };
}
const els = new Map();
const $ = id => { if (!els.has(id)) els.set(id, makeEl(id)); return els.get(id); };
const storage = new Map();
const root = {lang: 'en', dataset: {}};
let renderCount = 0, layCount = 0, cacheCleared = 0;
const feed = {scrollTop: 120};
const ctx = {
  root, $, feed,
  params: new URLSearchParams('?lang=zh'),
  store: {
    get(k) { return storage.has(k) ? storage.get(k) : null; },
    set(k, v) { storage.set(k, String(v)); },
  },
  S: {lang: 'en', connRaw: 'live', follow: false},
  postCache: {clear() { cacheCleared++; }},
  render() { renderCount++; },
  renderLay() { layCount++; },
};
vm.createContext(ctx);
const code = js.slice(dictStart, dictEnd) + '\n' + js.slice(i18nStart, i18nEnd) +
  '\nthis.__api = {initLang, toggleLang, trTag, trSt, trRole, trConn, trBanner, trDlv, trStatus};';
new vm.Script(code).runInContext(ctx);
const api = ctx.__api;

// ?lang=zh initializes in Chinese
api.initLang();
assert.strictEqual(ctx.S.lang, 'zh');
assert.strictEqual(root.lang, 'zh-CN');
assert.strictEqual($('langTx').textContent, '中');
assert.strictEqual($('tab-board')._tl.textContent, '消息板');
assert.strictEqual($('tab-overview')._tl.textContent, '总览');
assert.strictEqual($('tab-graph')._tl.textContent, '关系图');
assert.strictEqual($('q').placeholder, '搜索消息');
assert.strictEqual($('sendBtn')._span.textContent, '发送');
assert.strictEqual($('connTx').textContent, '实时');
assert.strictEqual(api.trTag('broadcast'), '广播');
assert.strictEqual(api.trSt('working'), '运行中');
assert.strictEqual(api.trRole('coordinator'), '主控');
assert.strictEqual(api.trBanner('Authentication Required · Token Missing'), '需要鉴权 · Token 缺失');
assert.strictEqual(api.trDlv('t3_push', true, 'T3 Live Push (queued)'), 'T3 实时推送（已入队）');
assert.strictEqual(api.trStatus('Queued · T3 Live Push → @all'), '已入队 · T3 实时推送 → @all');
assert.strictEqual(api.trStatus('Command copied.'), '命令已复制。');

// Toggle back to English
api.toggleLang();
assert.strictEqual(ctx.S.lang, 'en');
assert.strictEqual(root.lang, 'en');
assert.strictEqual(storage.get('lang'), 'en');
assert.strictEqual($('langTx').textContent, 'EN');
assert.strictEqual($('tab-board')._tl.textContent, 'Board');
assert.strictEqual($('q').placeholder, 'Search posts');
assert.strictEqual($('sendBtn')._span.textContent, 'Send');
assert.strictEqual($('connTx').textContent, 'live');
assert.strictEqual(api.trTag('broadcast'), 'broadcast');
assert.strictEqual(api.trDlv('t3_push', true, 'T3 Live Push (queued)'), 'T3 Live Push (queued)');
assert.strictEqual(cacheCleared, 1);
assert.strictEqual(renderCount, 1);
assert.strictEqual(layCount, 1);

// Toggle back to Chinese again
api.toggleLang();
assert.strictEqual(ctx.S.lang, 'zh');
assert.strictEqual(storage.get('lang'), 'zh');
assert.strictEqual($('langTx').textContent, '中');
assert.strictEqual(cacheCleared, 2);

console.log('i18n & scroll ok');
`
	harnessPath := filepath.Join(dir, "i18n-scroll.js")
	if err := os.WriteFile(harnessPath, []byte(harness), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("node", harnessPath, indexPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node i18n/scroll test failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "i18n & scroll ok") {
		t.Fatalf("unexpected node output: %s", out)
	}
}
