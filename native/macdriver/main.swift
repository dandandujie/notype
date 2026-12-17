import Foundation
import AppKit
import ApplicationServices
import CoreGraphics
import AVFoundation
import CryptoKit
import ScreenCaptureKit
import Vision

// Persistent JSONL macOS native driver daemon for NoType.
// Compiled with: swiftc -O native/macdriver/main.swift -o bin/notype-macdriver \
//   -framework AppKit -framework ApplicationServices -framework CoreGraphics -framework AVFoundation -framework ScreenCaptureKit

struct RPCRequest: Decodable {
    let id: Int64
    let method: String
    let params: [String: AnyCodable]?
}

struct AnyCodable: Decodable {
    let value: Any
    init(from decoder: Decoder) throws {
        let c = try decoder.singleValueContainer()
        if let v = try? c.decode(Int.self) { value = v }
        else if let v = try? c.decode(Double.self) { value = v }
        else if let v = try? c.decode(Bool.self) { value = v }
        else if let v = try? c.decode(String.self) { value = v }
        else { value = "" }
    }
    var intVal: Int? { value as? Int ?? (value as? Double).map { Int($0) } }
    var doubleVal: Double? { value as? Double ?? (value as? Int).map { Double($0) } }
    var stringVal: String? { value as? String }
}

// Keep retained map of AXUIElements from the latest snapshot for instant Background execution.
var axSnapshot: [String: AXUIElement] = [:]

func writeJSON(_ obj: [String: Any]) {
    if let data = try? JSONSerialization.data(withJSONObject: obj, options: []),
       let line = String(data: data, encoding: .utf8) {
        print(line)
        fflush(stdout)
    }
}

func replyOK(id: Int64, result: Any) {
    writeJSON(["id": id, "result": result])
}

func replyErr(id: Int64, message: String) {
    writeJSON(["id": id, "error": message])
}

// MARK: - Permissions

func handlePermissions() -> [String: Any] {
    let screenOK = CGPreflightScreenCaptureAccess()
    let axOK = AXIsProcessTrusted()
    let micStatus = AVCaptureDevice.authorizationStatus(for: .audio)
    return [
        "screenRecording": screenOK,
        "accessibility": axOK,
        "microphone": micStatus == .authorized
    ]
}

// MARK: - Frontmost App

func handleFrontmost() -> [String: Any] {
    guard let app = NSWorkspace.shared.frontmostApplication else {
        return ["name": "Unknown", "bundleId": "", "pid": 0]
    }
    return [
        "name": app.localizedName ?? "Unknown",
        "bundleId": app.bundleIdentifier ?? "",
        "pid": Int(app.processIdentifier)
    ]
}

// MARK: - Screen Capture via ScreenCaptureKit (downscaled JPEG + SHA256 change gating)

func captureMainDisplayImage(maxDim: Int) throws -> (CGImage, CGRect) {
    let displayID = CGMainDisplayID()
    let logicalBounds = CGDisplayBounds(displayID)
    let sem = DispatchSemaphore(value: 0)
    var capturedImage: CGImage?
    var capturedErr: Error?

    Task {
        do {
            let content = try await SCShareableContent.excludingDesktopWindows(false, onScreenWindowsOnly: true)
            guard let display = content.displays.first(where: { $0.displayID == displayID }) ?? content.displays.first else {
                throw NSError(domain: "NoType", code: 1, userInfo: [NSLocalizedDescriptionKey: "No active display found"])
            }
            let filter = SCContentFilter(display: display, excludingWindows: [])
            let cfg = SCStreamConfiguration()
            let origW = Int(display.width)
            let origH = Int(display.height)
            let maxSide = max(origW, origH)
            if maxDim > 0 && maxSide > maxDim {
                let ratio = Double(maxDim) / Double(maxSide)
                cfg.width = max(1, Int(Double(origW) * ratio))
                cfg.height = max(1, Int(Double(origH) * ratio))
            } else {
                cfg.width = origW
                cfg.height = origH
            }
            cfg.showsCursor = false
            capturedImage = try await SCScreenshotManager.captureImage(contentFilter: filter, configuration: cfg)
        } catch {
            capturedErr = error
        }
        sem.signal()
    }

    _ = sem.wait(timeout: .now() + .seconds(5))
    if let err = capturedErr {
        throw err
    }
    guard let img = capturedImage else {
        throw NSError(domain: "NoType", code: 1, userInfo: [NSLocalizedDescriptionKey: "ScreenCaptureKit timed out — check Screen Recording permission"])
    }
    return (img, logicalBounds)
}

