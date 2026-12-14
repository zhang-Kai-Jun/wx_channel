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
    cfg.timeoutIntervalForRequest = 12
    return URLSession(configuration: cfg)
}

func httpJSON(session: URLSession, url: String, method: String = "GET", body: [String: Any]? = nil) -> [String: Any]? {
    guard let u = URL(string: url) else { return nil }
    var req = URLRequest(url: u)
    req.httpMethod = method
    if let body = body {
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        req.httpBody = try? JSONSerialization.data(withJSONObject: body)
    }
    let sem = DispatchSemaphore(value: 0)
    var parsed: [String: Any]? = nil
    session.dataTask(with: req) { data, _, err in
        if err == nil, let data = data,
           let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any] {
            parsed = obj
        }
        sem.signal()
    }.resume()
    sem.wait()
    return parsed
}

func queryHealth(session: URLSession) -> (count: Int, apiReady: Bool, pagePath: String) {
    guard let h = httpJSON(session: session, url: "http://127.0.0.1:2025/__wx_channels_api/health") else {
        return (0, false, "")
    }
    let count = (h["clientCount"] as? Int) ?? (h["clients"] as? Int) ?? 0
    let apiReady = (h["apiReady"] as? Bool) ?? false
    let pagePath = (h["clientPagePath"] as? String) ?? ""
    return (count, apiReady, pagePath)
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

// === 步骤 1: 若尚未连上视频号 WS，则唤起微信并通过「窗口 -> 朋友圈 -> 点击视频号」打开 ===
var health = queryHealth(session: session)
if health.count == 0 || !health.apiReady {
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

    // 轮询等待 WebSocket 客户端就绪（最多 40 秒，第 15 秒未连上时重试点击一次）
    for i in 1...80 {
        health = queryHealth(session: session)
        if health.count > 0 && health.apiReady {
            break
        }
        if i == 30, let retryRect = getMainWeChatWindowRect(pid: pid) {
            clickAt(CGPoint(x: retryRect.origin.x + 150, y: retryRect.origin.y + 125))
        }
        usleep(500_000)
    }
}

if health.count == 0 || !health.apiReady {
    fail(2, 3001, "WS_NOT_READY", "等待视频号页面连接超时", "video_channel 服务未收到已就绪的视频号页面连接")
}

// === 步骤 2: 与 Windows SphSearch.cs 对齐，始终通过 open_mac_link 打开目标链接（默认 /web/pages/feed?skipLiteApp=1） ===
let trimmed = targetURL.trimmingCharacters(in: .whitespacesAndNewlines)
if !trimmed.isEmpty {
    let beforeCount = health.count
    guard let resp = httpJSON(
        session: session,
        url: "http://127.0.0.1:2025/__wx_channels_api/action",
        method: "POST",
        body: ["action": "open_mac_link", "url": trimmed]
    ), (resp["success"] as? Bool) == true else {
        fail(3, 4001, "OPEN_MAC_LINK_FAILED", "下发 open_mac_link 打开目标链接失败", trimmed)
    }

    // 等待新页面连接就绪（最多 20 秒）
    for _ in 1...40 {
        usleep(500_000)
        let cur = queryHealth(session: session)
        if cur.count > beforeCount && cur.apiReady {
            health = cur
            break
        }
        if cur.apiReady && cur.pagePath != health.pagePath && !cur.pagePath.isEmpty {
            health = cur
            break
        }
    }
}

emitAndExit(LaunchResult(
    success: true,
    code: 0,
    error: nil,
    failedStep: 0,
    message: "视频号窗口已就绪",
    detail: "",
    windowHwnd: "0xMAC",
    clientCount: health.count,
    pagePath: health.pagePath,
    durationMs: 0
), exitCode: 0)
