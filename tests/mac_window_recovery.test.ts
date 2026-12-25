import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';

const raw = fs.readFileSync(new URL('../internal/assets/inject/api_client.js', import.meta.url), 'utf8');
const source = raw.slice(0, raw.indexOf('// 自动初始化'));

function fixture() {
    let now = 0, nextTimer = 0;
    const timers = new Map<number, { at: number; fn: () => void }>();
    const listeners = new Map<string, Set<(event: any) => void>>();
    const responses: any[] = [], states: any[] = [], logs: any[] = [];
    const window: any = {
        location: { href: 'https://channels.weixin.qq.com/web/pages/feed?oid=old', pathname: '/web/pages/feed', origin: 'https://channels.weixin.qq.com' },
        work: 'old',
        WXU: { API: { finderUserPage() {} }, API2: {} },
        addEventListener(name: string, fn: (event: any) => void) {
            if (!listeners.has(name)) listeners.set(name, new Set());
            listeners.get(name)!.add(fn);
        },
        removeEventListener(name: string, fn: (event: any) => void) { listeners.get(name)?.delete(fn); },
        __sph_perf_log(event: string, data: any) { logs.push({ event, ...data }); },
        close() {},
    };
    function emit(name: string, event = {}) { for (const fn of [...listeners.get(name) || []]) fn(event); }
    const document = { hidden: false };
    vm.runInNewContext(source, {
        window, document, navigator: { userAgent: 'test' }, URL,
        console: { log() {}, warn() {}, error() {} },
        setTimeout(fn: () => void, ms: number) { const id = ++nextTimer; timers.set(id, { at: now + ms, fn }); return id; },
        clearTimeout(id: number) { timers.delete(id); }, clearInterval() {},
    });
    const client = window.__wx_api_client;
    client.currentWorkId = () => window.work;
    client.sendResponse = (id: string, data: any) => responses.push({ id, ...data });
    client.sendClientState = () => states.push(client.collectClientState());
    client.setupBeforeUnloadHandler();
    function advance(ms: number) {
        const end = now + ms;
        while (true) {
            const next = [...timers.entries()].filter(([, task]) => task.at <= end).sort((a, b) => a[1].at - b[1].at)[0];
            if (!next) break;
            timers.delete(next[0]); now = next[1].at; next[1].fn();
        }
        now = end;
    }
    return { window, document, client, responses, states, logs, advance, emit };
}

test('Mac 原生关页静默失效时，超时恢复旧页，不能永久退休', () => {
    const f = fixture();
    f.window.lite = { jsapi: { invoke() {} } };
    f.client.closeMacCurrent('close');
    assert.equal(f.states.at(-1).apiReady, false);
    f.advance(1500);
    assert.equal(f.client.macClosePending, null);
    assert.equal(f.client.macRetired, false);
    assert.equal(f.states.at(-1).apiReady, true);
    assert.equal(f.logs.length, 0);
    assert.equal(f.responses[0].accepted, true);
});

test('原生回调成功也不能当作离页，仍需实际 pagehide', () => {
    const f = fixture();
    let bridgeCalls = 0;
    f.window.lite = { jsapi: { invoke(_name: string, _args: any, reply: any) { reply({ err_msg: 'closeWindow:ok' }); } } };
    f.window.WeixinJSBridge = { invoke() { bridgeCalls++; } };
    f.client.closeMacCurrent('close'); f.advance(1500);
    assert.equal(f.client.macRetired, false);
    assert.equal(bridgeCalls, 0, '不能因为回调成功但旧页仍存活就连关其他视图');
});

test('切后台只是隐藏，不会退休；实际离页后才退休', () => {
    const f = fixture();
    f.window.lite = { jsapi: { invoke() {} } };
    f.client.closeMacCurrent('close'); f.advance(50);
    f.emit('visibilitychange');
    assert.notEqual(f.client.macRetired, true);
    f.emit('pagehide'); f.advance(2000);
    assert.equal(f.client.macRetired, true);
    assert.equal(f.client.macClosePending, null);
    assert.equal(f.client.collectClientState().apiReady, false);
});

