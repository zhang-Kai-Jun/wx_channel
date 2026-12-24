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
var disconnected = HealthStatus(status:"healthy", hub_ready:true, clientCount:0, apiReady:false, clientPagePath:"", clientStatuses:[])
precondition(disconnected.disconnectedForRecovery)
let search = "https://channels.weixin.qq.com/web/pages/s?q=test&skipLiteApp=1"
disconnected.service_pid = 71
disconnected.client_generation = 15
let loss = HomeLoss(disconnected, at:1)!
precondition(loss.unchanged(disconnected))
precondition(!loss.unchanged(nil))
precondition(!loss.canRecover(retried:false, at:12, target:search))
precondition(!loss.canRecover(retried:true, at:8.9, target:search))
precondition(!loss.canRecover(retried:true, at:12, target:""))
precondition(!loss.canRecover(retried:true, at:12, target:"https://example.com/web/pages/s"))
precondition(loss.canRecover(retried:true, at:9, target:search))
disconnected.client_generation = 16
precondition(!loss.unchanged(disconnected))
disconnected.client_generation = 15
disconnected.service_pid = 72
precondition(!loss.unchanged(disconnected))
let root = URL(fileURLWithPath:"/tmp/skills/com.wanfan.sph-keyword/2.0.8")
let owner = RecoveryOwner(protocolVersion:2,taskKey:"task",pid:71,skillRoot:root.path,skillId:"com.wanfan.sph-keyword")
precondition(owner.matches(cwd:root,service:71))
precondition(!owner.matches(cwd:root,service:72))
precondition(!owner.matches(cwd:root.deletingLastPathComponent(),service:71))
let results = page(["href":search,"page_path":"/web/pages/s","page_instance_id":"new-search"])
precondition(health([results]).readyTarget(URLComponents(string:search)!)?.instance == "new-search")
precondition(health([results]).readyTarget(URLComponents(string:search + "2&q=other")!) == nil)
disconnected.hub_ready = false
precondition(!disconnected.disconnectedForRecovery)
func recovery(_ pages: [HealthStatus.Page]) -> HealthStatus {
    HealthStatus(status:"healthy", hub_ready:true, clientCount:pages.count, apiReady:true, clientPagePath:"", clientStatuses:pages)
}
precondition(!recovery([backgroundHome]).disconnectedForRecovery)
precondition(recovery([backgroundHome]).recoveryHome?.usable == false)
let home = page(["href":backgroundHome.href, "page_path":backgroundHome.pagePath])
precondition(recovery([home]).recoveryHome?.usable == true)
// 复现现场的 hidden → visible → hidden → visible，第一次短暂可见不能当作恢复。
var tracker = HomeRecoveryTracker()
precondition(tracker.observe(recovery([backgroundHome]), at:0) == .switchAgain)
precondition(tracker.observe(recovery([backgroundHome]), at:10) == .wait)
precondition(tracker.observe(recovery([home]), at:33.524) == .wait)
precondition(tracker.observe(recovery([backgroundHome]), at:34.892) == .wait)
precondition(tracker.observe(recovery([home]), at:35.441) == .wait)
precondition(tracker.observe(recovery([home]), at:36) == .wait)
precondition(tracker.observe(recovery([home]), at:37.5) == .ready(home.pagePath))
let otherHome = page(["href":home.href, "page_path":home.pagePath, "page_instance_id":"other"])
precondition(tracker.observe(recovery([otherHome]), at:40) == .wait)
precondition(tracker.observe(recovery([home]), at:41) == .wait)
precondition(tracker.observe(recovery([]), at:42) == .wait)
precondition(tracker.observe(recovery([home]), at:44) == .wait)
precondition(recovery([page()]).recoveryHome == nil)
precondition(recovery([home, page()]).recoveryHome == nil)
precondition(recovery([page(["href":home.href, "page_path":home.pagePath, "work_id":"task"])]).recoveryHome == nil)
precondition(recovery([page(["href":home.href, "page_path":home.pagePath, "last_seen_at":"2020-01-01T00:00:00Z"])]).recoveryHome == nil)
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
let share = URLComponents(string:"https://weixin.qq.com/sph/Example1?from=share")!
let feedPath = "/a/finder/app/pages/lite/feed"
let feedData: [String:Any] = ["href":"https://liteapp.weixin.qq.com"+feedPath+"?eid=dynamic&context_id=one", "page_path":feedPath, "work_id":"correct", "short_link_id":"Example1"]
func shared(_ overrides:[String:Any]) -> HealthStatus.Page {
  page(feedData.merging(overrides) { _,new in new })
}
precondition(health([backgroundHome,shared([:])]).readyTarget(share)?.workID == "correct")
for overrides: [String:Any] in [["visible":false],["work_id":""],["short_link_id":"Example2"],["short_link_id":""],["api_ready":false],["page_instance_id":""],["href":"https://example.com"+feedPath],["href":share.string!],["href":"https://channels.weixin.qq.com/finder-preview/pages/sph?id=Example1"]] {
    precondition(health([shared(overrides)]).readyTarget(share) == nil)
}
precondition(health([page(["href":share.string!])]).readyTarget(share) == nil)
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