func encodeFrameDict(cgImage: CGImage, logicalBounds: CGRect, quality: Double = 0.72) throws -> [String: Any] {
    let targetW = cgImage.width
    let targetH = cgImage.height
    let scaleFactor = Double(targetW) / max(Double(logicalBounds.width), 1.0)
    let rep = NSBitmapImageRep(cgImage: cgImage)
    guard let jpegData = rep.representation(using: .jpeg, properties: [.compressionFactor: quality]) else {
        throw NSError(domain: "NoType", code: 2, userInfo: [NSLocalizedDescriptionKey: "JPEG encode failed"])
    }
    let digest = SHA256.hash(data: jpegData).map { String(format: "%02x", $0) }.joined()
    return [
        "width": Int(logicalBounds.width),
        "height": Int(logicalBounds.height),
        "imageWidth": targetW,
        "imageHeight": targetH,
        "scale": scaleFactor,
        "hash": digest,
        "jpegBase64": jpegData.base64EncodedString(),
        "capturedMs": Int64(Date().timeIntervalSince1970 * 1000)
    ]
}

func handleCapture(maxDim: Int) throws -> [String: Any] {
    let (cgImage, logicalBounds) = try captureMainDisplayImage(maxDim: maxDim)
    return try encodeFrameDict(cgImage: cgImage, logicalBounds: logicalBounds)
}

// MultiDisplayComposition parity: capture primary display full-res + secondary displays as compact thumbnails.
func handleCaptureDisplays(primaryMaxDim: Int, secondaryMaxDim: Int) throws -> [String: Any] {
    let mainID = CGMainDisplayID()
    let sem = DispatchSemaphore(value: 0)
    var results: [[String: Any]] = []
    var capturedErr: Error?

    Task {
        do {
            let content = try await SCShareableContent.excludingDesktopWindows(false, onScreenWindowsOnly: true)
            for (idx, display) in content.displays.prefix(4).enumerated() {
                let isPrimary = (display.displayID == mainID)
                let dim = isPrimary ? primaryMaxDim : secondaryMaxDim
                let filter = SCContentFilter(display: display, excludingWindows: [])
                let cfg = SCStreamConfiguration()
                let origW = Int(display.width)
                let origH = Int(display.height)
                let maxSide = max(origW, origH)
                if dim > 0 && maxSide > dim {
                    let ratio = Double(dim) / Double(maxSide)
                    cfg.width = max(1, Int(Double(origW) * ratio))
                    cfg.height = max(1, Int(Double(origH) * ratio))
                } else {
                    cfg.width = origW
                    cfg.height = origH
                }
                cfg.showsCursor = false
                if let img = try? await SCScreenshotManager.captureImage(contentFilter: filter, configuration: cfg) {
                    let bounds = CGDisplayBounds(display.displayID)
                    let frameDict = try encodeFrameDict(cgImage: img, logicalBounds: bounds, quality: isPrimary ? 0.72 : 0.62)
                    results.append([
                        "displayId": String(display.displayID),
                        "name": isPrimary ? "Primary Display" : "Display \(idx + 1)",
                        "primary": isPrimary,
                        "originX": Int(bounds.origin.x),
                        "originY": Int(bounds.origin.y),
                        "frame": frameDict
                    ])
                }
            }
        } catch {
            capturedErr = error
        }
        sem.signal()
    }
    _ = sem.wait(timeout: .now() + .seconds(6))
    if let err = capturedErr {
        throw err
    }
    return ["displays": results]
}

