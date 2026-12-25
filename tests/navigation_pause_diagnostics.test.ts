import assert from 'node:assert/strict';
import test from 'node:test';
import fs from 'node:fs';
import vm from 'node:vm';
import { createRequire } from 'node:module';

const { JSDOM } = createRequire(import.meta.url)('jsdom');
const source = fs.readFileSync(new URL('../internal/assets/inject/api_client.js', import.meta.url), 'utf8');
const script = source.slice(0, source.indexOf('// 自动初始化')) + source.slice(source.indexOf('window.__wx_selectors__ ='));

function setup(html: string, path = 'feed') {
  const dom = new JSDOM(html, { url: `https://channels.weixin.qq.com/web/pages/${path}?pass_ticket=SECRET#TOKEN` });
  const { window } = dom, pending: (() => void)[] = [], logs: any[] = [], replies: any[] = [];
  let now = 0;
  window.__sph_page_instance = 'doc-A';
  window.WXU = { API: {}, API2: {} };
  window.HTMLElement.prototype.getBoundingClientRect = function () {
    const top = this.hasAttribute('data-offscreen') ? 2000 : 0;
    return { left: 0, right: 640, top, bottom: top + 480, width: 640, height: 480 };
  };
  window.HTMLElement.prototype.scrollIntoView = function () {};
  vm.runInNewContext(script, { window, document: window.document,
    console: { log() {}, warn() {}, error() {} }, WebSocket: { OPEN: 1 }, AbortSignal,
    Date: class extends Date { static now() { return now; } },
    fetch: async (url: string, options: any) => {
      const value = JSON.parse(options.body);
      if (url.endsWith('/tip')) logs.push(value.msg);
      else replies.push(value);
      return { ok: true };
    },
    setTimeout: (fn: () => void, delay: number) => { pending.push(() => { now += delay; fn(); }); },
    clearTimeout() {},
  });
  return { window, client: window.__wx_api_client, pending, logs, replies };
}

test('实际点击阶段保留请求与页面身份，不记录标题或完整链接', async () => {
  const f = setup('<div ml-key="finder-profile-card"><div class="profile-object-title">PRIVATE_TITLE</div></div>', 'profile');
  try {
    let clicks = 0;
    f.window.document.addEventListener('click', () => clicks++);
    await f.client.handleAPICall({ id: 'req-A', key: 'key:channels:dom_action', body: { action: 'enter_video', task_id: 'task-A', index: 0 } });
    assert.equal(clicks, 0);
    assert.equal(f.replies[0].data.data.accepted, true);
    while (f.pending.length) f.pending.shift()!();
    assert.equal(clicks, 1);
    const text = f.logs.join('\n');
    for (const stage of ['accepted', 'before_click', 'click_returned']) assert.ok(text.includes(`"stage":"${stage}"`), text);
    assert.match(text, /"request_id":"req-A"/);
    assert.match(text, /"connected":true/);
    assert.doesNotMatch(text, /SECRET|TOKEN|PRIVATE_TITLE|pass_ticket/);
  } finally { f.window.close(); }
});

test('暂停失败记录选中空区域与其他有效播放器，仍保留原超时判定', async () => {
  const f = setup('<div class="slides-item" data-offscreen></div><div class="slides-item"></div><div class="slides-item active"><div id="flow-feed-target"><video></video></div><button aria-label="暂停"></button></div>');
  try {
    const promise = f.client.executeDomAction({ action: 'pause_video', task_id: 'task-A' }, 'req-P');
    let settled = false;
    void promise.finally(() => { settled = true; });
    for (let i = 0; i < 100 && !settled; i++) { while (f.pending.length) f.pending.shift()!(); await Promise.resolve(); }
    const result = await promise;
    assert.equal(result.reason, 'media_missing_timeout');
    assert.equal(result.diagnostics.slideIndex, 1);
    const regions = result.diagnostics.regions;
    assert.equal(regions.selection_rule, 'largest_visible_area_first_on_tie');
    assert.equal(regions.candidates[1].selected, true);
    assert.equal(regions.candidates[1].media_count, 0);
    assert.equal(regions.candidates[2].media_count, 1);
    assert.equal(regions.candidates[2].pause_controls, 1);
    assert.match(f.logs.join('\n'), /"stage":"completed"/);
    assert.doesNotMatch(f.logs.join('\n'), /SECRET|TOKEN|pass_ticket/);
  } finally { f.window.close(); }
});