test('BFCache 页面重新显示时生成新实例，不沿用关闭前的绑定', () => {
    const f = fixture();
    f.window.lite = { jsapi: { invoke() {} } };
    const before = f.client.commentPageInstance();
    f.client.closeMacCurrent('close'); f.advance(50); f.emit('pagehide');
    f.emit('pageshow', { persisted: true });
    assert.equal(f.client.macRetired, false);
    assert.equal(f.client.collectClientState().apiReady, true);
    assert.notEqual(f.client.commentPageInstance(), before);
});

test('原生接口明确失败才尝试下一个关页接口', () => {
    const f = fixture(); let bridgeCalls = 0;
    f.window.lite = { jsapi: { invoke(_name: string, _args: any, reply: any) { reply({ errCode: 1 }); reply({ errCode: 1 }); } } };
    f.window.WeixinJSBridge = { invoke() { bridgeCalls++; f.emit('pagehide'); } };
    f.client.closeMacCurrent('close'); f.advance(50);
    assert.equal(bridgeCalls, 1);
    assert.equal(f.client.macRetired, true);
});

test('关页等待中同一文档切换作品，不再向新作品补发关闭', () => {
    const f = fixture(); let calls = 0;
    f.window.lite = { jsapi: { invoke() { calls++; } } };
    f.client.closeMacCurrent('close'); f.window.work = 'new'; f.advance(50);
    assert.equal(calls, 0);
    assert.equal(f.client.collectClientState().apiReady, true);
});

test('页面身份不匹配的关页请求不能关闭当前作品', async () => {
    const f = fixture(); let calls = 0;
    f.client.closeMacCurrent = () => { calls++; };
    await f.client.handleAPICall({ id: 'close', key: 'key:channels:dom_action', body: { action: 'close_mac_current', page_instance_id: 'other' } });
    assert.equal(calls, 0); assert.equal(f.responses.at(-1).success, false);
});

test('重复关闭不会重复调用原生接口', () => {
    const f = fixture(); let calls = 0;
    f.window.lite = { jsapi: { invoke() { calls++; } } };
    f.client.closeMacCurrent('one'); f.client.closeMacCurrent('two'); f.advance(50);
    assert.equal(calls, 1); assert.equal(f.responses.at(-1).success, false);
});

test('Mac 开窗明确失败时只兜底一次，不输出调试日志', () => {
    const f = fixture();
    let href = f.window.location.href, navigations = 0;
    Object.defineProperty(f.window.location, 'href', {
        get() { return href; },
        set(value) { href = value; navigations++; },
    });
    f.window.WeixinJSBridge = { invoke(_name: string, _args: any, reply: any) { reply({ err_msg: 'open:fail' }); reply({ err_msg: 'open:fail' }); } };
    f.client.openMacLink('open', { url: 'https://channels.weixin.qq.com/web/pages/feed?skipLiteApp=1' }); f.advance(100);
    assert.equal(f.window.location.href, 'https://channels.weixin.qq.com/web/pages/feed?skipLiteApp=1');
    assert.equal(navigations, 1);
    assert.equal(f.logs.length, 0);
});

test('后台 LiteApp 首页可以通过原生桥打开新窗口，不能作为作品页操作', () => {
    const f = fixture(); let calls = 0;
    f.document.hidden = true; f.window.work = '';
    f.window.location = { href: 'https://liteapp.weixin.qq.com/a/finder/app/pages/lite/home', pathname: '/a/finder/app/pages/lite/home', origin: 'https://liteapp.weixin.qq.com' };
    f.window.WeixinJSBridge = { invoke(name: string) { assert.equal(name, 'openUrlWithExtraWebview'); calls++; } };
    f.client.openMacLink('open', { url: 'https://channels.weixin.qq.com/web/pages/feed?skipLiteApp=1' }); f.advance(100);
    assert.equal(calls, 1); assert.equal(f.responses[0].success, true);
});

