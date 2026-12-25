import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const source = readFileSync(new URL('../internal/assets/inject/keep_alive.js', import.meta.url), 'utf8');

for (const hidden of [false, true]) {
    test(`页面${hidden ? '隐藏' : '可见'}时持续保活，跨过 5 分钟和 180 分钟均不刷新`, t => {
        t.mock.timers.enable({ apis: ['Date', 'setInterval'] });
        let reloads = 0, pings = 0, heartbeats = 0;
        let unload: () => void;
        const window = {
            addEventListener(name: string, fn: () => void) {
                if (name === 'beforeunload') unload = fn;
            },
            location: { reload() { reloads++; } },
            __wsConnection: { send(data: string) { if (JSON.parse(data).type === 'ping') pings++; } },
        };
        const document = {
            hidden, readyState: 'complete',
            body: { appendChild() {} },
            createElement: () => ({ style: {}, setAttribute() {} }),
            getElementById: () => null,
            addEventListener() {},
            dispatchEvent(event: { type: string }) {
                if (event.type === 'wx_keep_alive_heartbeat') heartbeats++;
            },
        };
        vm.runInNewContext(source, {
            window, document, navigator: {}, Date, setInterval, clearInterval,
            CustomEvent: class { type: string; constructor(type: string) { this.type = type; } },
            MouseEvent: class {},
        });

        const minute = 60_000;
        t.mock.timers.tick(5 * minute);
        assert.equal(reloads, 0);
        assert.equal(pings, 2);
        t.mock.timers.tick(176 * minute);
        assert.equal(reloads, 0);
        assert.equal(heartbeats, 90);
        assert.equal(pings, 90);

        unload!();
        t.mock.timers.tick(10 * minute);
        assert.equal(pings, 90);
        assert.equal(heartbeats, 90);
    });
}
