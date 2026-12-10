// axhelper：macOS 无障碍/输入注入小工具。
//
// 设计原则：只做"系统调用翻译"，不含任何决策逻辑。
// Go 主进程通过 stdin/stdout 一行一个 JSON 与它通信。
//
//   {"op":"ping"}
//   {"op":"list_apps"}
//   {"op":"observe","app":"com.apple.TextEdit"}
//   {"op":"click","seq":7,"index":12}
//   {"op":"click","seq":7,"x":500,"y":300}
//   {"op":"type","text":"你好"}
//   {"op":"press","key":"return"}
//   {"op":"scroll","seq":7,"index":12,"direction":"down","distance":1}
//   {"op":"launch","app":"com.apple.TextEdit"}
//   {"op":"screenshot","path":"/tmp/shot.png"}
//   {"op":"prompt_permission"}
//
// 输出：{"ok":true,"result":{...}} 或 {"ok":false,"code":"...","message":"..."}

import Foundation
import AppKit
import ApplicationServices

let kMaxNodes = 900
let kMaxDepth = 30
let kMaxValueLength = 200

struct HelperError: Error {
    let code: String
    let message: String
}

// MARK: - AX 基础读取

func copyAttr(_ el: AXUIElement, _ name: String) -> CFTypeRef? {
    var value: CFTypeRef?
    let err = AXUIElementCopyAttributeValue(el, name as CFString, &value)
    return err == .success ? value : nil
}

func stringAttr(_ el: AXUIElement, _ name: String) -> String? {
    guard let v = copyAttr(el, name) else { return nil }
    if let s = v as? String { return s }
    if let n = v as? NSNumber { return n.stringValue }
    return nil
}

func boolAttr(_ el: AXUIElement, _ name: String) -> Bool? {
    guard let v = copyAttr(el, name) else { return nil }
    if let n = v as? NSNumber { return n.boolValue }
    if let b = v as? Bool { return b }
    return nil
}

func children(_ el: AXUIElement) -> [AXUIElement] {
    (copyAttr(el, kAXChildrenAttribute) as? [AXUIElement]) ?? []
}

func actionsOf(_ el: AXUIElement) -> [String] {
    var names: CFArray?
    guard AXUIElementCopyActionNames(el, &names) == .success else { return [] }
    let raw = (names as? [String]) ?? []
    var out: [String] = []
    for a in raw {
        // macOS 26 上部分元素会返回带换行/冒号的本地化描述，过滤掉
        if a.contains("\n") || a.contains(":") || !a.hasPrefix("AX") { continue }
        out.append(a)
        if out.count >= 8 { break }
    }
    return out
}

func frameOf(_ el: AXUIElement) -> CGRect? {
    guard let pv = copyAttr(el, kAXPositionAttribute), let sv = copyAttr(el, kAXSizeAttribute) else {
        return nil
    }
    var p = CGPoint.zero
    var s = CGSize.zero
    guard AXValueGetValue(pv as! AXValue, .cgPoint, &p),
          AXValueGetValue(sv as! AXValue, .cgSize, &s) else { return nil }
    return CGRect(origin: p, size: s)
}

typealias AXGetWindowFn = @convention(c) (AXUIElement, UnsafeMutablePointer<CGWindowID>) -> AXError

// _AXUIElementGetWindow 是私有符号，但只在本地进程内使用，用来定位窗口截图区域。
let axGetWindow: AXGetWindowFn? = {
    guard let handle = dlopen(nil, RTLD_LAZY),
          let sym = dlsym(handle, "_AXUIElementGetWindow") else { return nil }
    return unsafeBitCast(sym, to: AXGetWindowFn.self)
}()

func windowID(of el: AXUIElement) -> CGWindowID? {
    guard let fn = axGetWindow else { return nil }
    var wid: CGWindowID = 0
    guard fn(el, &wid) == .success, wid != 0 else { return nil }
    return wid
}

// fnv 用来把"结构路径"压成一个短 key（不做安全用途，只求稳定）。
func fnv(_ s: String) -> String {
    var h: UInt64 = 1469598103934665603
    for b in s.utf8 {
        h ^= UInt64(b)
        h &*= 1099511628211
    }
    return String(h, radix: 16)
}

