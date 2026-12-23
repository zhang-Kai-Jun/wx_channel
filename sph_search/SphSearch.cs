using System;
using System.Text;
using System.Threading;
using System.Net;
using System.IO;
using System.Diagnostics;
using System.Drawing;
using System.Collections.Generic;
using System.Runtime.InteropServices;
using System.Windows;
using System.Windows.Automation;
using Microsoft.Win32;
using Accessibility;

public class SphSearch {
    // ----------------------------------------------------
    // 标准化错误码体系 (与 TS 强类型对齐)
    // ----------------------------------------------------
    public const int CODE_SUCCESS                  = 0;
    public const int CODE_WECHAT_NOT_RUNNING       = 1001; // 微信主程序未运行/未登录
    public const int CODE_PROTOCOL_REPAIR_FAILED   = 1002; // weixin:// 注册表自愈写入失败
    public const int CODE_WINDOW_NOT_FOUND         = 1003; // 步骤1：视频号原生窗口拉起超时/未找到
    public const int CODE_SEARCH_BTN_NOT_FOUND     = 1004; // 步骤2：未能通过结构特征找到右上角搜索按钮
    public const int CODE_OMNIBOX_NOT_FOUND        = 1005; // 步骤3：未能捕获展开的搜索网址输入框
    public const int CODE_CLIENT_CONNECT_TIMEOUT   = 1006; // 步骤4：代理健康端点 clientCount 轮询超时(未连上)
    public const int CODE_DESKTOP_ACCESS_DENIED    = 1007; // 交互式桌面 Default 切换失败

    // Win32 API 声明
    [DllImport("user32.dll", SetLastError = true)]
    public static extern IntPtr OpenDesktop(string lpszDesktop, int dwFlags, bool fInherit, uint dwDesiredAccess);
    [DllImport("user32.dll", SetLastError = true)]
    public static extern bool SetThreadDesktop(IntPtr hDesktop);
    [DllImport("user32.dll")]
    public static extern bool CloseDesktop(IntPtr hDesktop);
    public delegate bool EnumWindowsProc(IntPtr hWnd, IntPtr lParam);
    [DllImport("user32.dll")]
    public static extern bool EnumDesktopWindows(IntPtr hDesktop, EnumWindowsProc enumProc, IntPtr lParam);
    [DllImport("user32.dll", CharSet = CharSet.Auto)]
    public static extern int GetClassName(IntPtr hWnd, StringBuilder className, int size);
    [DllImport("user32.dll")]
    public static extern bool IsWindowVisible(IntPtr hWnd);
    [DllImport("user32.dll")]
    public static extern uint GetWindowThreadProcessId(IntPtr hWnd, out uint lpdwProcessId);
    [DllImport("user32.dll")]
    public static extern bool SetForegroundWindow(IntPtr hWnd);
    [DllImport("user32.dll")]
    public static extern bool BringWindowToTop(IntPtr hWnd);
    [DllImport("user32.dll")]
    public static extern bool ShowWindow(IntPtr hWnd, int nCmdShow);
    [DllImport("user32.dll")]
    public static extern IntPtr GetForegroundWindow();
    [DllImport("user32.dll")]
    public static extern void keybd_event(byte bVk, byte bScan, uint dwFlags, UIntPtr dwExtraInfo);