test('隐藏作品页仍拒绝开窗，后台首页原生失败时不重定向该后台文档', () => {
    const f = fixture(); let calls = 0;
    f.document.hidden = true;
    f.window.WeixinJSBridge = { invoke(_name: string, _args: any, reply: any) { calls++; reply({ err_msg: 'open:fail' }); } };
    f.client.openMacLink('work', { url: 'https://channels.weixin.qq.com/web/pages/feed?skipLiteApp=1' }); f.advance(100);
    assert.equal(calls, 0); assert.equal(f.responses[0].success, false);
    f.window.work = '';
    f.window.location = { href: 'https://liteapp.weixin.qq.com/a/finder/app/pages/lite/home', pathname: '/a/finder/app/pages/lite/home', origin: 'https://liteapp.weixin.qq.com' };
    f.client.openMacLink('home', { url: 'https://channels.weixin.qq.com/web/pages/feed?skipLiteApp=1' }); f.advance(100);
    assert.equal(calls, 1);
    assert.equal(f.window.location.pathname, '/a/finder/app/pages/lite/home');
});

test('Mac 迟到开窗失败回调不能把已经变化的作品页导航走', () => {
    const f = fixture(); let reply: any;
    f.window.WeixinJSBridge = { invoke(_name: string, _args: any, fn: any) { reply = fn; } };
    f.client.openMacLink('open', { url: 'https://channels.weixin.qq.com/web/pages/feed?skipLiteApp=1' }); f.advance(100);
    f.window.location.href = 'https://channels.weixin.qq.com/web/pages/feed?oid=new'; f.window.work = 'new';
    reply({ err_msg: 'open:fail' });
    assert.equal(f.window.location.href, 'https://channels.weixin.qq.com/web/pages/feed?oid=new');
});

test('Mac 开窗入口实例不匹配时不派发原生操作', () => {
    const f = fixture(); let calls = 0;
    f.window.WeixinJSBridge = { invoke() { calls++; } };
    f.client.openMacLink('open', { url: 'https://channels.weixin.qq.com/web/pages/feed?skipLiteApp=1', page_instance_id: 'stale' }); f.advance(100);
    assert.equal(calls, 0); assert.equal(f.responses.at(-1).success, false);
});

test('关页确认只在 pagehide 发送，beforeunload 和取消导航不算成功', () => {
    const f = fixture(); const closes: any[] = [];
    f.window.lite = { jsapi: { invoke() {} } };
    f.client.ws = { close(code: number, reason: string) { closes.push({ code, reason }); } };
    f.client.connected = true;
    f.client.closeMacCurrent('close'); f.advance(50);
    f.emit('beforeunload');
    assert.equal(closes.length, 0);
    f.emit('pagehide');
    assert.deepEqual(closes, [{ code: 1000, reason: 'Mac page closed' }]);
});

test('开窗入口在回执后进入后台，迟到失败回调不能导航该后台页面', () => {
    const f = fixture(); let reply: any;
    f.window.WeixinJSBridge = { invoke(_name: string, _args: any, fn: any) { reply = fn; } };
    f.client.openMacLink('open', { url: 'https://channels.weixin.qq.com/web/pages/feed?skipLiteApp=1' }); f.advance(100);
    // 页面实例未变化，但已进入后台；不能把后台的旧页面重定向到目标入口。
    f.document.hidden = true;
    reply({ err_msg: 'open:fail' });
    assert.equal(f.window.location.href, 'https://channels.weixin.qq.com/web/pages/feed?oid=old');
});


test('beforeunload 被取消后，页面恢复且原有心跳没有被提前停掉', () => {
    const f = fixture();
    f.window.lite = { jsapi: { invoke() {} } };
    f.client.heartbeatTimer = 123;
    f.client.closeMacCurrent('close'); f.advance(50); f.emit('beforeunload'); f.advance(1500);
    assert.equal(f.client.macRetired, false);
    assert.equal(f.client.collectClientState().apiReady, true);
    assert.equal(f.client.heartbeatTimer, 123);
});

function errorPage() {
    const f = fixture();
    const replacements: string[] = [];
    f.window.work = '';
    Object.assign(f.window.location, {
        href: 'https://channels.weixin.qq.com/web/pages/error',
        pathname: '/web/pages/error',
        replace(url: string) { replacements.push(url); },
    });
    f.window.WeixinJSBridge = { invoke(_name: string, _args: any, reply: any) {
        reply({ err_msg: 'system:access_denied' });
    } };
    return { ...f, replacements };
}

