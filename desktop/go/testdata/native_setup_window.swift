import AppKit
import ApplicationServices
import CoreGraphics
import Foundation

// LaunchServices associates the returned process with this exact package.
func fail(_ message: String) -> Never {
    FileHandle.standardError.write(Data((message + "\n").utf8))
    if let app = launched { stop(app) }
    exit(1)
}
func stop(_ app: NSRunningApplication) {
    _ = app.terminate()
    let stopDeadline = Date().addingTimeInterval(10)
    while !app.isTerminated && Date() < stopDeadline {
        RunLoop.current.run(until: Date().addingTimeInterval(0.1))
    }
    if !app.isTerminated { _ = app.forceTerminate() }
}
let url = URL(fileURLWithPath: CommandLine.arguments[1])
let configuration = NSWorkspace.OpenConfiguration()
configuration.createsNewApplicationInstance = true
var launched: NSRunningApplication?
var launchError: Error?
NSWorkspace.shared.openApplication(at: url, configuration: configuration) { app, error in
    DispatchQueue.main.async {
        launched = app
        launchError = error
    }
}
let deadline = Date().addingTimeInterval(60)
while launched == nil && launchError == nil && Date() < deadline {
    RunLoop.current.run(until: Date().addingTimeInterval(0.1))
}
guard let app = launched else {
    fail("LaunchServices could not open the package: \(String(describing: launchError))")
}
defer { stop(app) }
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
    let session = CGSessionCopyCurrentDictionary() as? [String: Any]
    if (session?[kCGSessionOnConsoleKey as String] as? Bool) == true {
        fail("The packaged application did not display an on-screen window in the console session.")
    }
    print("PACKAGED_GUI_UNEXECUTED LaunchServices opened the package without an on-screen window.")
    stop(app)
    exit(0)
}
print("LaunchServices displayed the packaged Desktop window for PID \(app.processIdentifier).")
if !AXIsProcessTrusted() {
    print("PACKAGED_GUI_UNEXECUTED The hosted session does not grant Accessibility control.")
} else {
    let root = AXUIElementCreateApplication(app.processIdentifier)
    let skill = CommandLine.arguments[2]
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
               [kAXWindowRole, kAXButtonRole, kAXCheckBoxRole, kAXRadioButtonRole, "AXWebArea"].contains(role) {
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
    // A fresh signed-in account can have no workspace or an empty first workspace.
    func signedInShellIsVisible() -> Bool {
        return find(root, label: "Create a new workspace", role: kAXButtonRole, prefix: true) != nil
            || find(root, label: "Open a new agent tab", role: kAXButtonRole, prefix: true) != nil
    }
    let hub = CommandLine.arguments[3]
    guard let target = URLComponents(string: hub), target.scheme == "http",
          target.host == "127.0.0.1", target.port != nil, target.user == nil, target.password == nil else {
        fail("Distributed acceptance requires the disposable loopback Hub.")
    }
    guard let password = String(data: FileHandle.standardInput.readDataToEndOfFile(), encoding: .utf8),
          !password.isEmpty else { fail("The disposable Hub needs its fixture password.") }
    var distributed = false
    var requestedConnection = false
    var submittedPassword = false
    let launchDeadline = Date().addingTimeInterval(60)
    while Date() < launchDeadline && !app.isTerminated && !signedInShellIsVisible() {
        if let connect = find(root, label: "Connect", role: kAXButtonRole) {
            if (attribute(connect, kAXEnabledAttribute) as? Bool) == false {
                if !distributed && find(root, label: "Solo mode needs Full Disk Access", role: nil, prefix: true) != nil {
                    press(awaitElement("Distributed", kAXButtonRole, prefix: true), "Distributed")
                    let field = awaitControl("Hub URL") {
                        find(root, label: "Hub URL", role: kAXTextFieldRole)
                            ?? find(root, label: "https://hub.example.com", role: kAXTextFieldRole)
                    }
                    replaceText(field, with: hub)
                    _ = awaitControl("the disposable Hub URL in the launcher") {
                        (attribute(field, kAXValueAttribute) as? String) == hub ? field : nil
                    }
                    distributed = true
                    print("Selected Distributed mode and the disposable loopback Hub.")
                }
            } else if !requestedConnection {
                press(connect, "Connect")
                requestedConnection = true
            }
        }
        if distributed && requestedConnection && !submittedPassword,
           find(root, label: "Sign in", role: kAXButtonRole) != nil,
           let field = findMatching(root, {
               matches($0, "Password", kAXTextFieldRole, false)
                   || (attribute($0, kAXSubroleAttribute) as? String) == kAXSecureTextFieldSubrole
           }) {
            replaceText(field, with: password)
            _ = awaitControl("enabled Sign in button") {
                guard let button = find(root, label: "Sign in", role: kAXButtonRole),
                      (attribute(button, kAXEnabledAttribute) as? Bool) == true else { return nil }
                return button
            }
            // Return follows the password in the same event queue.
            for down in [true, false] {
                guard let event = CGEvent(keyboardEventSource: nil, virtualKey: CGKeyCode(36), keyDown: down) else {
                    fail("Could not submit the disposable Hub sign-in form.")
                }
                event.flags = []
                event.postToPid(app.processIdentifier)
            }
            submittedPassword = true
        }
        RunLoop.current.run(until: Date().addingTimeInterval(0.15))
    }
    guard signedInShellIsVisible() else {
        fail("The packaged window did not enter the signed-in shell. Available controls: \(windowControls())")
    }
    for down in [true, false] {
        // ANSI virtual key 43 is Comma on the macOS keyboard.
        guard let event = CGEvent(keyboardEventSource: nil, virtualKey: CGKeyCode(43), keyDown: down) else {
            fail("The packaged window could not open Preferences.")
        }
        event.flags = .maskCommand
        event.postToPid(app.processIdentifier)
    }
    press(awaitElement("Developer tools"), "Developer tools")
    if find(root, label: "Install Agent Skills", role: kAXButtonRole) == nil {
        press(awaitElement("Agent Skills", kAXDisclosureTriangleRole, prefix: true), "Agent Skills")
    }
    press(awaitElement("Install Agent Skills", kAXButtonRole), "Install Agent Skills")
    press(awaitElement("Review changes", kAXButtonRole), "Review changes")
    _ = awaitElement(skill)
    guard !FileManager.default.fileExists(atPath: skill) else { fail("Preview already created the reviewed file.") }
    press(awaitElement("Apply selected", kAXButtonRole), "Apply selected")
    _ = awaitElement("Results by destination")
    _ = awaitElement(skill)
    _ = awaitElement("applied")
    guard let content = try? String(contentsOfFile: skill, encoding: .utf8), content.contains("name: leapmux-review") else {
        fail("The packaged WebView did not install the reviewed skill.")
    }
    print("PACKAGED_GUI_APPLIED: reviewed Agent Skill installed through the packaged Desktop WebView.")
}