func trimmed(_ s: String?, _ limit: Int = kMaxValueLength) -> String? {
    guard let s = s, !s.isEmpty else { return nil }
    if s.count <= limit { return s }
    return String(s.prefix(limit)) + "…"
}

// MARK: - 输入注入

func postKey(keyCode: CGKeyCode, flags: CGEventFlags = []) {
    let src = CGEventSource(stateID: .hidSystemState)
    let down = CGEvent(keyboardEventSource: src, virtualKey: keyCode, keyDown: true)
    let up = CGEvent(keyboardEventSource: src, virtualKey: keyCode, keyDown: false)
    down?.flags = flags
    up?.flags = flags
    down?.post(tap: .cghidEventTap)
    up?.post(tap: .cghidEventTap)
}

func postClick(_ p: CGPoint, count: Int = 1) {
    CGWarpMouseCursorPosition(p)
    let src = CGEventSource(stateID: .hidSystemState)
    let down = CGEvent(mouseEventSource: src, mouseType: .leftMouseDown,
                       mouseCursorPosition: p, mouseButton: .left)
    let up = CGEvent(mouseEventSource: src, mouseType: .leftMouseUp,
                     mouseCursorPosition: p, mouseButton: .left)
    down?.setIntegerValueField(.mouseEventClickState, value: Int64(count))
    up?.setIntegerValueField(.mouseEventClickState, value: Int64(count))
    down?.post(tap: .cghidEventTap)
    up?.post(tap: .cghidEventTap)
}

func pasteText(_ text: String) {
    let pb = NSPasteboard.general
    let old = pb.string(forType: .string)
    pb.clearContents()
    pb.setString(text, forType: .string)
    postKey(keyCode: 9, flags: .maskCommand) // Cmd+V
    Thread.sleep(forTimeInterval: 0.15)
    pb.clearContents()
    if let old = old {
        pb.setString(old, forType: .string)
    }
}

let keyCodes: [String: CGKeyCode] = [
    "return": 36, "enter": 36, "tab": 48, "escape": 53, "esc": 53,
    "delete": 51, "backspace": 51, "space": 49,
    "up": 126, "down": 125, "left": 123, "right": 124,
    "home": 115, "end": 119, "pageup": 116, "pagedown": 121,
]

// MARK: - Helper

final class Helper {
    private var seq = 0
    private var currentSeq = 0
    private var windowFrame: CGRect = .zero
    private var nodeCount = 0

    // 稳定编号：同一个 App 里，同一个元素始终拿到同一个编号。
    // 这样界面局部变化（比如计算器多出一行历史记录）不会让后面的按钮全部错位。
    private var currentApp = ""
    private var indexByKey: [String: Int] = [:]
    private var elementByIndex: [Int: AXUIElement] = [:]
    private var nextIndex = 1
    private var lastWindow: AXUIElement?
    private var observeDeadline = Date.distantFuture

    func handle(_ req: [String: Any]) -> [String: Any] {
        let op = (req["op"] as? String) ?? ""
        do {
            switch op {
            case "ping":
                return ok([
                    "version": "0.1.0",
                    "ax_trusted": AXIsProcessTrusted(),
                    "screen_trusted": CGPreflightScreenCaptureAccess(),
                ])
            case "prompt_permission":
                let trusted = AXIsProcessTrustedWithOptions(
                    [kAXTrustedCheckOptionPrompt.takeUnretainedValue() as String: true] as CFDictionary)
                return ok(["ax_trusted": trusted])
            case "list_apps":
                return ok(["apps": listApps()])
            case "find_app":
                let query = (req["query"] as? String) ?? (req["app"] as? String) ?? ""
                return ok(["matches": appInfo(query)])
            case "observe":
                return try observe(req)
            case "click":
                return try click(req)
            case "type":
                return try typeText(req)
            case "press":
                return try press(req)
            case "scroll":
                return try scroll(req)
            case "launch":
                return try launch(req)
            case "screenshot":
                return try screenshot(req)
            default:
                throw HelperError(code: "UNKNOWN_OP", message: "未知操作 \(op)")
            }
        } catch let e as HelperError {
            return ["ok": false, "code": e.code, "message": e.message]
        } catch {
            return ["ok": false, "code": "INTERNAL", "message": "\(error)"]
        }
    }

    // MARK: 应用与窗口