// MARK: - Apple Vision OCR Screen Scanner (ported from tiptour-macos NativeElementDetector)

func handleOCRScan(maxElements: Int) throws -> [String: Any] {
    let (cgImage, logicalBounds) = try captureMainDisplayImage(maxDim: 1600)
    let request = VNRecognizeTextRequest()
    request.recognitionLevel = .fast
    request.usesLanguageCorrection = false
    request.recognitionLanguages = ["zh-Hans", "en-US"]

    let handler = VNImageRequestHandler(cgImage: cgImage, options: [:])
    try handler.perform([request])

    guard let observations = request.results else {
        return ["elements": []]
    }

    var elements: [[String: Any]] = []
    let sw = Double(logicalBounds.width)
    let sh = Double(logicalBounds.height)

    for (idx, obs) in observations.prefix(maxElements).enumerated() {
        guard let candidate = obs.topCandidates(1).first else { continue }
        let text = candidate.string.trimmingCharacters(in: .whitespacesAndNewlines)
        if text.isEmpty { continue }
        // Vision boundingBox uses bottom-left normalized origin; convert to top-left logical points.
        let bb = obs.boundingBox
        let x = Double(bb.origin.x) * sw
        let y = Double(1.0 - bb.origin.y - bb.size.height) * sh
        let w = Double(bb.size.width) * sw
        let h = Double(bb.size.height) * sh
        elements.append([
            "id": "ocr_\(idx + 1)",
            "source": "ocr",
            "role": "OCRText",
            "title": String(text.prefix(120)),
            "label": "",
            "secure": false,
            "enabled": true,
            "bounds": ["x": x, "y": y, "w": max(w, 4), "h": max(h, 4)]
        ])
    }
    return ["elements": elements]
}

// MARK: - Accessibility Tree Inspection (with password redaction)

func axAttr(_ el: AXUIElement, _ attr: String) -> AnyObject? {
    var val: AnyObject?
    let err = AXUIElementCopyAttributeValue(el, attr as CFString, &val)
    return err == .success ? val : nil
}

func axBounds(_ el: AXUIElement) -> (Double, Double, Double, Double)? {
    var posVal: AnyObject?
    var sizeVal: AnyObject?
    guard AXUIElementCopyAttributeValue(el, kAXPositionAttribute as CFString, &posVal) == .success,
          AXUIElementCopyAttributeValue(el, kAXSizeAttribute as CFString, &sizeVal) == .success else {
        return nil
    }
    var pt = CGPoint.zero
    var sz = CGSize.zero
    AXValueGetValue(posVal as! AXValue, .cgPoint, &pt)
    AXValueGetValue(sizeVal as! AXValue, .cgSize, &sz)
    if sz.width < 2 || sz.height < 2 { return nil }
    return (Double(pt.x), Double(pt.y), Double(sz.width), Double(sz.height))
}

let interactiveRoles: Set<String> = [
    "AXButton", "AXTextField", "AXTextArea", "AXSecureTextField",
    "AXCheckBox", "AXRadioButton", "AXPopUpButton", "AXMenuButton",
    "AXMenuItem", "AXLink", "AXTab", "AXComboBox", "AXSlider", "AXSearchField"
]