test('错误页拒绝原生关窗时只替换当前文档，真实离页后才确认', async () => {
    const f = errorPage();
    const closes: string[] = [];
    f.client.ws = { close(_code: number, reason: string) { closes.push(reason); } };
    f.client.connected = true;
    await f.client.handleAPICall({ id: 'close', key: 'key:channels:dom_action', body: {
        action: 'close_mac_current', page_instance_id: f.client.commentPageInstance(), url: f.window.location.href,
    } });
    f.advance(900);
    assert.deepEqual(f.replacements, ['https://channels.weixin.qq.com/web/pages/feed?skipLiteApp=1']);
    f.emit('beforeunload');
    assert.deepEqual(closes, []);
    assert.notEqual(f.client.macRetired, true);
    f.emit('pagehide');
    f.advance(3000);
    assert.deepEqual(closes, ['Mac page closed']);
    assert.equal(f.client.macRetired, true);
    assert.equal(f.replacements.length, 1);
});

test('错误页替换被取消或失败时恢复连接，不能假报已关闭', () => {
    for (const throws of [false, true]) {
        const f = errorPage();
        if (throws) f.window.location.replace = () => { throw new Error('blocked'); };
        f.client.closeMacCurrent('close');
        f.advance(900);
        if (!throws) assert.equal(f.replacements.length, 1);
        f.advance(2000);
        assert.equal(f.client.macClosePending, null);
        assert.equal(f.client.macRetired, false);
        assert.equal(f.states.at(-1).apiReady, true);
        assert.ok(f.logs.some(log => log.event === 'mac_close_not_confirmed'));
    }
});

test('正常离页、切换实例或作品、非官方错误页均不触发替换', () => {
    for (const change of [
        (f: any) => f.emit('pagehide'),
        (f: any) => { f.window.__sph_page_instance = 'changed'; },
        (f: any) => { f.window.work = 'other'; },
        (f: any) => { f.window.location.href = 'https://channels.weixin.qq.com/web/pages/profile'; },
    ]) {
        const f = errorPage();
        f.client.closeMacCurrent('close');
        f.advance(100);
        change(f);
        f.advance(2000);
        assert.equal(f.replacements.length, 0);
    }
    for (const url of ['https://other.example/web/pages/error', 'https://channels.weixin.qq.com/web/pages/home',
        'https://channels.weixin.qq.com/web/pages/feed', 'https://channels.weixin.qq.com/web/pages/error-more']) {
        const f = errorPage();
        f.window.location.href = url;
        f.client.closeMacCurrent('close');
        f.advance(2000);
        assert.equal(f.replacements.length, 0);
    }
});

test('错误页原生接口无回调时只替换一次，迟到的拒绝不再关下一页', () => {
    const f = errorPage();
    let reply: any, closeCalls = 0;
    f.window.WeixinJSBridge.invoke = (_name: string, _args: any, cb: any) => { reply = cb; };
    f.window.close = () => { closeCalls++; };
    f.client.closeMacCurrent('close');
    f.advance(600);
    assert.equal(f.responses[0].errorFallback, true);
    assert.equal(f.replacements.length, 1);
    reply({err_msg: 'system:access_denied'});
    f.advance(2000);
    assert.equal(closeCalls, 0);
    assert.equal(f.replacements.length, 1);
});

test('Mac 常驻首页重连只使用服务声明的端口，重新可见时不等待备用端口', () => {
    const calls:string[] = [], timers = new Map<number,()=>void>();
    let timer = 0, visible = () => {};
    class Socket {
        static CONNECTING = 0;
        readyState = 0;
        constructor(url:string) { calls.push(url); }
    }
    const window:any = { __sph_mac_home_port:2026 };
    const document = { hidden:true, addEventListener(key:string, fn:()=>void) { if(key==='visibilitychange') visible=fn; } };
    vm.runInNewContext(source, { window, document, WebSocket:Socket,
        localStorage:{getItem:()=> '8081'}, console:{log(){},error(){}},
        setTimeout(fn:()=>void){timers.set(++timer,fn);return timer;}, clearTimeout(id:number){timers.delete(id);} });
    const c=window.__wx_api_client;
    c.setupVisibilityHandler();
    c.connect();
    c.ws.readyState=3;
    c.ws.onerror();
    assert.deepEqual(calls, ['ws://127.0.0.1:2026/ws/api']);
    document.hidden=false; visible(); visible();
    assert.deepEqual(calls, Array(2).fill('ws://127.0.0.1:2026/ws/api'));
    assert.equal(timers.size,1);
});