    // 已安装应用的缓存（扫描 /Applications 等目录，读 Info.plist 拿中英文名）
    private var installedCache: [(id: String, names: [String], url: URL)]?

    private func installedApps() -> [(id: String, names: [String], url: URL)] {
        if let cache = installedCache { return cache }
        var out: [(String, [String], URL)] = []
        let fm = FileManager.default
        let roots = ["/Applications", "/System/Applications",
                     NSHomeDirectory() + "/Applications"]

        func readBundle(_ url: URL) {
            let infoURL = url.appendingPathComponent("Contents/Info.plist")
            guard let data = try? Data(contentsOf: infoURL),
                  let plist = try? PropertyListSerialization.propertyList(
                    from: data, options: [], format: nil) as? [String: Any] else { return }
            var names: [String] = []
            for key in ["CFBundleDisplayName", "CFBundleName"] {
                if let n = plist[key] as? String, !n.isEmpty { names.append(n) }
            }
            names.append(url.deletingPathExtension().lastPathComponent)
            let id = plist["CFBundleIdentifier"] as? String ?? ""
            out.append((id, names, url))
        }

        for root in roots {
            guard let entries = try? fm.contentsOfDirectory(
                at: URL(fileURLWithPath: root), includingPropertiesForKeys: nil,
                options: [.skipsHiddenFiles]) else { continue }
            for entry in entries {
                if entry.pathExtension == "app" {
                    readBundle(entry)
                } else if let subs = try? fm.contentsOfDirectory(
                    at: entry, includingPropertiesForKeys: nil, options: [.skipsHiddenFiles]) {
                    for sub in subs where sub.pathExtension == "app" { readBundle(sub) }
                }
            }
        }
        installedCache = out
        return out
    }

    /// 解析用户/模型给的应用标识：bundle id、英文名、中文名都能认。
    private func resolveAppURL(_ key: String) -> URL? {
        if let app = findApp(key) { return app.bundleURL }
        if let url = NSWorkspace.shared.urlForApplication(withBundleIdentifier: key) {
            return url
        }
        let k = key.lowercased()
        let installed = installedApps()
        if let hit = installed.first(where: { rec in
            rec.names.contains { $0.lowercased() == k } || rec.id.lowercased() == k
        }) { return hit.url }
        if let hit = installed.first(where: { rec in
            rec.names.contains { n in
                let ln = n.lowercased()
                return ln.contains(k) || (k.count >= 2 && k.contains(ln))
            }
        }) { return hit.url }
        return nil
    }

    /// 找不到时给几个候选，避免模型连着瞎猜。
    private func appCandidates(_ key: String, limit: Int = 5) -> [String] {
        let chars = Set(key.lowercased())
        var scored: [(Int, String)] = []
        for rec in installedApps() {
            for name in rec.names {
                let overlap = name.lowercased().filter { chars.contains($0) }.count
                if overlap > 0 {
                    scored.append((overlap, "\(name)（\(rec.id)）"))
                    break
                }
            }
        }
        scored.sort { $0.0 > $1.0 }
        return Array(scored.prefix(limit).map { $0.1 })
    }

    private func appInfo(_ query: String) -> [[String: Any]] {
        let running = Set(NSWorkspace.shared.runningApplications.compactMap { $0.bundleIdentifier })
        let k = query.lowercased()
        var out: [[String: Any]] = []
        for rec in installedApps() {
            let hit = k.isEmpty
                || rec.id.lowercased().contains(k)
                || rec.names.contains { $0.lowercased().contains(k) }
                || (k.count >= 2 && rec.names.contains { k.contains($0.lowercased()) })
            guard hit else { continue }
            // 优先展示含中文的名字，模型和用户都更好认
            let display = rec.names.first {
                $0.unicodeScalars.contains { $0.value > 0x2E80 }
            } ?? rec.names.first ?? rec.id
            out.append([
                "id": rec.id,
                "name": display,
                "aliases": rec.names,
                "path": rec.url.path,
                "running": running.contains(rec.id),
            ])
            if out.count >= 20 { break }
        }
        return out
    }

