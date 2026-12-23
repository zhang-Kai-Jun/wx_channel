import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, writeFileSync, mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { spawnSync } from 'node:child_process';

// 编译并执行生产 Swift 的纯状态判断，不执行微信 UI 和开窗。
test('Swift 入口与目标状态：隐藏旧页、作品入口误判、已有实例复用、心跳新鲜度', { skip: process.platform !== 'darwin' }, () => {
    const source = readFileSync(new URL('../sph_search/mac/SphSearchMac.swift', import.meta.url), 'utf8');
    const stateCode = source.slice(source.indexOf('struct HealthStatus: Decodable'), source.indexOf('// The response is read only'));
    assert.ok(stateCode.includes('func matchesTarget'));
    const harness = `
import Foundation
${stateCode}
func page(_ overrides: [String: Any] = [:]) -> HealthStatus.Page {
    var data: [String: Any] = ["page_path":"/web/pages/feed", "page_instance_id":"old-doc", "href":"https://channels.weixin.qq.com/web/pages/feed?skipLiteApp=1", "api_ready":true, "visible":true, "work_id":"", "last_seen_at":ISO8601DateFormatter().string(from: Date())]
    data.merge(overrides) { _, value in value }
    return try! JSONDecoder().decode(HealthStatus.Page.self, from: JSONSerialization.data(withJSONObject:data))
}
func health(_ pages: [HealthStatus.Page]) -> HealthStatus {
    HealthStatus(clientCount:pages.count, apiReady:true, clientPagePath:"/web/pages/feed", clientStatuses:pages)
}
let blank = URLComponents(string:"https://channels.weixin.qq.com/web/pages/feed?skipLiteApp=1")!
precondition(health([page()]).hasMacEntry)
precondition(health([page()]).readyTarget(blank)?.instance == "old-doc")
let authenticatedBlank = page(["href":"https://channels.weixin.qq.com/web/pages/feed?skipLiteApp=1&wx_header=0&exportkey=synthetic%2Bkey&pass_ticket=synthetic%2Fticket"])
precondition(health([authenticatedBlank]).hasMacEntry)
precondition(health([authenticatedBlank]).readyTarget(blank)?.instance == "old-doc")
precondition(!health([page(["href":"https://channels.weixin.qq.com/web/pages/feed?skipLiteApp=1&exportkey=synthetic&oid=old"])]).hasMacEntry)
precondition(!health([page(["visible":false])]).hasMacEntry)
let backgroundHome = page(["visible":false, "href":"https://liteapp.weixin.qq.com/a/finder/app/pages/lite/home", "page_path":"/a/finder/app/pages/lite/home"])
precondition(health([backgroundHome]).hasMacEntry)
precondition(!health([backgroundHome]).hasTaskPages)
precondition(health([backgroundHome, page(["href":"https://channels.weixin.qq.com/web/pages/profile?username=synthetic", "page_path":"/web/pages/profile"])]).hasTaskPages)
precondition(!health([page()]).hasTaskPages)
precondition(health([page(["work_id":"work", "href":"https://channels.weixin.qq.com/web/pages/home"])]).hasTaskPages)
precondition(health([backgroundHome]).readyTarget(blank) == nil)
precondition(!health([page(["visible":false, "href":"https://liteapp.weixin.qq.com/a/finder/app/pages/lite/home", "last_seen_at":ISO8601DateFormatter().string(from:Date().addingTimeInterval(-41))])]).hasMacEntry)
precondition(!health([page(["api_ready":false])]).hasMacEntry)
precondition(!health([page(["work_id":"old-work"])]).hasMacEntry)
precondition(!health([page(["href":"https://channels.weixin.qq.com/web/pages/feed?exportkey=old"])]).hasMacEntry)
precondition(!health([page(["href":"https://channels.weixin.qq.com/web/pages/profile", "page_path":"/web/pages/profile"])]).hasMacEntry)
precondition(!health([page(["last_seen_at":ISO8601DateFormatter().string(from:Date().addingTimeInterval(-41))])]).hasMacEntry)
precondition(health([page(["last_seen_at":ISO8601DateFormatter().string(from:Date().addingTimeInterval(-30))])]).hasMacEntry)
let target = URLComponents(string:"https://channels.weixin.qq.com/web/pages/feed?oid=new")!
let existing = page(["work_id":"new-work", "href":"https://channels.weixin.qq.com/web/pages/feed?oid=new"])
precondition(health([existing]).readyTarget(target)?.instance == "old-doc")
precondition(health([existing]).readyTarget(blank) == nil)
precondition(health([page(["href":"https://channels.weixin.qq.com/web/pages/feed?oid=new"])]).readyTarget(target) == nil)
precondition(health([page(["work_id":"old-work", "href":"https://channels.weixin.qq.com/web/pages/feed?oid=old"])]).readyTarget(target) == nil)
precondition(health([page(["visible":false]), existing]).readyTarget(target)?.workID == "new-work")
print("Swift readiness assertions passed")
`;
    const dir = mkdtempSync(join(tmpdir(), 'sph-swift-readiness-'));
    try {
        const file = join(dir, 'main.swift'), binary = join(dir, 'readiness');
        writeFileSync(file, harness);
        const built = spawnSync('swiftc', [file, '-o', binary], { encoding: 'utf8' });
        assert.equal(built.status, 0, built.stderr);
        const ran = spawnSync(binary, [], { encoding: 'utf8' });
        assert.equal(ran.status, 0, ran.stderr);
        assert.match(ran.stdout, /Swift readiness assertions passed/);
    } finally { rmSync(dir, { recursive: true, force: true }); }
});