test('诊断日志通道异常不阻止实际点击', async () => {
  const f = setup('<div ml-key="finder-profile-card"></div>', 'profile');
  try {
    f.client.logSphDiagnostic = () => { throw Error('log unavailable'); };
    let clicks = 0;
    f.window.document.addEventListener('click', () => clicks++);
    await f.client.handleAPICall({ id: 'req-A', key: 'key:channels:dom_action', body: { action: 'enter_video', index: 0 } });
    while (f.pending.length) f.pending.shift()!();
    assert.equal(clicks, 1);
  } finally { f.window.close(); }
});

for (const phase of ['scroll', 'click']) {
  test(`记录 ${phase} 异常并保持原异常传播，错误链接脱敏`, async () => {
    const f = setup('<div ml-key="finder-profile-card"></div>', 'profile');
    try {
      const card = f.window.document.querySelector('[ml-key]');
      card[phase === 'scroll' ? 'scrollIntoView' : 'click'] = () => { throw Error('failed https://example.invalid/?pass_ticket=SECRET#TOKEN'); };
      await f.client.handleAPICall({ id: 'req-A', key: 'key:channels:dom_action', body: { action: 'enter_video', index: 0 } });
      assert.throws(() => { while (f.pending.length) f.pending.shift()!(); }, /failed/);
      assert.match(f.logs.join('\n'), new RegExp(`"stage":"${phase}_failed"`));
      assert.doesNotMatch(f.logs.join('\n'), /SECRET|TOKEN|pass_ticket/);
    } finally { f.window.close(); }
  });
}

test('候选区域快照有上限、包含被选中的后部区域，且不改变暂停去重状态', () => {
  const f = setup(Array.from({ length: 15 }, (_, index) => `<div class="slides-item" ${index < 14 ? 'data-offscreen' : ''}><video src="https://example.invalid/?SECRET"></video><button aria-label="播放"></button></div>`).join(''));
  try {
    const scope = f.client.getPlaybackScope();
    f.client.pauseButtonClicks = new WeakMap([[scope, { count: 2 }]]);
    const regions = f.client.playbackRegionDiagnostics();
    assert.equal(regions.total_regions, 15);
    assert.equal(regions.candidates.length, 12);
    assert.equal(regions.truncated, true);
    assert.equal(regions.candidates.find((p: any) => p.selected).slide_index, 14);
    assert.equal(f.client.pauseButtonClicks.get(scope).count, 2);
    assert.equal(f.client.getPlaybackScope(), scope);
    assert.doesNotMatch(JSON.stringify(regions), /SECRET/);
    f.client.logSphDiagnostic('SphPause', 'requested', { regions });
    assert.ok(Buffer.byteLength(f.logs[0]) <= 16 * 1024, '完整候选快照必须能被现有落盘通道接收');
    assert.ok(f.logs[0].startsWith('[Perf] '));
  } finally { f.window.close(); }
});

test('暂停日志或快照异常不改变暂停失败结果', async () => {
  const f = setup('');
  try {
    f.client.logSphDiagnostic = () => { throw Error('log unavailable'); };
    f.client.playbackRegionDiagnostics = () => { throw Error('snapshot unavailable'); };
    f.client.pauseVideo = async () => ({ success: false, isPaused: false, reason: 'pause_failed' });
    const result = await f.client.executeDomAction({ action: 'pause_video' }, 'req-P');
    assert.equal(result.reason, 'pause_failed');
    assert.equal(result.diagnostics.regions, null);
  } finally { f.window.close(); }
});