    private func findApp(_ key: String) -> NSRunningApplication? {
        let apps = NSWorkspace.shared.runningApplications.filter { $0.activationPolicy == .regular }
        if let exact = apps.first(where: { $0.bundleIdentifier == key }) { return exact }
        if let byName = apps.first(where: { $0.localizedName == key }) { return byName }
        return apps.first(where: { ($0.bundleIdentifier ?? "").lowercased().contains(key.lowercased()) })
    }

    private func listApps() -> [[String: Any]] {
        NSWorkspace.shared.runningApplications
            .filter { $0.activationPolicy == .regular }
            .compactMap { app in
                guard let id = app.bundleIdentifier else { return nil }
                return [
                    "id": id,
                    "name": app.localizedName ?? id,
                    "windows": 0,
                    "active": app.isActive,
                ]
            }
    }

    private func appElement(_ key: String) throws -> (NSRunningApplication, AXUIElement) {
        guard let app = findApp(key) else {
            throw HelperError(code: "APP_NOT_SURFACE", message: "找不到应用 \(key)，可先 list_apps")
        }
        let el = AXUIElementCreateApplication(app.processIdentifier)
        // Electron / Chromium 系默认不建无障碍树，需要显式打开，
        // 否则 observe 只能看到一个空窗口。
        AXUIElementSetAttributeValue(el, "AXManualAccessibility" as CFString, kCFBooleanTrue)
        return (app, el)
    }

    private func focusedWindow(_ appEl: AXUIElement) throws -> AXUIElement {
        let windows = (copyAttr(appEl, kAXWindowsAttribute) as? [AXUIElement]) ?? []
        guard !windows.isEmpty else {
            throw HelperError(code: "APP_NOT_SURFACE",
                              message: "该应用在运行但没有窗口（可能在后台、菜单栏或还在启动）。可以 computer_launch 激活它后再 observe")
        }
        if let focused = windows.first(where: { (boolAttr($0, kAXFocusedAttribute) ?? false) }) {
            return focused
        }
        return windows[0]
    }

    // MARK: 观察

    private func observe(_ req: [String: Any]) throws -> [String: Any] {
        guard AXIsProcessTrusted() else {
            throw HelperError(code: "PERMISSION_AX",
                              message: "未获得辅助功能权限：系统设置 → 隐私与安全性 → 辅助功能，加入运行本程序的终端（或打包后的 App）")
        }
        var key = (req["app"] as? String) ?? ""
        if key.isEmpty {
            // 没指定应用时，观察当前前台应用，符合"看我现在在用的东西"的直觉
            key = NSWorkspace.shared.frontmostApplication?.bundleIdentifier ?? ""
        }
        guard !key.isEmpty else {
            throw HelperError(code: "INVALID_ARGUMENT", message: "observe 需要 app（或先激活一个应用）")
        }

        let (app, appEl) = try appElement(key)
        let win = try focusedWindow(appEl)
        windowFrame = frameOf(win) ?? .zero
        lastWindow = win

        let appID = app.bundleIdentifier ?? key
        if appID != currentApp {
            currentApp = appID
            indexByKey.removeAll()
            elementByIndex.removeAll()
            nextIndex = 1
        }

        seq += 1
        currentSeq = seq
        nodeCount = 0
        observeDeadline = Date().addingTimeInterval(1.5)   // 单次观察最多花 1.5 秒

        let tree = describe(win, depth: 0, parentKey: "", counters: SiblingCounters()) ?? [:]
        return ok([
            "seq": seq,
            "app": app.bundleIdentifier ?? key,
            "pid": Int(app.processIdentifier),
            "window": stringAttr(win, kAXTitleAttribute) ?? "",
            "window_frame": [
                "x": Double(windowFrame.origin.x), "y": Double(windowFrame.origin.y),
                "w": Double(windowFrame.width), "h": Double(windowFrame.height),
            ],
            "tree": tree,
        ])
    }

