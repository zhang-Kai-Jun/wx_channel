import AppKit
import ApplicationServices
import CoreGraphics
import Foundation

struct LaunchResult: Codable {
    var success: Bool
    var code: Int
    var error: String?
    var failedStep: Int
    var message: String
    var detail: String
    var windowHwnd: String
    var clientCount: Int
    var pagePath: String
    var durationMs: Int
}

let startTime = Date()
var jsonMode = false
var checkLoginOnly = false
let defaultTargetURL = "https://channels.weixin.qq.com/web/pages/feed?skipLiteApp=1"
var targetURL: String = defaultTargetURL

var argIdx = 1
while argIdx < CommandLine.arguments.count {
    let arg = CommandLine.arguments[argIdx]
    if arg == "--json" {
        jsonMode = true
    } else if arg == "--check-login" {
        checkLoginOnly = true
    } else if arg == "--url", argIdx + 1 < CommandLine.arguments.count {
        targetURL = CommandLine.arguments[argIdx + 1]
        argIdx += 1
    }
    argIdx += 1
}

func emitAndExit(_ res: LaunchResult, exitCode: Int32) -> Never {
    var out = res
    out.durationMs = Int(Date().timeIntervalSince(startTime) * 1000)
    if jsonMode {
        let encoder = JSONEncoder()
        if let data = try? encoder.encode(out), let str = String(data: data, encoding: .utf8) {
            print(str)
        }
    } else {
        if out.success {
            print("[OK] \(out.message) (clients=\(out.clientCount), page=\(out.pagePath), \(out.durationMs)ms)")
        } else {
            fputs("[ERR step=\(out.failedStep) code=\(out.code)] \(out.message): \(out.detail)\n", stderr)
        }
    }
    exit(exitCode)
}

func fail(_ step: Int, _ code: Int, _ errName: String, _ msg: String, _ detail: String = "") -> Never {
    emitAndExit(LaunchResult(
        success: false, code: code, error: errName, failedStep: step,
        message: msg, detail: detail, windowHwnd: "0x0",
        clientCount: 0, pagePath: "", durationMs: 0
    ), exitCode: 1)
}

func emitReady(clientCount: Int, pagePath: String) -> Never {
    emitAndExit(LaunchResult(
        success: true, code: 0, error: nil, failedStep: 0,
        message: "视频号窗口已就绪", detail: "", windowHwnd: "0xMAC",
        clientCount: clientCount, pagePath: pagePath, durationMs: 0
    ), exitCode: 0)
}

func findWeChatPID() -> pid_t? {
    for app in NSWorkspace.shared.runningApplications {
        if app.bundleIdentifier == "com.tencent.xinWeChat" || app.localizedName == "微信" || app.localizedName == "WeChat" {
            return app.processIdentifier
        }
    }
    return nil
}

func axAttr(_ el: AXUIElement, _ name: String) -> CFTypeRef? {
    var val: CFTypeRef?
    return AXUIElementCopyAttributeValue(el, name as CFString, &val) == .success ? val : nil
}

func clickMenu(pid: pid_t, menuTitle: String, itemTitle: String) -> Bool {
    let app = AXUIElementCreateApplication(pid)
    guard let menuBar = axAttr(app, kAXMenuBarAttribute) else { return false }
    guard let topItems = axAttr(menuBar as! AXUIElement, kAXChildrenAttribute) as? [AXUIElement] else { return false }
    for top in topItems {
        let title = (axAttr(top, kAXTitleAttribute) as? String) ?? ""
        if title == menuTitle {
            guard let subMenus = axAttr(top, kAXChildrenAttribute) as? [AXUIElement], let menu = subMenus.first else { continue }
            guard let items = axAttr(menu, kAXChildrenAttribute) as? [AXUIElement] else { continue }
            for item in items {
                let itTitle = (axAttr(item, kAXTitleAttribute) as? String) ?? ""
                if itTitle == itemTitle {
                    return AXUIElementPerformAction(item, kAXPressAction as CFString) == .success
                }
            }
        }
    }
    return false
}

