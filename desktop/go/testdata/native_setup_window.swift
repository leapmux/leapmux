import AppKit
import ApplicationServices
import CoreGraphics
import Darwin
import Foundation

func fail(_ message: String) -> Never {
    FileHandle.standardError.write(Data((message + "\n").utf8))
    exit(1)
}
func processStartTime(_ pid: Int32) -> Int64? {
    var selectors: [Int32] = [CTL_KERN, KERN_PROC, KERN_PROC_PID, pid]
    var info = kinfo_proc()
    var size = MemoryLayout<kinfo_proc>.stride
    let result = selectors.withUnsafeMutableBufferPointer { selectors in
        sysctl(selectors.baseAddress, u_int(selectors.count), &info, &size, nil, 0)
    }
    guard result == 0, size == MemoryLayout<kinfo_proc>.stride, info.kp_proc.p_pid == pid else { return nil }
    let started = info.kp_proc.p_starttime
    return Int64(started.tv_sec) * 1000 + Int64(started.tv_usec) / 1000
}

let args = CommandLine.arguments
if args.count == 3 && args[1] == "launch" {
    let bundle = URL(fileURLWithPath: args[2], isDirectory: true).resolvingSymlinksInPath()
    let configuration = NSWorkspace.OpenConfiguration()
    configuration.createsNewApplicationInstance = true
    var launched: NSRunningApplication?
    var launchError: Error?
    NSWorkspace.shared.openApplication(at: bundle, configuration: configuration) { app, error in
        DispatchQueue.main.async {
            launched = app
            launchError = error
        }
    }
    let deadline = Date().addingTimeInterval(45)
    while launched == nil && launchError == nil && Date() < deadline {
        RunLoop.current.run(until: Date().addingTimeInterval(0.1))
    }
    guard let app = launched, app.bundleURL?.resolvingSymlinksInPath().path == bundle.path else {
        fail("LaunchServices did not open the requested package.")
    }
    guard let started = processStartTime(app.processIdentifier) else {
        _ = app.terminate()
        fail("LaunchServices opened the package without a verifiable process identity.")
    }
    do {
        let record = try JSONSerialization.data(withJSONObject: [
            "pid": app.processIdentifier, "startTime": started, "bundle": bundle.path,
        ])
        try FileHandle.standardOutput.write(contentsOf: record + Data([10]))
    } catch {
        _ = app.terminate()
        fail("Could not report the launched package identity.")
    }
    exit(0)
}