    // ShellExecute 原生协议唤醒 (零物理按键模拟)
    [DllImport("shell32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    public static extern IntPtr ShellExecute(IntPtr hwnd, string lpOperation, string lpFile, string lpParameters, string lpDirectory, int nShowCmd);

    // 原生剪贴板 API
    [DllImport("user32.dll")]
    public static extern bool OpenClipboard(IntPtr hWndNewOwner);
    [DllImport("user32.dll")]
    public static extern bool CloseClipboard();
    [DllImport("user32.dll")]
    public static extern bool EmptyClipboard();
    [DllImport("user32.dll")]
    public static extern IntPtr GetClipboardData(uint uFormat);
    [DllImport("user32.dll")]
    public static extern IntPtr SetClipboardData(uint uFormat, IntPtr hMem);
    [DllImport("user32.dll")]
    public static extern bool IsClipboardFormatAvailable(uint format);
    [DllImport("kernel32.dll")]
    public static extern IntPtr GlobalAlloc(uint uFlags, UIntPtr dwBytes);
    [DllImport("kernel32.dll")]
    public static extern IntPtr GlobalLock(IntPtr hMem);
    [DllImport("kernel32.dll")]
    public static extern bool GlobalUnlock(IntPtr hMem);
    [DllImport("kernel32.dll")]
    public static extern IntPtr GlobalFree(IntPtr hMem);

    // 进程路径获取 (32/64位安全)
    [DllImport("kernel32.dll", SetLastError = true)]
    public static extern IntPtr OpenProcess(uint processAccess, bool bInheritHandle, uint processId);
    [DllImport("kernel32.dll", SetLastError = true, CharSet = CharSet.Unicode)]
    public static extern bool QueryFullProcessImageName(IntPtr hProcess, uint flags, StringBuilder text, out uint size);
    [DllImport("kernel32.dll", SetLastError = true)]
    public static extern bool CloseHandle(IntPtr hObject);

    // MSAA (oleacc.dll) - 兼容新版微信 4.x / WeChatAppEx (UIA2 无法枚举标题栏控件时使用)
    [DllImport("oleacc.dll")]
    public static extern int AccessibleObjectFromWindow(IntPtr hwnd, int dwId, ref Guid riid, [MarshalAs(UnmanagedType.Interface)] out IAccessible ppvObject);
    [DllImport("oleacc.dll")]
    public static extern int AccessibleChildren(IAccessible paccContainer, int iChildStart, int cChildren, [Out, MarshalAs(UnmanagedType.LPArray, ArraySubType = UnmanagedType.Struct, SizeParamIndex = 2)] object[] rgvarChildren, out int pcObtained);

    static readonly Guid IID_IAccessible = new Guid("618736E0-3C3D-11CF-810C-00AA00389B71");
    const int OBJID_CLIENT         = -4;
    const int ROLE_SYSTEM_DOCUMENT = 15;
    const int ROLE_SYSTEM_TEXT     = 42;
    const int TOP_BAR_MAX_HEIGHT   = 160; // 兼容最高 250% DPI 缩放

    const int ROLE_SYSTEM_PUSHBUTTON = 43;
    const int STATE_SYSTEM_UNAVAILABLE = 0x1;
    const int STATE_SYSTEM_FOCUSED = 0x4;
    const int STATE_SYSTEM_INVISIBLE = 0x8000;
    const int STATE_SYSTEM_OFFSCREEN = 0x10000;
    const int STATE_SYSTEM_FOCUSABLE = 0x100000;
    const int SELFLAG_TAKEFOCUS = 1;

    const uint KEYEVENTF_KEYUP      = 0x0002;
    const int SW_RESTORE            = 9;
    const byte VK_CONTROL           = 0x11;
    const byte VK_A                 = 0x41;
    const byte VK_V                 = 0x56;
    const byte VK_RETURN            = 0x0D;
    const uint CF_UNICODETEXT       = 13;

    // 运行状态与控制
    static bool g_JsonOnly = false;
    static bool g_HasExplicitUrl = false;
    static Stopwatch g_Stopwatch = new Stopwatch();
    static bool g_Exited = false;

    // 简练排查日志打印 (带统一前缀)
    static void LogInfo(string tag, string message) {
        if (!g_JsonOnly) {
            Console.WriteLine(string.Format("[INFO] [{0}] {1}", tag, message));
        }
    }

    static void LogWarn(string tag, string message) {
        if (!g_JsonOnly) {
            Console.WriteLine(string.Format("[WARN] [{0}] {1}", tag, message));
        }
    }

    static void LogError(string tag, string codeName, int code, string message) {
        if (!g_JsonOnly) {
            Console.WriteLine(string.Format("[ERROR] [{0}] ({1}:{2}) {3}", tag, codeName, code, message));
        }
    }

    // UIAutomation 元素安全属性读取辅助函数（避免 ElementNotAvailableException 等崩溃）
    static string SafeGetClassName(AutomationElement el) {
        if (el == null) return string.Empty;
        try { return el.Current.ClassName ?? string.Empty; } catch { return string.Empty; }
    }

    static Rect SafeGetBoundingRectangle(AutomationElement el) {
        if (el == null) return Rect.Empty;
        try { return el.Current.BoundingRectangle; } catch { return Rect.Empty; }
    }

    static ControlType SafeGetControlType(AutomationElement el) {
        if (el == null) return null;
        try { return el.Current.ControlType; } catch { return null; }
    }

    // ----------------------------------------------------
    // UIA2 CacheRequest + MSAA 极速兼容层（跳过网页 DOM，兼容 3.x / 4.x 与高 DPI）
    // ----------------------------------------------------
    class SearchBtnInfo {
        public string Source;
        public AutomationElement UiaEl;
        public InvokePattern UiaAction;
        public Rect IconBounds = Rect.Empty;
        public MsaaElement MsaaEl;
        public AutomationElement CompactInput;
    }

    class OmniboxInfo {
        public string Source;
        public AutomationElement UiaEl;
        public MsaaElement MsaaEl;
    }

    static CacheRequest CreateTopBarCacheRequest() {
        var req = new CacheRequest();
        req.TreeScope = TreeScope.Element;
        req.Add(AutomationElement.ClassNameProperty);
        req.Add(AutomationElement.ControlTypeProperty);
        req.Add(AutomationElement.BoundingRectangleProperty);
        return req;
    }

    static string SafeCachedClassName(AutomationElement el) {
        try { return el != null ? (el.Cached.ClassName ?? string.Empty) : string.Empty; } catch { return SafeGetClassName(el); }
    }

    static Rect SafeCachedRect(AutomationElement el) {
        try { return el != null ? el.Cached.BoundingRectangle : Rect.Empty; } catch { return SafeGetBoundingRectangle(el); }
    }

    static ControlType SafeCachedControlType(AutomationElement el) {
        try { return el != null ? el.Cached.ControlType : null; } catch { return SafeGetControlType(el); }
    }

    static void CollectTopBarUiaRec(AutomationElement el, int depth, int winTop, CacheRequest cacheReq, List<AutomationElement> results) {
        if (el == null || depth > 12 || results.Count >= 200) return;

        string cls = depth == 0 ? SafeGetClassName(el) : SafeCachedClassName(el);
        if (cls == "Chrome_RenderWidgetHostHWND" || cls == "Intermediate D3D Window") {
            return;
        }
        ControlType ct = depth == 0 ? SafeGetControlType(el) : SafeCachedControlType(el);
        if (ct == ControlType.Document) {
            return;
        }
        Rect r = depth == 0 ? SafeGetBoundingRectangle(el) : SafeCachedRect(el);
        if (depth > 0 && !r.IsEmpty && r.Height > 0 && r.Top >= winTop + TOP_BAR_MAX_HEIGHT) {
            return;
        }

        if (depth > 0) {
            results.Add(el);
        }

        try {
            var walker = TreeWalker.RawViewWalker;
            var child = walker.GetFirstChild(el, cacheReq);
            while (child != null && results.Count < 200) {
                CollectTopBarUiaRec(child, depth + 1, winTop, cacheReq, results);
                child = walker.GetNextSibling(child, cacheReq);
            }
        } catch {}
    }

    static List<AutomationElement> CollectTopBarUiaElements(AutomationElement winEl, int winTop) {
        var results = new List<AutomationElement>();
        var cacheReq = CreateTopBarCacheRequest();
        CollectTopBarUiaRec(winEl, 0, winTop, cacheReq, results);
        return results;
    }

    static IAccessible GetMsaaRoot(IntPtr hWnd) {
        try {
            Guid iid = IID_IAccessible;
            IAccessible acc = null;
            int hr = AccessibleObjectFromWindow(hWnd, OBJID_CLIENT, ref iid, out acc);
            if (hr == 0) return acc;
        } catch {}
        return null;
    }

    static object[] GetMsaaChildren(IAccessible acc) {
        if (acc == null) return new object[0];
        try {
            int cc = acc.accChildCount;
            if (cc <= 0 || cc > 60) return new object[0];
            object[] arr = new object[cc];
            int got = 0;
            int hr = AccessibleChildren(acc, 0, cc, arr, out got);
            if ((hr == 0 || hr == 1) && got > 0) {
                if (got == cc) return arr;
                object[] trimmed = new object[got];
                Array.Copy(arr, trimmed, got);
                return trimmed;
            }
        } catch {}
        return new object[0];
    }

    // MSAA 的简单子元素由父对象和子 ID 一起标识。
    class MsaaElement {
        public readonly IAccessible Accessible;
        public readonly int ChildId;

        public MsaaElement(IAccessible accessible, int childId) {
            Accessible = accessible;
            ChildId = childId;
        }

        public Rect ReadBounds() {
            try {
                int x, y, width, height;
                Accessible.accLocation(out x, out y, out width, out height, ChildId);
                if (width > 0 && height > 0) return new Rect(x, y, width, height);
            } catch {}
            return Rect.Empty;
        }

        public int ReadState() {
            try { return Convert.ToInt32(Accessible.get_accState(ChildId)); }
            catch { return STATE_SYSTEM_UNAVAILABLE; }
        }
    }

    static bool HasAddressBarName(string name) {
        return name == "地址和搜索栏" || name == "地址栏" || name == "搜索或输入网址" ||
            string.Equals(name, "Address and search bar", StringComparison.OrdinalIgnoreCase) ||
            string.Equals(name, "Address bar", StringComparison.OrdinalIgnoreCase) ||
            string.Equals(name, "Search or type a URL", StringComparison.OrdinalIgnoreCase);
    }

    static bool IsInTitleBar(Rect bounds, Rect window) {
        return !bounds.IsEmpty && !window.IsEmpty && bounds.Width > 0 && bounds.Height > 0 &&
            window.Contains(bounds) && bounds.Top < window.Top + TOP_BAR_MAX_HEIGHT;
    }

    static void CollectMsaaAddressControls(MsaaElement el, int depth, Rect winRect,
        List<OmniboxInfo> inputs, List<SearchBtnInfo> buttons) {
        if (depth > 10) return;
        try {
            int role = Convert.ToInt32(el.Accessible.get_accRole(el.ChildId));
            if (role == ROLE_SYSTEM_DOCUMENT) return;
            Rect bounds = el.ReadBounds();
            if (!bounds.IsEmpty && bounds.Top >= winRect.Top + TOP_BAR_MAX_HEIGHT) return;

            if ((role == ROLE_SYSTEM_TEXT || (buttons != null && role == ROLE_SYSTEM_PUSHBUTTON)) &&
                IsInTitleBar(bounds, winRect) && HasAddressBarName(el.Accessible.get_accName(el.ChildId))) {
                int state = el.ReadState();
                int unavailable = STATE_SYSTEM_UNAVAILABLE | STATE_SYSTEM_INVISIBLE | STATE_SYSTEM_OFFSCREEN;
                if ((state & unavailable) == 0) {
                    if (role == ROLE_SYSTEM_TEXT && (state & STATE_SYSTEM_FOCUSABLE) != 0) {
                        inputs.Add(new OmniboxInfo { Source = "MSAA:AddressBar", MsaaEl = el });
                    } else if (role == ROLE_SYSTEM_PUSHBUTTON &&
                        !string.IsNullOrEmpty(el.Accessible.get_accDefaultAction(el.ChildId))) {
                        buttons.Add(new SearchBtnInfo { Source = "MSAA:AddressBarButton", MsaaEl = el });
                    }
                }
            }
        } catch {}

        if (el.ChildId != 0) return;
        foreach (object child in GetMsaaChildren(el.Accessible)) {
            IAccessible childAccessible = child as IAccessible;
            if (childAccessible != null) {
                CollectMsaaAddressControls(new MsaaElement(childAccessible, 0), depth + 1, winRect, inputs, buttons);
            } else if (child is int && (int)child > 0) {
                CollectMsaaAddressControls(new MsaaElement(el.Accessible, (int)child), depth + 1, winRect, inputs, buttons);
            }
        }
    }

    static void ScanMsaaAddressBar(IntPtr hWnd, Rect winRect, bool findButton,
        out OmniboxInfo openOmni, out SearchBtnInfo searchBtn) {
        openOmni = null;
        searchBtn = null;
        IAccessible root = GetMsaaRoot(hWnd);
        if (root == null) return;

        var inputs = new List<OmniboxInfo>();
        var buttons = findButton ? new List<SearchBtnInfo>() : null;
        CollectMsaaAddressControls(new MsaaElement(root, 0), 0, winRect, inputs, buttons);
        if (inputs.Count == 1) openOmni = inputs[0];
        if (inputs.Count == 0 && buttons != null && buttons.Count == 1) searchBtn = buttons[0];
    }

    static bool ScanUiaAddressBar(AutomationElement winEl, Rect winRect, int winTop, bool findButton,
        out OmniboxInfo openOmni, out SearchBtnInfo searchBtn) {
        openOmni = null;
        searchBtn = null;
        var inputs = new List<OmniboxInfo>();
        var buttons = new List<SearchBtnInfo>();
        var compactButtons = new List<SearchBtnInfo>();
        int locationBarCount = 0;
        var walker = TreeWalker.RawViewWalker;
        var cache = CreateTopBarCacheRequest();
        bool foundLocationBar = false;

        foreach (AutomationElement container in CollectTopBarUiaElements(winEl, winTop)) {
            Rect containerBounds = SafeCachedRect(container);
            if (SafeCachedClassName(container) != "LocationBarView" ||
                !IsInTitleBar(containerBounds, winRect)) continue;
            locationBarCount++;

            try {
                AutomationElement input = null;
                var locationButtons = new List<SearchBtnInfo>();
                int inputCount = 0;
                int buttonCount = 0;
                for (var child = walker.GetFirstChild(container, cache); child != null;
                    child = walker.GetNextSibling(child, cache)) {
                    string cls = SafeCachedClassName(child);
                    ControlType type = SafeCachedControlType(child);
                    if (type == ControlType.Button) buttonCount++;
                    if (cls == "OmniboxViewViews" && type == ControlType.Edit) {
                        input = child;
                        inputCount++;
                    } else if (findButton && cls == "ImageButton" && type == ControlType.Button &&
                        IsInTitleBar(SafeCachedRect(child), winRect) && child.Current.IsEnabled && !child.Current.IsOffscreen) {
                        object pattern;
                        if (child.TryGetCurrentPattern(InvokePattern.Pattern, out pattern)) {
                            locationButtons.Add(new SearchBtnInfo {
                                Source = "UIA2:LocationBarView/ImageButton", UiaEl = child, UiaAction = (InvokePattern)pattern
                            });
                        }
                    }
                }

                if (inputCount == 0) continue;
                foundLocationBar = true;
                if (inputCount != 1) continue;

                Rect inputBounds = SafeCachedRect(input);
                var inputState = input.Current;
                // 收起的地址栏也可能暴露一个非空矩形，但它在 LocationBarView 外且不可聚焦。
                bool inputInContainer = !inputBounds.IsEmpty && inputBounds.Width > 0 && inputBounds.Height > 0 &&
                    containerBounds.Contains(inputBounds);
                if (!inputInContainer && !inputState.IsKeyboardFocusable) {
                    buttons.AddRange(locationButtons);
                    if (findButton && buttonCount == 0) {
                        var state = container.Current;
                        if (CompactAddressBar.IsCandidate(containerBounds, inputBounds, winRect,
                            state.IsEnabled, state.IsOffscreen, state.IsKeyboardFocusable,
                            inputState.IsEnabled, inputState.IsOffscreen, inputState.IsKeyboardFocusable)) {
                            compactButtons.Add(new SearchBtnInfo {
                                Source = "UIA2:LocationBarView/CompactPane", UiaEl = container,
                                CompactInput = input, IconBounds = containerBounds
                            });
                        }
                    }
                    continue;
                }

                object valuePattern;
                if (inputInContainer && !inputState.IsOffscreen && inputState.IsEnabled && inputState.IsKeyboardFocusable &&
                    input.TryGetCurrentPattern(ValuePattern.Pattern, out valuePattern) &&
                    !((ValuePattern)valuePattern).Current.IsReadOnly) {
                    inputs.Add(new OmniboxInfo { Source = "UIA2:Omnibox", UiaEl = input });
                }
            } catch (ElementNotAvailableException) {}
        }

        if (inputs.Count == 1) openOmni = inputs[0];
        if (inputs.Count == 0) {
            if (buttons.Count == 1) {
                searchBtn = buttons[0];
            } else if (buttons.Count > 1) {
                searchBtn = SearchIcon.FindUnique(new IntPtr(winEl.Current.NativeWindowHandle), buttons);
            } else if (CompactAddressBar.CanUseFallback(inputs.Count, buttons.Count, compactButtons.Count, locationBarCount)) {
                searchBtn = compactButtons[0];
            }
        }
        return foundLocationBar;
    }

    // 新版放大镜直接画在紧凑的 LocationBarView 上，不再提供独立 ImageButton。
    // 保留旧按钮路径；仅在无旧候选且地址栏唯一时，按实时控件边界展开。
    static class CompactAddressBar {
        [DllImport("user32.dll")]
        static extern IntPtr SetThreadDpiAwarenessContext(IntPtr context);
        [DllImport("user32.dll")]
        static extern IntPtr WindowFromPoint(System.Drawing.Point point);
        [DllImport("user32.dll")]
        static extern IntPtr GetAncestor(IntPtr hWnd, uint flags);
        [DllImport("user32.dll")]
        static extern bool ScreenToClient(IntPtr hWnd, ref System.Drawing.Point point);
        [DllImport("user32.dll")]
        static extern bool PostMessage(IntPtr hWnd, uint message, IntPtr wParam, IntPtr lParam);

        public static bool CanUseFallback(int openInputs, int legacyButtons, int compactButtons, int locationBars) {
            return openInputs == 0 && legacyButtons == 0 && compactButtons == 1 && locationBars == 1;
        }

        public static bool IsCandidate(Rect bounds, Rect input, Rect window,
            bool enabled, bool offscreen, bool focusable,
            bool inputEnabled, bool inputOffscreen, bool inputFocusable) {
            return IsInTitleBar(bounds, window) && enabled && !offscreen && focusable &&
                inputEnabled && !inputOffscreen && !inputFocusable &&
                bounds.Width >= 16 && bounds.Width <= 128 && bounds.Height >= 16 && bounds.Height <= 128 &&
                // 刚唤起时收起的编辑框可为 Empty；已有窗口也可能暴露容器外的非空矩形。
                (input.IsEmpty || (input.Width > 0 && input.Height > 0 && !bounds.Contains(input)));
        }

        public static bool TryClick(IntPtr hWnd, SearchBtnInfo target) {
            if (hWnd == IntPtr.Zero || target == null || target.UiaEl == null || target.CompactInput == null ||
                GetForegroundWindow() != hWnd) return false;

            IntPtr previousContext = IntPtr.Zero;
            try {
                previousContext = SetThreadDpiAwarenessContext(new IntPtr(-3));
                if (previousContext == IntPtr.Zero) return false;
                var container = target.UiaEl.Current;
                var input = target.CompactInput.Current;
                Rect bounds = container.BoundingRectangle;
                Rect window = AutomationElement.FromHandle(hWnd).Current.BoundingRectangle;
                if (bounds != target.IconBounds || container.ClassName != "LocationBarView" ||
                    input.ClassName != "OmniboxViewViews" || input.ControlType != ControlType.Edit ||
                    !IsCandidate(bounds, input.BoundingRectangle, window,
                        container.IsEnabled, container.IsOffscreen, container.IsKeyboardFocusable,
                        input.IsEnabled, input.IsOffscreen, input.IsKeyboardFocusable)) return false;

                var point = new System.Drawing.Point((int)Math.Floor(bounds.Left + bounds.Width / 2),
                    (int)Math.Floor(bounds.Top + bounds.Height / 2));
                if (GetAncestor(WindowFromPoint(point), 2) != hWnd || !ScreenToClient(hWnd, ref point)) return false;
                IntPtr position = new IntPtr(((point.Y & 0xffff) << 16) | (point.X & 0xffff));
                if (!PostMessage(hWnd, 0x0200, IntPtr.Zero, position)) return false;
                if (GetForegroundWindow() != hWnd || target.UiaEl.Current.BoundingRectangle != bounds) return false;
                bool down = PostMessage(hWnd, 0x0201, new IntPtr(1), position);
                // 无论按下消息是否入队，都尝试释放；不重复点击，避免把地址栏再次收起。
                bool up = PostMessage(hWnd, 0x0202, IntPtr.Zero, position);
                return down && up;
            } catch (Exception ex) {
                LogWarn("Step2", "新版地址栏入口未能展开: " + ex.Message);
                return false;
            } finally {
                if (previousContext != IntPtr.Zero) SetThreadDpiAwarenessContext(previousContext);
            }
        }
    }

    // UIA 未提供按钮名称时，只在多个已确认的地址栏候选之间比较放大镜图形。
    static class SearchIcon {
        const int GA_ROOT = 2;
        static readonly IntPtr PerMonitorDpiAware = new IntPtr(-3);

        [DllImport("user32.dll")]
        static extern IntPtr SetThreadDpiAwarenessContext(IntPtr context);

        [DllImport("user32.dll")]
        static extern IntPtr WindowFromPoint(System.Drawing.Point point);

        [DllImport("user32.dll")]
        static extern IntPtr GetAncestor(IntPtr hWnd, int flags);

        static bool IsWindowAtPoint(IntPtr hWnd, int x, int y) {
            return GetAncestor(WindowFromPoint(new System.Drawing.Point(x, y)), GA_ROOT) == hWnd;
        }

        public static SearchBtnInfo FindUnique(IntPtr hWnd, List<SearchBtnInfo> candidates) {
            if (hWnd == IntPtr.Zero || GetForegroundWindow() != hWnd) return null;

            try {
                IntPtr previousContext = SetThreadDpiAwarenessContext(PerMonitorDpiAware);
                if (previousContext == IntPtr.Zero) return null;
                try {
                    SearchBtnInfo match = null;
                    var occupied = new List<Rect>();
                    foreach (SearchBtnInfo candidate in candidates) {
                        Rect bounds = candidate.UiaEl.Current.BoundingRectangle;
                        if (bounds.IsEmpty || bounds.Width < 16 || bounds.Height < 16 ||
                            bounds.Width > 128 || bounds.Height > 128) return null;
                        foreach (Rect other in occupied) {
                            Rect overlap = Rect.Intersect(bounds, other);
                            if (!overlap.IsEmpty && overlap.Width > 0 && overlap.Height > 0) return null;
                        }
                        occupied.Add(bounds);

                        int left = (int)Math.Ceiling(bounds.Left);
                        int top = (int)Math.Ceiling(bounds.Top);
                        int right = (int)Math.Floor(bounds.Right);
                        int bottom = (int)Math.Floor(bounds.Bottom);
                        if (!IsWindowAtPoint(hWnd, left, top) || !IsWindowAtPoint(hWnd, right - 1, top) ||
                            !IsWindowAtPoint(hWnd, left, bottom - 1) || !IsWindowAtPoint(hWnd, right - 1, bottom - 1) ||
                            !IsWindowAtPoint(hWnd, (left + right) / 2, (top + bottom) / 2)) return null;

                        using (var bitmap = new Bitmap(right - left, bottom - top)) {
                            using (Graphics graphics = Graphics.FromImage(bitmap)) {
                                graphics.CopyFromScreen(left, top, 0, 0, bitmap.Size);
                            }
                            if (!IsMagnifier(bitmap)) continue;
                        }

                        if (match != null) return null;
                        candidate.IconBounds = bounds;
                        match = candidate;
                    }

                    if (match != null && GetForegroundWindow() == hWnd &&
                        match.UiaEl.Current.BoundingRectangle == match.IconBounds) {
                        match.Source += "/Magnifier";
                        return match;
                    }
                    return null;
                } finally {
                    SetThreadDpiAwarenessContext(previousContext);
                }
            } catch (Exception ex) {
                LogWarn("Step2", "无法读取搜索图标: " + ex.Message);
                return null;
            }
        }

        static bool IsMagnifier(Bitmap bitmap) {
            int inset = Math.Max(2, Math.Min(bitmap.Width, bitmap.Height) / 6);
            int width = bitmap.Width - 2 * inset;
            int height = bitmap.Height - 2 * inset;
            if (width < 6 || height < 6) return false;

            var levels = new int[width, height];
            var border = new List<int>();
            for (int y = 0; y < height; y++) {
                for (int x = 0; x < width; x++) {
                    Color color = bitmap.GetPixel(x + inset, y + inset);
                    int level = (299 * color.R + 587 * color.G + 114 * color.B) / 1000;
                    levels[x, y] = level;
                    if (x == 0 || y == 0 || x == width - 1 || y == height - 1) border.Add(level);
                }
            }
            border.Sort();
            int background = border[border.Count / 2];
            int peak = 0;
            for (int y = 0; y < height; y++) {
                for (int x = 0; x < width; x++) {
                    levels[x, y] = Math.Abs(levels[x, y] - background);
                    peak = Math.Max(peak, levels[x, y]);
                }
            }
            if (peak < 40) return false;

            double threshold = Math.Max(22, peak * 0.28);
            int left = width, right = -1, top = height, bottom = -1;
            for (int y = 0; y < height; y++) {
                for (int x = 0; x < width; x++) {
                    if (levels[x, y] < threshold) continue;
                    left = Math.Min(left, x);
                    right = Math.Max(right, x);
                    top = Math.Min(top, y);
                    bottom = Math.Max(bottom, y);
                }
            }

            int spanX = right - left + 1;
            int spanY = bottom - top + 1;
            if (spanX < 6 || spanY < 6 || spanX < spanY * 0.76 || spanX > spanY * 1.33 ||
                left == 0 || top == 0 || right == width - 1 || bottom == height - 1) return false;

            // 将实际笔画缩放到同一坐标范围，对照圆环和右下斜柄。
            int intersection = 0, union = 0, handle = 0, handleOverlap = 0;
            int hole = 0, filledHole = 0;
            for (int y = top; y <= bottom; y++) {
                for (int x = left; x <= right; x++) {
                    double u = (x - left + 0.5) / spanX;
                    double v = (y - top + 0.5) / spanY;
                    double dx = u - 0.42, dy = v - 0.42;
                    double radius = Math.Sqrt(dx * dx + dy * dy);
                    bool ring = Math.Abs(radius - 0.38) <= 0.067;
                    bool stem = (u + v) / 2 >= 0.72 && Math.Abs(u - v) <= 0.10;
                    bool ink = levels[x, y] >= threshold;
                    if (ink || ring || stem) union++;
                    if (ink && (ring || stem)) intersection++;
                    if (radius <= 0.20) {
                        hole++;
                        if (ink) filledHole++;
                    }
                    if (stem) {
                        handle++;
                        if (ink) handleOverlap++;
                    }
                }
            }
            return union > 0 && handle > 0 && hole > 0 && intersection >= union * 0.60 &&
                handleOverlap >= handle * 0.75 && filledHole <= hole * 0.10;
        }
    }

    static void ScanTopBarOnce(IntPtr hWnd, AutomationElement winEl, Rect winRect, int winTop,
        out OmniboxInfo openOmni, out SearchBtnInfo searchBtn) {
        if (!ScanUiaAddressBar(winEl, winRect, winTop, true, out openOmni, out searchBtn)) {
            ScanMsaaAddressBar(hWnd, winRect, true, out openOmni, out searchBtn);
        }
    }

    static OmniboxInfo WaitForOmnibox(IntPtr hWnd, AutomationElement winEl, bool useMsaa, int timeoutMs) {
        Stopwatch timer = Stopwatch.StartNew();
        while (timer.ElapsedMilliseconds < timeoutMs) {
            Rect winRect = SafeGetBoundingRectangle(winEl);
            if (!winRect.IsEmpty) {
                OmniboxInfo box;
                SearchBtnInfo unused;
                if (useMsaa) {
                    ScanMsaaAddressBar(hWnd, winRect, false, out box, out unused);
                } else {
                    ScanUiaAddressBar(winEl, winRect, (int)winRect.Top, false, out box, out unused);
                }
                if (box != null) return box;
            }
            Thread.Sleep(40);
        }
        return null;
    }

    static string ReadOmniboxValue(OmniboxInfo box) {
        try {
            if (box.UiaEl != null) {
                object pattern;
                if (box.UiaEl.TryGetCurrentPattern(ValuePattern.Pattern, out pattern)) {
                    return ((ValuePattern)pattern).Current.Value ?? string.Empty;
                }
            } else {
                return box.MsaaEl.Accessible.get_accValue(box.MsaaEl.ChildId) ?? string.Empty;
            }
        } catch {}
        return string.Empty;
    }

    static bool ValueMatchesTarget(string actual, string targetUrl) {
        if (string.IsNullOrWhiteSpace(actual)) return false;
        if (string.Equals(actual, targetUrl, StringComparison.Ordinal)) return true;

        Uri expected;
        if (!Uri.TryCreate(targetUrl, UriKind.Absolute, out expected) ||
            (expected.Scheme != Uri.UriSchemeHttps && expected.Scheme != Uri.UriSchemeHttp)) return false;

        // 地址栏可能省略协议，使用目标协议恢复后再比较整个 URL。
        actual = actual.Trim();
        if (!actual.StartsWith("http://", StringComparison.OrdinalIgnoreCase) &&
            !actual.StartsWith("https://", StringComparison.OrdinalIgnoreCase)) {
            actual = expected.Scheme + "://" + actual;
        }
        Uri parsed;
        return Uri.TryCreate(actual, UriKind.Absolute, out parsed) &&
            string.Equals(parsed.AbsoluteUri, expected.AbsoluteUri, StringComparison.Ordinal);
    }

    static bool OmniboxHasFocus(IntPtr hWnd, OmniboxInfo box) {
        if (GetForegroundWindow() != hWnd) return false;
        try {
            if (box.UiaEl != null) {
                return box.UiaEl.Current.HasKeyboardFocus && box.UiaEl.Current.IsEnabled &&
                    !box.UiaEl.Current.IsOffscreen && !box.UiaEl.Current.BoundingRectangle.IsEmpty;
            }
            int state = box.MsaaEl.ReadState();
            int unavailable = STATE_SYSTEM_UNAVAILABLE | STATE_SYSTEM_INVISIBLE | STATE_SYSTEM_OFFSCREEN;
            return (state & (STATE_SYSTEM_FOCUSED | unavailable)) == STATE_SYSTEM_FOCUSED &&
                !box.MsaaEl.ReadBounds().IsEmpty;
        } catch {
            return false;
        }
    }

    static bool FocusOmnibox(IntPtr hWnd, OmniboxInfo box) {
        if (GetForegroundWindow() != hWnd) return false;
        if (OmniboxHasFocus(hWnd, box)) return true;

        try {
            if (box.UiaEl != null) {
                box.UiaEl.SetFocus();
            } else {
                box.MsaaEl.Accessible.accSelect(SELFLAG_TAKEFOCUS, box.MsaaEl.ChildId);
            }
        } catch {
            return false;
        }

        Stopwatch timer = Stopwatch.StartNew();
        while (timer.ElapsedMilliseconds < 500 && GetForegroundWindow() == hWnd) {
            if (OmniboxHasFocus(hWnd, box)) return true;
            Thread.Sleep(25);
        }
        return false;
    }

    static bool TrySubmitUrl(IntPtr hWnd, OmniboxInfo box, string targetUrl, out string detail) {
        detail = "未能确认视频号窗口和地址栏焦点";
        if (!FocusOmnibox(hWnd, box)) return false;

        string backupClip = BackupClipboardText();
        if (!OmniboxHasFocus(hWnd, box)) return false;
        detail = "无法写入目标网址到剪贴板";
        if (!SetClipboardText(hWnd, targetUrl)) return false;

        try {
            detail = "输入目标网址前视频号地址栏失去焦点";
            if (!OmniboxHasFocus(hWnd, box)) return false;
            SendKeyCombo(VK_CONTROL, VK_A);
            if (!OmniboxHasFocus(hWnd, box)) return false;
            SendKeyCombo(VK_CONTROL, VK_V);

            detail = "地址栏内容与目标网址不匹配，或提交前焦点发生变化";
            Stopwatch timer = Stopwatch.StartNew();
            while (timer.ElapsedMilliseconds < 700 && OmniboxHasFocus(hWnd, box)) {
                if (ValueMatchesTarget(ReadOmniboxValue(box), targetUrl) && OmniboxHasFocus(hWnd, box)) {
                    SendEnterKey();
                    detail = "";
                    return true;
                }
                Thread.Sleep(25);
            }
            return false;
        } finally {
            if (backupClip != null && BackupClipboardText() == targetUrl) SetClipboardText(hWnd, backupClip);
        }
    }

    // 退出并输出标准化 JSON 结果（保证即使异常也绝对输出合法 JSON）
    static void ExitWithResult(bool success, int code, string errorName, int failedStep, string message, string detail = "", string windowHwnd = "0x0", int clientCount = 0, string pagePath = "") {
        if (g_Exited) return;
        g_Exited = true;
        try { g_Stopwatch.Stop(); } catch {}
        Environment.ExitCode = code;

        StringBuilder json = new StringBuilder();
        json.Append("{");
        json.Append(string.Format("\"success\":{0},", success ? "true" : "false"));
        json.Append(string.Format("\"code\":{0},", code));
        json.Append(string.Format("\"error\":{0},", errorName == null ? "null" : "\"" + errorName + "\""));
        json.Append(string.Format("\"failedStep\":{0},", failedStep));
        json.Append(string.Format("\"message\":\"{0}\",", (message ?? "").Replace("\\", "\\\\").Replace("\"", "\\\"").Replace("\r", "").Replace("\n", " ")));
        json.Append(string.Format("\"detail\":\"{0}\",", (detail ?? "").Replace("\\", "\\\\").Replace("\"", "\\\"").Replace("\r", "").Replace("\n", " ")));
        json.Append(string.Format("\"windowHwnd\":\"{0}\",", windowHwnd ?? "0x0"));
        json.Append(string.Format("\"clientCount\":{0},", clientCount));
        json.Append(string.Format("\"pagePath\":\"{0}\",", pagePath ?? ""));
        json.Append(string.Format("\"durationMs\":{0}", g_Stopwatch.ElapsedMilliseconds));
        json.Append("}");

        if (g_JsonOnly) {
            Console.WriteLine(json.ToString());
        } else {
            if (success) {
                Console.WriteLine(string.Format("[SUCCESS] 微信视频号端到端调起成功！总耗时: {0}ms", g_Stopwatch.ElapsedMilliseconds));
            } else {
                Console.WriteLine(string.Format("[FAILURE] 执行中断于步骤 {0} (错误码: {1})，耗时: {2}ms", failedStep, code, g_Stopwatch.ElapsedMilliseconds));
            }
            Console.WriteLine("[JSON_RESULT] " + json.ToString());
        }
    }

    // 备份原剪贴板文本（避免破坏用户正在复制的内容）
    static string BackupClipboardText() {
        try {
            if (!IsClipboardFormatAvailable(CF_UNICODETEXT)) return null;
            if (!OpenClipboard(IntPtr.Zero)) return null;
            try {
                IntPtr hData = GetClipboardData(CF_UNICODETEXT);
                if (hData == IntPtr.Zero) return null;
                IntPtr ptr = GlobalLock(hData);
                if (ptr == IntPtr.Zero) return null;
                try {
                    return Marshal.PtrToStringUni(ptr);
                } finally {
                    GlobalUnlock(hData);
                }
            } finally {
                CloseClipboard();
            }
        } catch {
            return null;
        }
    }

    // 写入失败时终止输入，避免把原有剪贴板内容粘贴到地址栏。
    static bool SetClipboardText(IntPtr hWnd, string text) {
        for (int retry = 0; retry < 5; retry++) {
            if (OpenClipboard(hWnd)) {
                IntPtr hGlobal = IntPtr.Zero;
                try {
                    byte[] bytes = Encoding.Unicode.GetBytes(text + "\0");
                    hGlobal = GlobalAlloc(0x0002, (UIntPtr)bytes.Length);
                    if (hGlobal == IntPtr.Zero) return false;
                    IntPtr target = GlobalLock(hGlobal);
                    if (target == IntPtr.Zero) return false;
                    try {
                        Marshal.Copy(bytes, 0, target, bytes.Length);
                    } finally {
                        GlobalUnlock(hGlobal);
                    }

                    if (!EmptyClipboard() || SetClipboardData(CF_UNICODETEXT, hGlobal) == IntPtr.Zero) return false;
                    hGlobal = IntPtr.Zero; // 所有权已转移到系统剪贴板。
                    return true;
                } finally {
                    if (hGlobal != IntPtr.Zero) GlobalFree(hGlobal);
                    CloseClipboard();
                }
            }
            Thread.Sleep(50);
        }
        return false;
    }

    static void SendKeyCombo(byte modVk, byte keyVk) {
        keybd_event(modVk, 0, 0, UIntPtr.Zero);
        keybd_event(keyVk, 0, 0, UIntPtr.Zero);
        Thread.Sleep(25);
        keybd_event(keyVk, 0, KEYEVENTF_KEYUP, UIntPtr.Zero);
        keybd_event(modVk, 0, KEYEVENTF_KEYUP, UIntPtr.Zero);
    }

    static void SendEnterKey() {
        keybd_event(VK_RETURN, 0, 0, UIntPtr.Zero);
        Thread.Sleep(40);
        keybd_event(VK_RETURN, 0, KEYEVENTF_KEYUP, UIntPtr.Zero);
    }

    // 前置守护：微信运行/登录检测
    static string EnsureWeChatRunning() {
        Process[] procs = Process.GetProcesses();
        string wechatExePath = null;
        foreach (var p in procs) {
            string name = p.ProcessName.ToLower();
            if (name == "weixin" || name == "wechat") {
                IntPtr hProc = OpenProcess(0x1000, false, (uint)p.Id);
                if (hProc != IntPtr.Zero) {
                    StringBuilder sb = new StringBuilder(1024);
                    uint size = (uint)sb.Capacity;
                    if (QueryFullProcessImageName(hProc, 0, sb, out size)) {
                        wechatExePath = sb.ToString();
                    }
                    CloseHandle(hProc);
                }
                if (!string.IsNullOrEmpty(wechatExePath) && File.Exists(wechatExePath)) {
                    break;
                }
            }
        }
        return wechatExePath;
    }

    // 前置自愈：检测修复 HKCU\Software\Classes\weixin 协议
    static bool EnsureWeixinProtocol(string wechatExe) {
        try {
            string regPath = @"Software\Classes\weixin";
            using (var key = Registry.CurrentUser.OpenSubKey(regPath + @"\shell\open\command", false)) {
                if (key != null) {
                    string cmd = key.GetValue("") as string;
                    if (!string.IsNullOrEmpty(cmd) && cmd.IndexOf(wechatExe, StringComparison.OrdinalIgnoreCase) >= 0) {
                        return true;
                    }
                }
            }

            LogWarn("Guard", "检测到 weixin:// 注册表关联不完整，执行静默自愈...");
            using (var rootKey = Registry.CurrentUser.CreateSubKey(regPath)) {
                rootKey.SetValue("", "weixinProtocol");
                rootKey.SetValue("URL Protocol", "");
            }
            using (var iconKey = Registry.CurrentUser.CreateSubKey(regPath + @"\DefaultIcon")) {
                iconKey.SetValue("", "\"" + wechatExe + "\",1");
            }
            using (var cmdKey = Registry.CurrentUser.CreateSubKey(regPath + @"\shell\open\command")) {
                cmdKey.SetValue("", "\"" + wechatExe + "\" \"%1\"");
            }
            LogInfo("Guard", "weixin:// 协议已自动自愈修复完成");
            return true;
        } catch (Exception ex) {
            LogWarn("Guard", "注册表自愈受限: " + ex.Message);
            return false;
        }
    }

    // 精准枚举属于 WeChatAppEx 的 Chrome_WidgetWin_0 窗口
    static List<IntPtr> SnapshotVideoWindows(IntPtr hDesk) {
        List<IntPtr> list = new List<IntPtr>();
        EnumDesktopWindows(hDesk, (hWnd, lParam) => {
            if (IsWindowVisible(hWnd)) {
                StringBuilder sbCls = new StringBuilder(256);
                GetClassName(hWnd, sbCls, 256);
                if (sbCls.ToString() == "Chrome_WidgetWin_0") {
                    uint pid;
                    GetWindowThreadProcessId(hWnd, out pid);
                    try {
                        string pName = Process.GetProcessById((int)pid).ProcessName;
                        if (pName.Equals("WeChatAppEx", StringComparison.OrdinalIgnoreCase)) {
                            list.Add(hWnd);
                        }
                    } catch {}
                }
            }
            return true;
        }, IntPtr.Zero);
        return list;
    }

    static bool IsVideoWindow(AutomationElement winEl) {
        try {
            var videoName = new OrCondition(
                new PropertyCondition(AutomationElement.NameProperty, "视频号"),
                new PropertyCondition(AutomationElement.NameProperty, "WeChat Channels", PropertyConditionFlags.IgnoreCase));
            if (winEl.FindFirst(TreeScope.Element, videoName) != null) return true;

            var visibleVideoPage = new AndCondition(videoName,
                new PropertyCondition(AutomationElement.ControlTypeProperty, ControlType.Document),
                new PropertyCondition(AutomationElement.IsOffscreenProperty, false));
            Rect winBounds = SafeGetBoundingRectangle(winEl);
            foreach (AutomationElement page in winEl.FindAll(TreeScope.Descendants, visibleVideoPage)) {
                Rect bounds = SafeGetBoundingRectangle(page);
                if (!bounds.IsEmpty && bounds.Width > 0 && bounds.Height > 0 && winBounds.Contains(bounds)) return true;
            }
        } catch {}
        return false;
    }

    static IntPtr SelectVideoWindow(List<IntPtr> before, List<IntPtr> current, bool allowReuse) {
        var opened = new List<IntPtr>();
        foreach (IntPtr hWnd in current) {
            if (!before.Contains(hWnd)) opened.Add(hWnd);
        }

        List<IntPtr> candidates = opened.Count > 0 ? opened : current;
        if (opened.Count == 0 && !allowReuse) return IntPtr.Zero;

        IntPtr selected = IntPtr.Zero;
        foreach (IntPtr hWnd in candidates) {
            try {
                if (!IsVideoWindow(AutomationElement.FromHandle(hWnd))) continue;
                if (selected != IntPtr.Zero) return IntPtr.Zero;
                selected = hWnd;
            } catch (ElementNotAvailableException) {}
        }
        return selected;
    }

    // 静默底层协议唤醒 (零物理按键模拟，双通道系统级派发)
    static void LaunchProtocolSilent(string protocolUrl) {
        try {
            // 通道 1: Windows Shell API 直调 (SW_SHOWNORMAL；SW_HIDE 会让微信把视频号窗口以隐藏状态创建)
            IntPtr ret = ShellExecute(IntPtr.Zero, "open", protocolUrl, null, null, 1);
            if (ret.ToInt64() > 32) return;
        } catch {}

        try {
            // 通道 2: 静默 cmd.exe start 兜底 (无窗运行)
            var psi = new ProcessStartInfo {
                FileName = "cmd.exe",
                Arguments = "/d /s /c start \"\" \"" + protocolUrl + "\"",
                CreateNoWindow = true,
                UseShellExecute = false,
                WindowStyle = ProcessWindowStyle.Hidden
            };
            using (var p = Process.Start(psi)) {
                if (p != null) p.WaitForExit(1000);
            }
        } catch {}
    }

    // 单次调起与导航尝试
    static bool ExecuteAttempt(string targetUrl, string expectedPath, IntPtr hDesk,
        out int errCode, out string errCodeName, out int errStep, out string errMsg, out string errDetail) {

        errCode = 0;
        errCodeName = null;
        errStep = 0;
        errMsg = "";
        errDetail = "";

        // ====================================================
        // [阶段 0] 前置守护检查
        // ====================================================
        string wechatExe = EnsureWeChatRunning();
        if (string.IsNullOrEmpty(wechatExe)) {
            errMsg = "微信未在运行或未登录，请先启动微信";
            errCode = CODE_WECHAT_NOT_RUNNING;
            errCodeName = "WECHAT_NOT_RUNNING";
            errStep = 0;
            errDetail = "未找到 Weixin.exe 或 WeChat.exe 进程";
            return false;
        }
        LogInfo("Guard", string.Format("微信进程活跃, 路径={0}", wechatExe));
        EnsureWeixinProtocol(wechatExe);

        // ====================================================
        // [步骤 1] 纯静默协议拉起视频号原生窗口 (彻底抛弃物理模拟)
        // ====================================================
        var beforeWindows = SnapshotVideoWindows(hDesk);
        LaunchProtocolSilent("weixin://launchfinder");

        IntPtr hVideoWin = IntPtr.Zero;
        for (int i = 0; i < 20; i++) {
            Thread.Sleep(300);
            var currentWindows = SnapshotVideoWindows(hDesk);
            hVideoWin = SelectVideoWindow(beforeWindows, currentWindows, i >= 5);
            if (hVideoWin != IntPtr.Zero) break;

            if (i == 6) {
                LaunchProtocolSilent("weixin://launchfinder");
            }
        }

        if (hVideoWin == IntPtr.Zero) {
            errMsg = "未能检测到微信视频号窗口 (Chrome_WidgetWin_0)";
            errCode = CODE_WINDOW_NOT_FOUND;
            errCodeName = "WINDOW_NOT_FOUND";
            errStep = 1;
            errDetail = "未能唯一确认带有视频号页面的 WeChatAppEx 窗口";
            return false;
        }

        string hwndStr = string.Format("0x{0:X}", hVideoWin.ToInt64());
        LogInfo("Step1", string.Format("视频号窗口就绪: HWND={0}", hwndStr));
        try {
            ShowWindow(hVideoWin, SW_RESTORE);
            SetForegroundWindow(hVideoWin);
            BringWindowToTop(hVideoWin);
        } catch {}
        Thread.Sleep(150);

        // ====================================================
        // [步骤 2] 唯一确认并展开标题栏地址栏
        // ====================================================
        AutomationElement winEl = null;
        try {
            winEl = AutomationElement.FromHandle(hVideoWin);
        } catch (ElementNotAvailableException) {}
        if (winEl == null || !IsVideoWindow(winEl)) {
            errMsg = "视频号窗口已不可用或页面已切换";
            errCode = CODE_WINDOW_NOT_FOUND;
            errCodeName = "WINDOW_NOT_FOUND";
            errStep = 1;
            return false;
        }

        Rect winRect = SafeGetBoundingRectangle(winEl);
        OmniboxInfo omni;
        SearchBtnInfo searchBtn;
        ScanTopBarOnce(hVideoWin, winEl, winRect, winRect.IsEmpty ? 0 : (int)winRect.Top, out omni, out searchBtn);

        errCode = CODE_SEARCH_BTN_NOT_FOUND;
        errCodeName = "SEARCH_BTN_NOT_FOUND";
        errStep = 2;
        if (omni == null) {
            if (searchBtn == null) {
                errMsg = "未能唯一定位标题栏搜索按钮";
                errDetail = "未找到可确认的地址栏按钮，或多个候选中无法唯一辨认放大镜图标";
                return false;
            }

            LogInfo("Step2", "定位到搜索按钮 [" + searchBtn.Source + "]");
            try {
                if (searchBtn.UiaAction != null) {
                    if (!searchBtn.IconBounds.IsEmpty && (GetForegroundWindow() != hVideoWin ||
                        searchBtn.UiaEl.Current.BoundingRectangle != searchBtn.IconBounds)) {
                        errMsg = "核对图标后窗口布局或焦点已变化";
                        return false;
                    }
                    searchBtn.UiaAction.Invoke();
                } else if (searchBtn.CompactInput != null) {
                    // 新入口开始交互后，沿用地址栏失败码，禁止重跑整套流程重复点击或提交。
                    errCode = CODE_OMNIBOX_NOT_FOUND;
                    errCodeName = "OMNIBOX_NOT_FOUND";
                    errStep = 3;
                    if (!CompactAddressBar.TryClick(hVideoWin, searchBtn)) {
                        errMsg = "未能展开新版标题栏地址栏，或窗口布局及焦点已变化";
                        return false;
                    }
                } else {
                    searchBtn.MsaaEl.Accessible.accDoDefaultAction(searchBtn.MsaaEl.ChildId);
                }
            } catch (ElementNotAvailableException) {
                errMsg = "搜索按钮在触发前已失效";
                return false;
            } catch (Exception ex) {
                // 部分提供程序会在收到动作后抛出异常，继续观察地址栏状态，避免触发第二次。
                LogWarn("Step2", "搜索按钮动作未确认: " + ex.Message);
            }

            omni = WaitForOmnibox(hVideoWin, winEl, searchBtn.MsaaEl != null, 2500);
        } else {
            LogInfo("Step2", "地址栏已展开");
        }

        // ====================================================
        // [步骤 3] 确认地址栏焦点，读回网址后提交
        // ====================================================
        errCode = CODE_OMNIBOX_NOT_FOUND;
        errCodeName = "OMNIBOX_NOT_FOUND";
        errStep = 3;
        if (omni == null) {
            errMsg = "未能确认标题栏地址栏已展开";
            errDetail = "搜索按钮触发后未找到可聚焦的地址栏";
            return false;
        }

        LogInfo("Step3", "定位到地址栏 [" + omni.Source + "]");
        if (!TrySubmitUrl(hVideoWin, omni, targetUrl, out errDetail)) {
            errMsg = "未能安全提交目标网址";
            return false;
        }
        LogInfo("Step3", "地址栏网址已校验并提交");

        // 如果显式传入了 --url 打开具体链接，完成回车输入后即视为成功打开，跳过步骤 4 的代理连接校验
        if (g_HasExplicitUrl) {
            LogInfo("Step3", "已输入链接并回车，显式 URL 模式直接完成");
            ExitWithResult(true, CODE_SUCCESS, null, 0, "链接已成功打开", "", hwndStr, 0, expectedPath);
            return true;
        }

        // ====================================================
        // [步骤 4] 轮询健康端点验证 clientCount >= 1
        // ====================================================
        LogInfo("Step4", "轮询代理健康端点 http://127.0.0.1:2025/__wx_channels_api/health ...");
        bool clientReady = false;
        string lastResponse = "";

        for (int s = 1; s <= 20; s++) {
            Thread.Sleep(1000);
            try {
                HttpWebRequest req = (HttpWebRequest)WebRequest.Create("http://127.0.0.1:2025/__wx_channels_api/health");
                req.Timeout = 1500;
                using (HttpWebResponse resp = (HttpWebResponse)req.GetResponse()) {
                    using (StreamReader sr = new StreamReader(resp.GetResponseStream())) {
                        string json = sr.ReadToEnd();
                        lastResponse = json;
                        var match = System.Text.RegularExpressions.Regex.Match(json, "\"clientCount\"\\s*:\\s*(\\d+)");
                        int cnt = 0;
                        if (match.Success && int.TryParse(match.Groups[1].Value, out cnt) && cnt >= 1) {
                            clientReady = true;
                            LogInfo("Step4", string.Format("clientCount={0} 验证成功 (第 {1} 秒)", cnt, s));
                            break;
                        }
                    }
                }
            } catch (Exception ex) {
                lastResponse = ex.Message;
            }
        }

        if (!clientReady) {
            errMsg = "等待客户端连接超时 (20秒内 clientCount 未达成 1)";
            errCode = CODE_CLIENT_CONNECT_TIMEOUT;
            errCodeName = "CLIENT_CONNECT_TIMEOUT";
            errStep = 4;
            errDetail = "最后端点响应: " + lastResponse;
            return false;
        }

        // 全部流程圆满通过！
        ExitWithResult(true, CODE_SUCCESS, null, 0, "全部流程顺利执行通过", "", hwndStr, 1, expectedPath);
        return true;
    }

    // 主执行逻辑，内置 3 次重试机制与全局容错
    static void Run(string[] args) {
        string targetUrl = "https://channels.weixin.qq.com/web/pages/feed?skipLiteApp=1";

        for (int i = 0; i < args.Length; i++) {
            string arg = args[i];
            if (arg.Equals("--json", StringComparison.OrdinalIgnoreCase) || arg.Equals("-j", StringComparison.OrdinalIgnoreCase)) {
                g_JsonOnly = true;
            } else if (arg.Equals("--url", StringComparison.OrdinalIgnoreCase) || arg.Equals("-u", StringComparison.OrdinalIgnoreCase)) {
                if (i + 1 < args.Length) {
                    targetUrl = args[++i];
                    g_HasExplicitUrl = true;
                }
            } else if (arg.StartsWith("http://", StringComparison.OrdinalIgnoreCase) || arg.StartsWith("https://", StringComparison.OrdinalIgnoreCase)) {
                targetUrl = arg;
                g_HasExplicitUrl = true;
            }
        }

        string expectedPath = "/web/pages/feed";
        try {
            Uri parsedUri = new Uri(targetUrl);
            expectedPath = parsedUri.AbsolutePath;
        } catch {}

        g_Stopwatch.Start();

        // 桌面上下文切换
        IntPtr hDesk = OpenDesktop("Default", 0, false, 0x01FF);
        bool deskOk = SetThreadDesktop(hDesk);
        if (!deskOk) {
            LogError("Desktop", "DESKTOP_ACCESS_DENIED", CODE_DESKTOP_ACCESS_DENIED, "无法附加至系统交互式桌面 Default");
            ExitWithResult(false, CODE_DESKTOP_ACCESS_DENIED, "DESKTOP_ACCESS_DENIED", 0, "无法附加至系统交互式桌面 Default", "SetThreadDesktop failed, LastWin32Error=" + Marshal.GetLastWin32Error());
            return;
        }

        try {
            const int MAX_ATTEMPTS = 3;
            string lastErrorMsg = "";
            string lastDetail = "";
            int lastCode = 0;
            string lastCodeName = "";
            int lastStep = 0;

            int attempts = 0;
            for (int attempt = 1; attempt <= MAX_ATTEMPTS; attempt++) {
                attempts = attempt;
                if (attempt > 1) {
                    LogInfo("Retry", string.Format("=== 开始第 {0}/{1} 次重试 ===", attempt, MAX_ATTEMPTS));
                }

                try {
                    bool ok = ExecuteAttempt(targetUrl, expectedPath, hDesk, out lastCode, out lastCodeName, out lastStep, out lastErrorMsg, out lastDetail);
                    if (ok) {
                        return;
                    }
                } catch (Exception ex) {
                    lastStep = 0;
                    lastCode = 1099;
                    lastCodeName = ex.GetType().Name;
                    try { lastErrorMsg = ex.Message ?? ""; } catch { lastErrorMsg = "执行异常"; }
                    try { lastDetail = ex.StackTrace ?? ""; } catch { lastDetail = ""; }
                    LogWarn("Retry", string.Format("第 {0}/{1} 次尝试出现异常: {2}", attempt, MAX_ATTEMPTS, lastErrorMsg));
                }

                // 已开始地址栏交互时，重跑整套流程可能重复打开或提交。
                if (lastCode == CODE_OMNIBOX_NOT_FOUND || lastCode == CODE_CLIENT_CONNECT_TIMEOUT) break;
                if (attempt < MAX_ATTEMPTS) {
                    LogInfo("Retry", string.Format("第 {0} 次尝试未成功 ({1})，等待 1.5 秒后重试...", attempt, lastErrorMsg));
                    Thread.Sleep(1500);
                }
            }

            string failure = string.Format("视频号调起失败 (尝试 {0} 次): {1}", attempts, lastErrorMsg);
            int code = lastCode != 0 ? lastCode : CODE_CLIENT_CONNECT_TIMEOUT;
            string errorName = lastCodeName ?? "LAUNCH_RETRY_EXHAUSTED";
            LogError("Main", errorName, code, failure);
            ExitWithResult(false, code, errorName, lastStep, failure, lastDetail);
        } finally {
            try { CloseDesktop(hDesk); } catch {}
        }
    }

    public static void Main(string[] args) {
        try {
            Console.OutputEncoding = System.Text.Encoding.UTF8;
        } catch {}

        try {
            Run(args);
        } catch (Exception ex) {
            string errType = ex.GetType().Name;
            string errMsg = "";
            try { errMsg = ex.Message ?? ""; } catch { errMsg = "未知异常"; }
            string errStack = "";
            try { errStack = ex.StackTrace ?? ""; } catch {}

            LogError("Fatal", errType, 1099, errMsg);
            ExitWithResult(false, 1099, errType, 0, "程序异常退出: " + errMsg, errStack);
        }
    }
}