// 微信在后台时可能只提供部分菜单。只有在前台读到完整窗口菜单时，缺少「朋友圈」才可用于判断登录状态。
func readWeChatLogin(pid: pid_t) -> Bool? {
    let app = AXUIElementCreateApplication(pid)
    guard let menuBar = axAttr(app, kAXMenuBarAttribute),
          let topItems = axAttr(menuBar as! AXUIElement, kAXChildrenAttribute) as? [AXUIElement] else { return nil }
    for top in topItems {
        let title = (axAttr(top, kAXTitleAttribute) as? String) ?? ""
        guard title == "窗口",
              let subMenus = axAttr(top, kAXChildrenAttribute) as? [AXUIElement],
              let menu = subMenus.first,
              let items = axAttr(menu, kAXChildrenAttribute) as? [AXUIElement], !items.isEmpty else { continue }
        if let moments = items.first(where: { (axAttr($0, kAXTitleAttribute) as? String) == "朋友圈" }) {
            return (axAttr(moments, kAXEnabledAttribute) as? Bool) == true ? true : nil
        }
        return false
    }
    return nil
}

func activateWeChat() {
    let openProc = Process()
    openProc.executableURL = URL(fileURLWithPath: "/usr/bin/open")
    openProc.arguments = ["-a", "WeChat"]
    do {
        try openProc.run()
        openProc.waitUntilExit()
    } catch {
        // 调用方根据前台应用和菜单状态处理无法激活的情况。
    }
}

func confirmWeChatLogin(pid: pid_t) -> Bool? {
    if readWeChatLogin(pid: pid) == true { return true }

    activateWeChat()
    let deadline = ProcessInfo.processInfo.systemUptime + 2
    var state: Bool?
    repeat {
        if NSWorkspace.shared.frontmostApplication?.processIdentifier == pid {
            state = readWeChatLogin(pid: pid)
            if state == true { return true }
        } else {
            state = nil
        }
        usleep(100_000)
    } while ProcessInfo.processInfo.systemUptime < deadline
    return state
}

func getMainWeChatWindowRect(pid: pid_t) -> CGRect? {
    let app = AXUIElementCreateApplication(pid)
    guard let wins = axAttr(app, kAXWindowsAttribute) as? [AXUIElement] else { return nil }
    for w in wins {
        let title = (axAttr(w, kAXTitleAttribute) as? String) ?? ""
        if title == "微信" {
            AXUIElementPerformAction(w, kAXRaiseAction as CFString)
            var pt = CGPoint.zero, sz = CGSize.zero
            if let p = axAttr(w, kAXPositionAttribute) { AXValueGetValue(p as! AXValue, .cgPoint, &pt) }
            if let s = axAttr(w, kAXSizeAttribute) { AXValueGetValue(s as! AXValue, .cgSize, &sz) }
            if sz.width >= 400 && sz.height >= 300 {
                return CGRect(origin: pt, size: sz)
            }
        }
    }
    return nil
}

func clickAt(_ pt: CGPoint) {
    let move = CGEvent(mouseEventSource: nil, mouseType: .mouseMoved, mouseCursorPosition: pt, mouseButton: .left)
    let down = CGEvent(mouseEventSource: nil, mouseType: .leftMouseDown, mouseCursorPosition: pt, mouseButton: .left)
    let up = CGEvent(mouseEventSource: nil, mouseType: .leftMouseUp, mouseCursorPosition: pt, mouseButton: .left)
    move?.post(tap: .cghidEventTap)
    usleep(50_000)
    down?.post(tap: .cghidEventTap)
    usleep(50_000)
    up?.post(tap: .cghidEventTap)
}

func directSession() -> URLSession {
    let cfg = URLSessionConfiguration.ephemeral
    cfg.connectionProxyDictionary = [:]
    return URLSession(configuration: cfg)
}

struct HealthStatus: Decodable {
    let clientCount: Int
    let apiReady: Bool
    let clientPagePath: String
    let clientStatuses: [Page]

    struct Page: Decodable {
        let pagePath: String
        let apiReady: Bool
        let visible: Bool?
        let workID: String?
        let lastSeenAt: String?
        let instance: String
        let href: String