func handleAXTree(pid: Int32, maxElements: Int) -> [String: Any] {
    axSnapshot.removeAll()
    let targetPID: pid_t = pid > 0 ? pid : (NSWorkspace.shared.frontmostApplication?.processIdentifier ?? 0)
    guard targetPID > 0 else {
        return ["elements": []]
    }
    let appEl = AXUIElementCreateApplication(targetPID)
    // Skydive AXEnablementAssertion parity: wake Electron/Chromium/VS Code accessibility trees.
    _ = AXUIElementSetAttributeValue(appEl, "AXManualAccessibility" as CFString, kCFBooleanTrue)
    _ = AXUIElementSetAttributeValue(appEl, "AXEnhancedUserInterface" as CFString, kCFBooleanTrue)
    var results: [[String: Any]] = []
    var queue: [(AXUIElement, Int)] = [(appEl, 0)]
    var idx = 0

    while !queue.isEmpty && results.count < maxElements {
        let (el, depth) = queue.removeFirst()
        if depth > 7 { continue }

        let role = (axAttr(el, kAXRoleAttribute) as? String) ?? ""
        if interactiveRoles.contains(role), let b = axBounds(el) {
            idx += 1
            let elID = "el_\(idx)"
            axSnapshot[elID] = el

            let isSecure = (role == "AXSecureTextField")
            let title = (axAttr(el, kAXTitleAttribute) as? String) ?? ""
            let label = (axAttr(el, kAXDescriptionAttribute) as? String) ?? ""
            let rawVal = isSecure ? "" : ((axAttr(el, kAXValueAttribute) as? String) ?? "")
            let enabled = (axAttr(el, kAXEnabledAttribute) as? Bool) ?? true

            var actionNamesRef: CFArray?
            var actions: [String] = []
            if AXUIElementCopyActionNames(el, &actionNamesRef) == .success,
               let arr = actionNamesRef as? [String] {
                actions = arr
            }

            results.append([
                "id": elID,
                "role": role,
                "title": String(title.prefix(80)),
                "label": String(label.prefix(80)),
                "value": String(rawVal.prefix(80)),
                "secure": isSecure,
                "enabled": enabled,
                "bounds": ["x": b.0, "y": b.1, "w": b.2, "h": b.3],
                "actions": actions
            ])
        }

        if let children = axAttr(el, kAXChildrenAttribute) as? [AXUIElement] {
            for child in children.prefix(40) {
                queue.append((child, depth + 1))
            }
        }
    }
    return ["elements": results]
}

// MARK: - Background AX Execution (no cursor movement!)

func handleAXAction(elementID: String, action: String, value: String) throws {
    guard let el = axSnapshot[elementID] else {
        throw NSError(domain: "NoType", code: 3, userInfo: [NSLocalizedDescriptionKey: "AX element \(elementID) not found in current snapshot"])
    }
    if action == "AXSetValue" {
        let err = AXUIElementSetAttributeValue(el, kAXValueAttribute as CFString, value as CFTypeRef)
        if err != .success {
            throw NSError(domain: "NoType", code: 4, userInfo: [NSLocalizedDescriptionKey: "AXSetValue failed with code \(err.rawValue)"])
        }
        return
    }
    let act = action.isEmpty ? kAXPressAction : action
    let err = AXUIElementPerformAction(el, act as CFString)
    if err != .success {
        throw NSError(domain: "NoType", code: 5, userInfo: [NSLocalizedDescriptionKey: "AXPerformAction(\(act)) failed with code \(err.rawValue)"])
    }
}

// MARK: - Drive Mode CGEvent Injection (tagged with OUR_TAG like freefall/act/quartz.py)

let ourEventTag: Int64 = 0x4E545950 // "NTYP" — lets listen-only monitors ignore our synthetic events

func handleClick(x: Double, y: Double, button: String, clicks: Int) {
    let pt = CGPoint(x: x, y: y)
    let isRight = (button == "right")
    let mouseBtn: CGMouseButton = isRight ? .right : .left
    let downType: CGEventType = isRight ? .rightMouseDown : .leftMouseDown
    let upType: CGEventType = isRight ? .rightMouseUp : .leftMouseUp

    for i in 1...max(1, clicks) {
        if let down = CGEvent(mouseEventSource: nil, mouseType: downType, mouseCursorPosition: pt, mouseButton: mouseBtn),
           let up = CGEvent(mouseEventSource: nil, mouseType: upType, mouseCursorPosition: pt, mouseButton: mouseBtn) {
            down.setIntegerValueField(.eventSourceUserData, value: ourEventTag)
            up.setIntegerValueField(.eventSourceUserData, value: ourEventTag)
            down.setIntegerValueField(.mouseEventClickState, value: Int64(i))
            up.setIntegerValueField(.mouseEventClickState, value: Int64(i))
            down.post(tap: .cghidEventTap)
            up.post(tap: .cghidEventTap)
        }
    }
}