    // 批量读属性：一次 IPC 拿回 role/title/value/desc/enabled/focused/pos/size/children，
    // 比逐个 AXUIElementCopyAttributeValue 快 5-8 倍（Electron 类应用尤其明显）。
    private func bulkAttrs(_ el: AXUIElement) -> [String: Any] {
        let names: [String] = [
            kAXRoleAttribute, kAXTitleAttribute, kAXValueAttribute, kAXDescriptionAttribute,
            kAXEnabledAttribute, kAXFocusedAttribute, kAXPositionAttribute, kAXSizeAttribute,
            kAXChildrenAttribute,
        ]
        var raw: CFArray?
        let err = AXUIElementCopyMultipleAttributeValues(
            el, names as CFArray, AXCopyMultipleAttributeOptions(rawValue: 0), &raw)
        guard err == .success, let values = raw as? [Any], values.count == names.count else {
            return [:]
        }
        var out: [String: Any] = [:]
        for (i, name) in names.enumerated() {
            let v = values[i]
            if v is NSNull { continue }
            out[name] = v
        }
        return out
    }

    // 只有可能被操作的元素才去取 action 列表（那是另一次 IPC），其余跳过。
    private func roleNeedsActions(_ role: String) -> Bool {
        switch role {
        case "AXButton", "AXMenuItem", "AXMenuBarItem", "AXLink", "AXCheckBox",
             "AXRadioButton", "AXPopUpButton", "AXTextField", "AXTextArea",
             "AXTabGroup", "AXToolbar", "AXDisclosureTriangle", "AXSlider":
            return true
        default:
            return false
        }
    }

    /// 兄弟桶计数器：同一父节点下 role|label 的组合第几次出现，用来生成稳定 key。
    final class SiblingCounters {
        var map: [String: Int] = [:]
    }

    private func describe(_ el: AXUIElement, depth: Int, parentKey: String,
                          counters: SiblingCounters) -> [String: Any]? {
        if nodeCount >= kMaxNodes || depth > kMaxDepth { return nil }
        if Date() > observeDeadline { return nil }
        nodeCount += 1

        let attrs = bulkAttrs(el)
        let role = (attrs[kAXRoleAttribute] as? String) ?? "Unknown"
        let title = attrs[kAXTitleAttribute] as? String
        let value = attrs[kAXValueAttribute] as? String
        let desc = attrs[kAXDescriptionAttribute] as? String

        let label = title ?? desc ?? ""
        let bucket = "\(role)|\(label)"
        let ord = counters.map[bucket, default: 0]
        counters.map[bucket] = ord + 1

        let key = fnv("\(parentKey)/\(role)#\(ord):\(label)")
        let index: Int
        if let existing = indexByKey[key] {
            index = existing
        } else {
            index = nextIndex
            nextIndex += 1
            indexByKey[key] = index
        }
        elementByIndex[index] = el

        var node: [String: Any] = [
            "index": index,
            "role": role,
            "enabled": (attrs[kAXEnabledAttribute] as? Bool) ?? true,
            "focused": (attrs[kAXFocusedAttribute] as? Bool) ?? false,
        ]
        if roleNeedsActions(role) {
            node["actions"] = actionsOf(el)
        }
        if let t = trimmed(title) { node["title"] = t }
        if let v = trimmed(value) { node["value"] = v }
        if let d = trimmed(desc) { node["desc"] = d }
        if let pv = attrs[kAXPositionAttribute], let sv = attrs[kAXSizeAttribute] {
            var pt = CGPoint.zero
            var sz = CGSize.zero
            if AXValueGetValue(pv as! AXValue, .cgPoint, &pt),
               AXValueGetValue(sv as! AXValue, .cgSize, &sz) {
                node["frame"] = [
                    "x": Double(pt.x), "y": Double(pt.y),
                    "w": Double(sz.width), "h": Double(sz.height),
                ]
            }
        }

        let kids = (attrs[kAXChildrenAttribute] as? [AXUIElement]) ?? []
        if !kids.isEmpty {
            var out: [[String: Any]] = []
            let childCounters = SiblingCounters()
            for kid in kids {
                if let c = describe(kid, depth: depth + 1, parentKey: key, counters: childCounters) {
                    out.append(c)
                }
                if nodeCount >= kMaxNodes { break }
                if Date() > observeDeadline { break }
            }
            if !out.isEmpty { node["children"] = out }
        }
        return node
    }

    // MARK: 动作

    private func resolveTarget(_ req: [String: Any]) throws -> AXUIElement? {
        guard let idx = req["index"] as? Int else { return nil }
        guard let el = elementByIndex[idx] else {
            throw HelperError(code: "ELEMENT_NOT_FOUND",
                              message: "编号 \(idx) 还没出现过，请先 observe")
        }
        // 元素可能已经随界面销毁，做一次存活探测
        if copyAttr(el, kAXRoleAttribute) == nil {
            throw HelperError(code: "ELEMENT_NOT_FOUND",
                              message: "编号 \(idx) 对应的元素已消失，请重新 observe")
        }
        return el
    }