        enum CodingKeys: String, CodingKey {
            case pagePath = "page_path"
            case visible
            case workID = "work_id"
            case lastSeenAt = "last_seen_at"
            case apiReady = "api_ready"
            case instance = "page_instance_id"
            case href
        }
        var fresh: Bool {
            guard apiReady, !instance.isEmpty, let seen = lastSeenAt,
                  let date = ISO8601DateFormatter().date(from: seen) else { return false }
            let age = Date().timeIntervalSince(date)
            return age >= -2 && age <= 40
        }
        var usable: Bool { fresh && visible == true }
    }

    var hasMacEntry: Bool {
        clientStatuses.contains { page in
            guard page.fresh, let url = URLComponents(string: page.href), url.scheme == "https",
                  (page.workID ?? "").isEmpty else { return false }
            // 首页的原生开窗桥可能常驻后台；目标作品就绪仍必须通过 usable 的可见性检查。
            return channelRoute(url) == "home" || (page.visible == true && isMacBlankEntry(url))
        }
    }

    // 首页是常驻原生桥；作者、搜索和作品页可能占用它的窗口栈，必须先正常退出。
    var hasTaskPages: Bool {
        clientStatuses.contains { page in
            guard let url = URLComponents(string: page.href), url.scheme == "https",
                  (page.workID ?? "").isEmpty,
                  channelRoute(url) == "home" || isMacBlankEntry(url) else { return true }
            return false
        }
    }

    func readyTarget(_ target: URLComponents) -> Page? {
        clientStatuses.first { page in
            guard page.usable, matchesTarget(target, href: page.href),
                  let actual = URLComponents(string: page.href) else { return false }
            if isMacBlankEntry(target) { return isMacBlankEntry(actual) && (page.workID ?? "").isEmpty }
            if channelRoute(target) == "feed" { return !(page.workID ?? "").isEmpty }
            return true
        }
    }
}

func isMacBlankEntry(_ url: URLComponents) -> Bool {
    guard url.scheme == "https", url.host == "channels.weixin.qq.com", url.port == nil,
          url.path == "/web/pages/feed" else { return false }
    let items = url.queryItems ?? []
    return items.allSatisfy {
        // 微信原生打开空白入口时会附加鉴权参数；它们不表示作品身份。
        if ["exportkey", "pass_ticket"].contains($0.name) {
            return items.contains { $0.name == "skipLiteApp" && $0.value == "1" }
        }
        return ["skipLiteApp", "fromSubPage", "wx_header"].contains($0.name)
    }
}

func channelRoute(_ url: URLComponents) -> String? {
    let path = url.path.split(separator: "/")
    let routes = ["home", "feed", "profile", "s"]
    guard let page = path.last, routes.contains(String(page)) else { return nil }
    if url.host == "channels.weixin.qq.com", path.count == 3, path[0] == "web", path[1] == "pages" {
        return String(page)
    }
    if url.host == "liteapp.weixin.qq.com", path.count == 6,
       path[0] == "a", path[1] == "finder", path[3] == "pages", path[4] == "lite" {
        return String(page)
    }
    return nil
}

func matchesTarget(_ target: URLComponents, href: String) -> Bool {
    guard let actual = URLComponents(string: href), ["http", "https"].contains(actual.scheme ?? "") else {
        return false
    }
    let targetQuery = target.queryItems ?? []
    let actualQuery = actual.queryItems ?? []
    if let route = channelRoute(target) {
        guard channelRoute(actual) == route, target.port == nil || actual.port == target.port,
              target.fragment == nil || actual.fragment == target.fragment else { return false }
        if targetQuery.contains(where: { $0.name == "skipLiteApp" && $0.value == "1" }),
           actual.host != "channels.weixin.qq.com" {
            return false
        }
        return targetQuery.filter { $0.name != "skipLiteApp" && $0.name != "fromSubPage" }.allSatisfy { expected in
            actualQuery.contains { $0.name.lowercased() == expected.name.lowercased() && $0.value == expected.value }
        }
    }
    return actual.scheme == target.scheme && actual.host == target.host && actual.port == target.port &&
        actual.path == target.path && actual.fragment == target.fragment &&
        targetQuery.allSatisfy { actualQuery.contains($0) }
}

// The response is read only after the URLSession callback signals completion.
final class HTTPResult: @unchecked Sendable {
    var data: Data?
}