func handleScroll(dx: Int, dy: Int) {
    if let ev = CGEvent(scrollWheelEvent2Source: nil, units: .pixel, wheelCount: 2, wheel1: Int32(dy), wheel2: Int32(dx), wheel3: 0) {
        ev.setIntegerValueField(.eventSourceUserData, value: ourEventTag)
        ev.post(tap: .cghidEventTap)
    }
}

func handleTypeText(_ text: String) {
    let utf16 = Array(text.utf16)
    if let down = CGEvent(keyboardEventSource: nil, virtualKey: 0, keyDown: true),
       let up = CGEvent(keyboardEventSource: nil, virtualKey: 0, keyDown: false) {
        down.setIntegerValueField(.eventSourceUserData, value: ourEventTag)
        up.setIntegerValueField(.eventSourceUserData, value: ourEventTag)
        down.keyboardSetUnicodeString(stringLength: utf16.count, unicodeString: utf16)
        up.keyboardSetUnicodeString(stringLength: utf16.count, unicodeString: utf16)
        down.post(tap: .cghidEventTap)
        up.post(tap: .cghidEventTap)
    }
}

let keyCodes: [String: CGKeyCode] = [
    "a": 0, "s": 1, "d": 2, "f": 3, "h": 4, "g": 5, "z": 6, "x": 7, "c": 8, "v": 9,
    "b": 11, "q": 12, "w": 13, "e": 14, "r": 15, "y": 16, "t": 17, "1": 18, "2": 19,
    "3": 20, "4": 21, "6": 22, "5": 23, "=": 24, "9": 25, "7": 26, "-": 27, "8": 28,
    "0": 29, "]": 30, "o": 31, "u": 32, "[": 33, "i": 34, "p": 35, "return": 36,
    "enter": 36, "l": 37, "j": 38, "k": 40, "n": 45, "m": 46, "tab": 48, "space": 49,
    "delete": 51, "backspace": 51, "escape": 53, "esc": 53,
    "left": 123, "right": 124, "down": 125, "up": 126
]

func handlePressKey(_ combo: String) throws {
    let parts = combo.lowercased().split(separator: "+").map(String.init)
    var flags: CGEventFlags = []
    var keyStr = ""
    for p in parts {
        switch p {
        case "cmd", "command", "meta": flags.insert(.maskCommand)
        case "ctrl", "control": flags.insert(.maskControl)
        case "alt", "opt", "option": flags.insert(.maskAlternate)
        case "shift": flags.insert(.maskShift)
        default: keyStr = p
        }
    }
    guard let code = keyCodes[keyStr] else {
        throw NSError(domain: "NoType", code: 6, userInfo: [NSLocalizedDescriptionKey: "Unsupported key: \(keyStr)"])
    }
    if let down = CGEvent(keyboardEventSource: nil, virtualKey: code, keyDown: true),
       let up = CGEvent(keyboardEventSource: nil, virtualKey: code, keyDown: false) {
        down.setIntegerValueField(.eventSourceUserData, value: ourEventTag)
        up.setIntegerValueField(.eventSourceUserData, value: ourEventTag)
        down.flags = flags
        up.flags = flags
        down.post(tap: .cghidEventTap)
        up.post(tap: .cghidEventTap)
    }
}

func handleOpenApp(_ name: String) throws {
    let proc = Process()
    proc.executableURL = URL(fileURLWithPath: "/usr/bin/open")
    proc.arguments = ["-a", name]
    try proc.run()
    proc.waitUntilExit()
    if proc.terminationStatus != 0 {
        throw NSError(domain: "NoType", code: 7, userInfo: [NSLocalizedDescriptionKey: "Failed to open app: \(name)"])
    }
}