    private func click(_ req: [String: Any]) throws -> [String: Any] {
        guard AXIsProcessTrusted() else {
            throw HelperError(code: "PERMISSION_AX", message: "未获得辅助功能权限")
        }

        if let x = req["x"] as? Int, let y = req["y"] as? Int {
            guard windowFrame.width > 0 else {
                throw HelperError(code: "STALE_OBSERVATION", message: "还没有窗口几何信息，请先 observe")
            }
            let p = CGPoint(
                x: windowFrame.origin.x + CGFloat(x) / 1000.0 * windowFrame.width,
                y: windowFrame.origin.y + CGFloat(y) / 1000.0 * windowFrame.height)
            postClick(p, count: (req["click_count"] as? Int) ?? 1)
            return ok(["clicked": "point"])
        }

        guard let el = try resolveTarget(req) else {
            throw HelperError(code: "INVALID_ARGUMENT", message: "需要 index 或 (x,y)")
        }
        let acts = actionsOf(el)
        if acts.contains(kAXPressAction as String) {
            let err = AXUIElementPerformAction(el, kAXPressAction as CFString)
            if err == .success { return ok(["clicked": "axpress"]) }
        }
        if let f = frameOf(el) {
            postClick(CGPoint(x: f.midX, y: f.midY), count: (req["click_count"] as? Int) ?? 1)
            return ok(["clicked": "mouse"])
        }
        throw HelperError(code: "ELEMENT_NOT_ACTIONABLE", message: "该元素既不能 AXPress，也没有可点击区域")
    }

    private func typeText(_ req: [String: Any]) throws -> [String: Any] {
        guard AXIsProcessTrusted() else {
            throw HelperError(code: "PERMISSION_AX", message: "未获得辅助功能权限")
        }
        guard let text = req["text"] as? String, !text.isEmpty else {
            throw HelperError(code: "INVALID_ARGUMENT", message: "text 不能为空")
        }
        pasteText(text)
        return ok(["typed": text.count])
    }

    private func press(_ req: [String: Any]) throws -> [String: Any] {
        guard AXIsProcessTrusted() else {
            throw HelperError(code: "PERMISSION_AX", message: "未获得辅助功能权限")
        }
        guard let key = (req["key"] as? String)?.lowercased(), !key.isEmpty else {
            throw HelperError(code: "INVALID_ARGUMENT", message: "key 不能为空")
        }
        if let code = keyCodes[key] {
            postKey(keyCode: code)
            return ok(["pressed": key])
        }
        if key.count == 1, let scalar = key.unicodeScalars.first, scalar.isASCII {
            let code = CGKeyCode(scalar.value) // 仅对简单字符有效
            postKey(keyCode: code)
            return ok(["pressed": key])
        }
        throw HelperError(code: "UNSUPPORTED_CAPABILITY", message: "不支持的按键 \(key)")
    }

    private func scroll(_ req: [String: Any]) throws -> [String: Any] {
        guard AXIsProcessTrusted() else {
            throw HelperError(code: "PERMISSION_AX", message: "未获得辅助功能权限")
        }
        if let el = try resolveTarget(req), let f = frameOf(el) {
            CGWarpMouseCursorPosition(CGPoint(x: f.midX, y: f.midY))
        }
        let direction = (req["direction"] as? String) ?? "down"
        let distance = (req["distance"] as? Int) ?? 1
        var dy: Int32 = direction == "up" ? Int32(3 * distance) : Int32(-3 * distance)
        var dx: Int32 = 0
        if direction == "left" { dx = Int32(3 * distance); dy = 0 }
        if direction == "right" { dx = Int32(-3 * distance); dy = 0 }

        let src = CGEventSource(stateID: .hidSystemState)
        if let e = CGEvent(scrollWheelEvent2Source: src, units: .line,
                           wheelCount: dx == 0 ? 1 : 2, wheel1: dy, wheel2: dx, wheel3: 0) {
            e.post(tap: .cghidEventTap)
        }
        return ok(["scrolled": direction])
    }