func httpJSON<Response: Decodable>(
    session: URLSession, url: String, deadline: TimeInterval, method: String = "GET", body: [String: String]? = nil
) -> Response? {
    let remaining = deadline - ProcessInfo.processInfo.systemUptime
    guard remaining > 0, let u = URL(string: url) else { return nil }
    var req = URLRequest(url: u)
    req.httpMethod = method
    req.timeoutInterval = min(remaining, 12)
    if let body = body {
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        req.httpBody = try? JSONSerialization.data(withJSONObject: body)
    }
    let sem = DispatchSemaphore(value: 0)
    let result = HTTPResult()
    let task = session.dataTask(with: req) { data, response, err in
        if err == nil, let status = (response as? HTTPURLResponse)?.statusCode, (200..<300).contains(status) {
            result.data = data
        }
        sem.signal()
    }
    task.resume()
    guard sem.wait(timeout: .now() + req.timeoutInterval) == .success else {
        task.cancel()
        return nil
    }
    return result.data.flatMap { try? JSONDecoder().decode(Response.self, from: $0) }
}

func queryHealth(session: URLSession, deadline: TimeInterval) -> HealthStatus? {
    httpJSON(session: session, url: "http://127.0.0.1:2025/__wx_channels_api/health",
             deadline: min(deadline, ProcessInfo.processInfo.systemUptime + 2))
}

func pauseBeforePolling(deadline: TimeInterval) {
    let remaining = deadline - ProcessInfo.processInfo.systemUptime
    if remaining > 0 {
        Thread.sleep(forTimeInterval: min(0.5, remaining))
    }
}

// === 步骤 0: 校验微信运行与 macOS 辅助功能权限 ===
guard let pid = findWeChatPID() else {
    fail(0, 1001, "WECHAT_NOT_RUNNING", "微信未启动，请先打开并登录微信后重试", "未找到 WeChat 进程")
}

if !AXIsProcessTrusted() {
    // 尝试弹出系统辅助功能授权引导页
    let openSettings = Process()
    openSettings.executableURL = URL(fileURLWithPath: "/usr/bin/open")
    openSettings.arguments = ["x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility"]
    try? openSettings.run()
    fail(
        0, 1003, "ACCESSIBILITY_DENIED",
        "未授予 macOS 辅助功能权限，无法自动打开微信视频号",
        "请在「系统设置 → 隐私与安全性 → 辅助功能」中勾选本应用后重试"
    )
}

guard let loggedIn = confirmWeChatLogin(pid: pid) else {
    fail(0, 1004, "WECHAT_LOGIN_STATUS_UNAVAILABLE", "暂时无法确认微信登录状态，请打开微信主界面后重试", "切换微信到前台后未能读取可用的「窗口 → 朋友圈」菜单状态")
}
if !loggedIn {
    fail(0, 1002, "WECHAT_NOT_LOGGED_IN", "微信未登录，请先登录微信后重试", "未检测到微信主界面（窗口菜单无「朋友圈」）")
}

if checkLoginOnly {
    emitAndExit(LaunchResult(
        success: true, code: 0, error: nil, failedStep: 0,
        message: "微信已登录", detail: "", windowHwnd: "0xMAC",
        clientCount: 0, pagePath: "", durationMs: 0
    ), exitCode: 0)
}

let session = directSession()