guard args.count == 8, args[1] == "drive", let pid = Int32(args[2]), pid > 0,
      let started = Int64(args[3]), processStartTime(pid) == started else {
    fail("The packaged window driver requires the live app process identity.")
}
let checkout = args[4]
let skill = args[5]
let hub = args[6]
struct PackagedSkillChoice: Decodable {
    let label: String
    let selected: Bool
}
guard let choiceBytes = try? Data(contentsOf: URL(fileURLWithPath: args[7])),
      let choices = try? JSONDecoder().decode([PackagedSkillChoice].self, from: choiceBytes),
      !choices.isEmpty else {
    fail("The packaged window driver needs the reviewed skill choices.")
}
let bundle = URL(fileURLWithPath: checkout).appendingPathComponent("LeapMux Desktop.app").resolvingSymlinksInPath()
guard let app = NSRunningApplication(processIdentifier: pid),
      app.bundleURL?.resolvingSymlinksInPath().path == bundle.path else {
    fail("The identified macOS process does not belong to the requested package.")
}
let deadline = Date().addingTimeInterval(60)
var observed = false
while Date() < deadline && !app.isTerminated {
    // Reading the owning PID and layer requires no screen recording or accessibility grant.
    let windows = CGWindowListCopyWindowInfo([.optionOnScreenOnly, .excludeDesktopElements], kCGNullWindowID) as? [[String: Any]] ?? []
    observed = windows.contains { window in
        (window[kCGWindowOwnerPID as String] as? Int32) == app.processIdentifier &&
        (window[kCGWindowLayer as String] as? Int) == 0
    }
    if observed { break }
    RunLoop.current.run(until: Date().addingTimeInterval(0.1))
}
guard observed else {
    guard !app.isTerminated, processStartTime(pid) == started else {
        fail("The packaged application exited before displaying its window.")
    }
    let session = CGSessionCopyCurrentDictionary() as? [String: Any]
    if (session?[kCGSessionOnConsoleKey as String] as? Bool) == true {
        fail("The packaged application did not display an on-screen window in the console session.")
    }
    print("PACKAGED_GUI_UNEXECUTED The owned package has no on-screen window in this session.")
    exit(0)
}
print("LaunchServices displayed the packaged Desktop window for PID \(app.processIdentifier).")
if !AXIsProcessTrusted() {
    print("PACKAGED_GUI_UNEXECUTED The hosted session does not grant Accessibility control.")
} else {
    let root = AXUIElementCreateApplication(app.processIdentifier)
    _ = AXUIElementSetMessagingTimeout(root, 2)
    func attribute(_ item: AXUIElement, _ key: String) -> CFTypeRef? {
        var value: CFTypeRef?
        return AXUIElementCopyAttributeValue(item, key as CFString, &value) == .success ? value : nil
    }
    func matches(_ item: AXUIElement, _ label: String, _ role: String?, _ prefix: Bool) -> Bool {
        if let role, (attribute(item, kAXRoleAttribute) as? String) != role { return false }
        return [kAXTitleAttribute, kAXDescriptionAttribute, kAXValueAttribute, kAXPlaceholderValueAttribute].contains {
            guard let value = attribute(item, $0) as? String else { return false }
            return prefix ? value.hasPrefix(label) : value == label
        }
    }
    func findMatching(_ item: AXUIElement, _ predicate: (AXUIElement) -> Bool) -> AXUIElement? {
        var remaining = [item]
        var visited = Set<AXUIElement>()
        while let next = remaining.popLast(), visited.count < 20_000 {
            guard visited.insert(next).inserted else { continue }
            if predicate(next) { return next }
            if let children = attribute(next, kAXChildrenAttribute) as? [AXUIElement] {
                remaining.append(contentsOf: children)
            }
        }
        return nil
    }
    func find(_ item: AXUIElement, label: String, role: String?, prefix: Bool = false) -> AXUIElement? {
        return findMatching(item) { matches($0, label, role, prefix) }
    }
    func windowControls() -> String {
        var remaining = (attribute(root, kAXWindowsAttribute) as? [AXUIElement]) ?? []
        var visited = Set<AXUIElement>()
        var labels = [String]()
        while let next = remaining.popLast(), visited.count < 2000, labels.count < 50 {
            guard visited.insert(next).inserted else { continue }
            if let role = attribute(next, kAXRoleAttribute) as? String,
               [kAXWindowRole, kAXButtonRole, kAXCheckBoxRole, kAXRadioButtonRole, kAXTextFieldRole, "AXWebArea"].contains(role) {
                let label = (attribute(next, kAXTitleAttribute) as? String)
                    ?? (attribute(next, kAXDescriptionAttribute) as? String) ?? ""
                labels.append("\(role) \(label.prefix(100))")
            }
            if let children = attribute(next, kAXChildrenAttribute) as? [AXUIElement] {
                remaining.append(contentsOf: children)
            }
        }
        return labels.joined(separator: ", ")
    }
    func awaitControl(_ label: String, _ lookup: () -> AXUIElement?) -> AXUIElement {
        let until = Date().addingTimeInterval(40)
        while Date() < until && !app.isTerminated {
            if let item = lookup() { return item }
            RunLoop.current.run(until: Date().addingTimeInterval(0.15))
        }
        fail("The packaged window did not show \(label). Available controls: \(windowControls())")
    }
    func awaitElement(_ label: String, _ role: String? = nil, prefix: Bool = false) -> AXUIElement {
        return awaitControl(label) { find(root, label: label, role: role, prefix: prefix) }
    }
    func replaceText(_ item: AXUIElement, with text: String) {
        guard AXUIElementSetAttributeValue(item, kAXFocusedAttribute as CFString, kCFBooleanTrue) == .success else {
            fail("Could not focus the requested WebView field.")
        }
        // Send ordinary editing events so WebKit notifies the form of the change.
        for down in [true, false] {
            guard let event = CGEvent(keyboardEventSource: nil, virtualKey: CGKeyCode(0), keyDown: down) else {
                fail("Could not select the current field contents.")
            }
            event.flags = .maskCommand
            event.postToPid(app.processIdentifier)
        }
        for character in text {
            let characters = Array(String(character).utf16)
            for down in [true, false] {
                guard let event = CGEvent(keyboardEventSource: nil, virtualKey: CGKeyCode(0), keyDown: down) else {
                    fail("Could not enter text in the requested WebView field.")
                }
                event.flags = []
                event.keyboardSetUnicodeString(stringLength: characters.count, unicodeString: characters)
                event.postToPid(app.processIdentifier)
            }
        }
    }
    func press(_ item: AXUIElement, _ label: String) {
        guard AXUIElementPerformAction(item, kAXPressAction as CFString) == .success else {
            fail("The packaged window could not press \(label).")
        }
    }
    func selectDeveloperToolsMenu() {
        guard let value = attribute(root, kAXMenuBarAttribute),
              CFGetTypeID(value) == AXUIElementGetTypeID() else {
            fail("The packaged app did not expose its native menu bar.")
        }
        let bar = value as! AXUIElement
        let menu = awaitControl("LeapMux Desktop menu") {
            find(bar, label: "LeapMux Desktop", role: kAXMenuBarItemRole)
        }
        press(menu, "LeapMux Desktop menu")
        let item = awaitControl("native Developer tools menu item") {
            find(menu, label: "Developer tools…", role: kAXMenuItemRole)
        }
        press(item, "Developer tools menu item")
    }
    func enabledButton(_ label: String) -> AXUIElement? {
        return findMatching(root) {
            matches($0, label, kAXButtonRole, false) &&
                (attribute($0, kAXEnabledAttribute) as? Bool) == true
        }
    }
    func pressable(_ label: String, prefix: Bool = false) -> AXUIElement? {
        return findMatching(root) {
            var names: CFArray?
            return matches($0, label, nil, prefix) &&
                AXUIElementCopyActionNames($0, &names) == .success &&
                (names as? [String])?.contains(kAXPressAction) == true
        }
    }
    guard let target = URLComponents(string: hub), target.scheme == "http",
          target.host == "127.0.0.1", target.port != nil, target.user == nil, target.password == nil,
          target.path.isEmpty, target.query == nil, target.fragment == nil else {
        fail("Distributed acceptance requires the disposable loopback Hub.")
    }
    guard let password = String(data: FileHandle.standardInput.readDataToEndOfFile(), encoding: .utf8),
          !password.isEmpty else { fail("The disposable Hub needs its fixture password.") }
    // Exercise the packaged Distributed launcher independently of Solo's disk access.
    selectDeveloperToolsMenu()
    _ = awaitElement("Open a connected workspace to use developer tools")
    press(awaitElement("Distributed", kAXButtonRole, prefix: true), "Distributed")
    let field = awaitControl("Hub URL") {
        find(root, label: "Hub URL", role: kAXTextFieldRole)
            ?? find(root, label: "https://hub.example.com", role: kAXTextFieldRole)
    }
    replaceText(field, with: hub)
    let connect = awaitControl("Connect to the disposable Hub") {
        guard (attribute(field, kAXValueAttribute) as? String) == hub,
              let button = find(root, label: "Connect", role: kAXButtonRole),
              (attribute(button, kAXEnabledAttribute) as? Bool) == true else { return nil }
        return button
    }
    press(connect, "Connect")
    press(awaitControl("Sign in with your browser") { enabledButton("Sign in with your browser") }, "Sign in with your browser")
    let copyLink = awaitControl("Copy link") { enabledButton("Copy link") }
    _ = app.activate(options: [])
    let clipboard = NSPasteboard.general
    let previousChange = clipboard.changeCount
    press(copyLink, "Copy link")
    let copyDeadline = Date().addingTimeInterval(10)
    while clipboard.changeCount == previousChange && Date() < copyDeadline {
        RunLoop.current.run(until: Date().addingTimeInterval(0.1))
    }
    let copiedChange = clipboard.changeCount
    guard copiedChange != previousChange, let link = clipboard.string(forType: .string),
          let authorization = URLComponents(string: link), authorization.scheme == target.scheme,
          authorization.host == target.host, authorization.port == target.port,
          authorization.user == nil, authorization.password == nil,
          authorization.path == "/oauth/authorize", authorization.fragment == nil else {
        fail("Copy link did not yield the disposable Hub authorization request.")
    }
    if clipboard.changeCount == copiedChange {
        clipboard.clearContents()
    }
    let input = Pipe()
    let browser = Process()
    browser.executableURL = URL(fileURLWithPath: "/usr/bin/env")
    browser.arguments = ["node", checkout + "/desktop/go/testdata/native_setup_browser.mjs", checkout, hub]
    browser.environment = ProcessInfo.processInfo.environment.filter { key, _ in
        !["DEBUG", "NODE_DEBUG", "NODE_OPTIONS", "PWDEBUG"].contains(key)
    }
    browser.standardInput = input
    browser.standardOutput = FileHandle.nullDevice
    browser.standardError = FileHandle.standardError
    do {
        let payload = try JSONSerialization.data(withJSONObject: ["link": link, "password": password])
        try browser.run()
        try input.fileHandleForWriting.write(contentsOf: payload)
        try input.fileHandleForWriting.close()
    } catch {
        fail("The isolated sign-in browser could not start.")
    }
    let browserDeadline = Date().addingTimeInterval(100)
    while browser.isRunning && Date() < browserDeadline && !app.isTerminated {
        RunLoop.current.run(until: Date().addingTimeInterval(0.1))
    }
    guard !browser.isRunning && browser.terminationStatus == 0 else {
        fail("The isolated browser did not complete Desktop sign-in.")
    }
    _ = app.activate(options: [])
    // Only the authenticated workspace title bar renders this control.
    _ = awaitElement("Toggle left sidebar", kAXButtonRole, prefix: true)
    selectDeveloperToolsMenu()
    // Direct-edit mode exposes tool choices directly as checkboxes in WebKit.
    func selectChoice(_ label: String, checked: Bool) {
        func checkbox() -> AXUIElement? {
            findMatching(root) {
                matches($0, label, kAXCheckBoxRole, false) ||
                    matches($0, label + " ", kAXCheckBoxRole, true)
            }
        }
        let item = awaitControl(label, checkbox)
        guard let value = attribute(item, kAXValueAttribute) as? NSNumber else {
            fail("The packaged window did not report the selection for " + label + ".")
        }
        let expected = checked ? 1 : 0
        if value.intValue != expected {
            press(item, label)
            _ = awaitControl("updated " + label) {
                guard let current = checkbox(),
                      (attribute(current, kAXValueAttribute) as? NSNumber)?.intValue == expected else { return nil }
                return current
            }
        }
    }
    for choice in choices {
        selectChoice(choice.label, checked: choice.selected)
    }
    press(awaitControl("Review & Apply…") { enabledButton("Review & Apply…") }, "Review & Apply…")
    _ = awaitElement(skill)
    guard !FileManager.default.fileExists(atPath: skill) else { fail("Preview already created the reviewed file.") }
    press(awaitControl("Apply changes") { enabledButton("Apply changes") }, "Apply changes")
    _ = awaitElement("Setup results")
    _ = awaitElement(skill)
    guard let content = try? String(contentsOfFile: skill, encoding: .utf8), content.contains("name: leapmux-review") else {
        fail("The packaged WebView did not install the reviewed skill.")
    }
    press(awaitControl("Done") { enabledButton("Done") }, "Done")
    _ = awaitControl("closed Setup results") {
        find(root, label: "Setup results", role: nil) == nil ? root : nil
    }
    // Preferences keeps the workspace controls outside the modal inaccessible.
    let closePreferences = awaitControl("Close Preferences") {
        guard let web = findMatching(root, { (attribute($0, kAXRoleAttribute) as? String) == "AXWebArea" }) else {
            return nil
        }
        return find(web, label: "Close", role: kAXButtonRole)
    }
    press(closePreferences, "Close Preferences")
    press(awaitElement("Menu", kAXButtonRole), "workspace menu")
    press(awaitControl("Switch mode") { pressable("Switch mode...") }, "Switch mode")
    _ = awaitElement("Distributed", kAXButtonRole, prefix: true)
    selectDeveloperToolsMenu()
    _ = awaitElement("Open a connected workspace to use developer tools")
    print("PACKAGED_GUI_APPLIED: reviewed Agent Skill installed through the packaged Desktop WebView.")
}