    private func launch(_ req: [String: Any]) throws -> [String: Any] {
        guard let key = req["app"] as? String, !key.isEmpty else {
            throw HelperError(code: "INVALID_ARGUMENT", message: "app 不能为空")
        }

        var reused = true
        if findApp(key) == nil {
            reused = false
            guard let url = resolveAppURL(key) else {
                let tips = appCandidates(key)
                let hint = tips.isEmpty ? "" : "；你是不是想找：" + tips.joined(separator: "、")
                throw HelperError(code: "APP_NOT_SURFACE",
                                  message: "找不到应用 \(key)。可以先用 computer_list_apps 看运行中的应用，或用 computer_find_app 搜已安装的应用\(hint)")
            }
            let cfg = NSWorkspace.OpenConfiguration()
            NSWorkspace.shared.openApplication(at: url, configuration: cfg) { _, _ in }
        }

        // 等它真的可操作：既要在运行列表里，也要已经有窗口。
        // 有些客户端（音乐/IM）冷启动要 5-10 秒，窗口才出来。
        let deadline = Date().addingTimeInterval(10.0)
        var sawRunning = false
        while Date() < deadline {
            if let app = findApp(key) {
                sawRunning = true
                app.activate()
                let appEl = AXUIElementCreateApplication(app.processIdentifier)
                let wins = (copyAttr(appEl, kAXWindowsAttribute) as? [AXUIElement]) ?? []
                if !wins.isEmpty {
                    return ok([
                        "launched": app.bundleIdentifier ?? key,
                        "name": app.localizedName ?? key,
                        "reused": reused,
                        "windows": wins.count,
                    ])
                }
            }
            Thread.sleep(forTimeInterval: 0.15)
        }

        // 进程起来了但还没窗口：这算"启动成功"，不要报错——
        // 报错会让模型以为失败并重试，最后得出"没装"的错误结论。
        if sawRunning {
            return ok([
                "launched": key,
                "name": findApp(key)?.localizedName ?? key,
                "reused": reused,
                "windows": 0,
                "note": "应用已启动，但暂时还没有窗口（可能在加载或登录页），稍等再 observe",
            ])
        }
        throw HelperError(code: "APP_NOT_SURFACE",
                          message: "已请求启动 \(key)，但 10 秒内进程没有起来，确认一下是否安装")
    }

    private func screenshot(_ req: [String: Any]) throws -> [String: Any] {
        guard CGPreflightScreenCaptureAccess() else {
            throw HelperError(code: "PERMISSION_SCREEN",
                              message: "未获得屏幕录制权限：系统设置 → 隐私与安全性 → 屏幕录制")
        }
        let path = (req["path"] as? String) ?? NSTemporaryDirectory() + "axhelper-shot.png"
        let p = Process()
        p.executableURL = URL(fileURLWithPath: "/usr/sbin/screencapture")

        // 优先只截当前窗口：既能少传数据，也避免泄露桌面上其它内容
        if let win = lastWindow, let wid = windowID(of: win) {
            p.arguments = ["-x", "-o", "-l\(wid)", "-t", "png", path]
        } else {
            p.arguments = ["-x", "-t", "png", path]
        }
        try p.run()
        p.waitUntilExit()
        guard p.terminationStatus == 0 else {
            throw HelperError(code: "INTERNAL", message: "screencapture 失败")
        }
        return ok(["path": path, "window_only": lastWindow != nil])
    }

    private func ok(_ result: [String: Any]) -> [String: Any] {
        ["ok": true, "result": result]
    }
}

// MARK: - 主循环

let helper = Helper()
while let line = readLine(strippingNewline: true) {
    let trimmedLine = line.trimmingCharacters(in: .whitespacesAndNewlines)
    if trimmedLine.isEmpty { continue }
    guard let data = trimmedLine.data(using: .utf8),
          let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any] else {
        print("{\"ok\":false,\"code\":\"BAD_JSON\",\"message\":\"输入不是 JSON\"}")
        fflush(stdout)
        continue
    }
    let resp = helper.handle(obj)
    if let out = try? JSONSerialization.data(withJSONObject: resp, options: []),
       let s = String(data: out, encoding: .utf8) {
        print(s)
        fflush(stdout)
    }
}