// === 步骤 1: 共用 30 秒期限；允许新鲜的后台首页桥接打开前台目标页 ===
let launchDeadline = ProcessInfo.processInfo.systemUptime + 30
var health = queryHealth(session: session, deadline: min(launchDeadline, ProcessInfo.processInfo.systemUptime + 2))
if let requested = URLComponents(string: targetURL.trimmingCharacters(in: .whitespacesAndNewlines)),
   let current = health, let page = current.readyTarget(requested) {
    emitReady(clientCount: current.clientCount, pagePath: page.pagePath)
}
// 隐藏首页的原生开窗回调可能返回 ok，却被仍在前台的作者/作品窗口栈阻挡。
// 使用已有的正常关页接口并等待 pagehide 确认；不杀微信子进程，也不把回执当成目标就绪。
struct CloseResponse: Decodable { let success: Bool }
while let current = health, current.hasTaskPages {
    guard ProcessInfo.processInfo.systemUptime < launchDeadline,
          let closed: CloseResponse = httpJSON(
            session: session, url: "http://127.0.0.1:2025/__wx_channels_api/action",
            deadline: min(launchDeadline, ProcessInfo.processInfo.systemUptime + 6),
            method: "POST", body: ["action": "close_mac_current", "target": "page"]
          ), closed.success,
          let latest = queryHealth(session: session, deadline: launchDeadline) else {
        fail(2, 3002, "OLD_PAGES_NOT_CLOSED", "旧视频号页面未确认关闭", "未执行新的开窗，请先关闭残留视频号窗口后重试")
    }
    health = latest
}
if health?.hasMacEntry != true {
    activateWeChat()
    usleep(500_000)

    if !clickMenu(pid: pid, menuTitle: "窗口", itemTitle: "朋友圈") {
        fail(1, 2001, "MENU_CLICK_FAILED", "未能触发微信「窗口 -> 朋友圈」菜单", "请确认微信已登录且未处于锁定状态")
    }
    usleep(700_000)

    guard let winRect = getMainWeChatWindowRect(pid: pid) else {
        fail(1, 2002, "WINDOW_NOT_FOUND", "未能定位微信主窗口", "未找到标题为「微信」的可见窗口")
    }

    // 微信 4.x Mac 版左侧「发现」列表中「视频号」位于第 2 项
    clickAt(CGPoint(x: winRect.origin.x + 150, y: winRect.origin.y + 125))

    let deadline = min(launchDeadline, ProcessInfo.processInfo.systemUptime + 8)
    let retryTime = deadline - 4
    var retried = false
    while ProcessInfo.processInfo.systemUptime < deadline {
        health = queryHealth(session: session, deadline: deadline)
        if health?.hasMacEntry == true {
            break
        }
        if !retried, ProcessInfo.processInfo.systemUptime >= retryTime,
           ProcessInfo.processInfo.systemUptime < deadline {
            retried = true
            if let retryRect = getMainWeChatWindowRect(pid: pid) {
                clickAt(CGPoint(x: retryRect.origin.x + 150, y: retryRect.origin.y + 125))
            }
        }
        pauseBeforePolling(deadline: deadline)
    }
}

guard let readyHealth = health, readyHealth.hasMacEntry else {
    fail(2, 3001, "WS_NOT_READY", "等待视频号页面连接超时", "video_channel 服务未收到已就绪的视频号页面连接")
}

// === 步骤 2: 与 Windows SphSearch.cs 对齐，始终通过 open_mac_link 打开目标链接（默认 /web/pages/feed?skipLiteApp=1） ===
let trimmed = targetURL.trimmingCharacters(in: .whitespacesAndNewlines)
if !trimmed.isEmpty {
    guard let target = URLComponents(string: trimmed), let host = target.host, !host.isEmpty,
          ["http", "https"].contains(target.scheme ?? "") else {
        fail(3, 4001, "OPEN_MAC_LINK_FAILED", "目标链接无效", trimmed)
    }
    struct OpenResponse: Decodable { let success: Bool }
    let deadline = min(launchDeadline, ProcessInfo.processInfo.systemUptime + 20)
    // 有效目标页允许复用同一实例，不能把“必须新建实例”当成导航完成条件。
    if let page = readyHealth.readyTarget(target) {
        emitReady(clientCount: readyHealth.clientCount, pagePath: page.pagePath)
    }
    let reply: OpenResponse? = httpJSON(
        session: session,
        url: "http://127.0.0.1:2025/__wx_channels_api/action",
        deadline: deadline,
        method: "POST",
        body: ["action": "open_mac_link", "url": trimmed]
    )
    guard reply?.success == true else {
        fail(3, 4001, "OPEN_MAC_LINK_FAILED", "下发 open_mac_link 打开目标链接失败", trimmed)
    }

    while ProcessInfo.processInfo.systemUptime < deadline {
        if let latest = queryHealth(session: session, deadline: deadline),
           let page = latest.readyTarget(target) {
            emitReady(clientCount: latest.clientCount, pagePath: page.pagePath)
        }
        pauseBeforePolling(deadline: deadline)
    }
    fail(3, 4002, "MAC_TARGET_NOT_READY", "等待目标视频号页面就绪超时", trimmed)
}

emitReady(clientCount: readyHealth.clientCount, pagePath: readyHealth.clientPagePath)