// Shared Control parity: release all modifier keys and mouse buttons on preemption/abort.
func handleReleaseModifiers() {
    let modKeyCodes: [CGKeyCode] = [55, 54, 56, 60, 58, 61, 59, 62] // L/R Cmd, Shift, Option, Control
    for code in modKeyCodes {
        if let up = CGEvent(keyboardEventSource: nil, virtualKey: code, keyDown: false) {
            up.setIntegerValueField(.eventSourceUserData, value: ourEventTag)
            up.flags = []
            up.post(tap: .cghidEventTap)
        }
    }
    let curPos = CGEvent(source: nil)?.location ?? .zero
    if let leftUp = CGEvent(mouseEventSource: nil, mouseType: .leftMouseUp, mouseCursorPosition: curPos, mouseButton: .left) {
        leftUp.setIntegerValueField(.eventSourceUserData, value: ourEventTag)
        leftUp.post(tap: .cghidEventTap)
    }
    if let rightUp = CGEvent(mouseEventSource: nil, mouseType: .rightMouseUp, mouseCursorPosition: curPos, mouseButton: .right) {
        rightUp.setIntegerValueField(.eventSourceUserData, value: ourEventTag)
        rightUp.post(tap: .cghidEventTap)
    }
}

// MARK: - Main JSONL Event Loop

while let line = readLine() {
    guard let data = line.data(using: .utf8),
          let req = try? JSONDecoder().decode(RPCRequest.self, from: data) else {
        continue
    }
    let p = req.params ?? [:]
    do {
        switch req.method {
        case "permissions":
            replyOK(id: req.id, result: handlePermissions())
        case "frontmost":
            replyOK(id: req.id, result: handleFrontmost())
        case "capture":
            let maxDim = p["maxDim"]?.intVal ?? 1280
            replyOK(id: req.id, result: try handleCapture(maxDim: maxDim))
        case "capture_displays":
            let priDim = p["primaryMaxDim"]?.intVal ?? 1280
            let secDim = p["secondaryMaxDim"]?.intVal ?? 420
            replyOK(id: req.id, result: try handleCaptureDisplays(primaryMaxDim: priDim, secondaryMaxDim: secDim))
        case "ax_tree":
            let pid = Int32(p["pid"]?.intVal ?? 0)
            let maxEl = p["maxElements"]?.intVal ?? 80
            replyOK(id: req.id, result: handleAXTree(pid: pid, maxElements: maxEl))
        case "ocr_scan":
            let maxEl = p["maxElements"]?.intVal ?? 80
            replyOK(id: req.id, result: try handleOCRScan(maxElements: maxEl))
        case "ax_action":
            let elID = p["elementId"]?.stringVal ?? ""
            let act = p["action"]?.stringVal ?? "AXPress"
            let val = p["value"]?.stringVal ?? ""
            try handleAXAction(elementID: elID, action: act, value: val)
            replyOK(id: req.id, result: ["ok": true])
        case "click":
            handleClick(
                x: p["x"]?.doubleVal ?? 0,
                y: p["y"]?.doubleVal ?? 0,
                button: p["button"]?.stringVal ?? "left",
                clicks: p["clicks"]?.intVal ?? 1
            )
            replyOK(id: req.id, result: ["ok": true])
        case "scroll":
            handleScroll(dx: p["dx"]?.intVal ?? 0, dy: p["dy"]?.intVal ?? 0)
            replyOK(id: req.id, result: ["ok": true])
        case "type":
            handleTypeText(p["text"]?.stringVal ?? "")
            replyOK(id: req.id, result: ["ok": true])
        case "press":
            try handlePressKey(p["combo"]?.stringVal ?? "")
            replyOK(id: req.id, result: ["ok": true])
        case "open_app":
            try handleOpenApp(p["name"]?.stringVal ?? "")
            replyOK(id: req.id, result: ["ok": true])
        case "release_modifiers":
            handleReleaseModifiers()
            replyOK(id: req.id, result: ["ok": true])
        default:
            replyErr(id: req.id, message: "Unknown method: \(req.method)")
        }
    } catch {
        replyErr(id: req.id, message: error.localizedDescription)
    }
}
