import AppKit
import CoreGraphics
import Foundation

// LaunchServices associates the returned process with this exact package.
func fail(_ message: String) -> Never {
    FileHandle.standardError.write(Data((message + "\n").utf8))
    exit(1)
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
_ = app.terminate()
let stopDeadline = Date().addingTimeInterval(10)
while !app.isTerminated && Date() < stopDeadline {
    RunLoop.current.run(until: Date().addingTimeInterval(0.1))
}
if !app.isTerminated { _ = app.forceTerminate() }
guard observed else { fail("The packaged application did not display an on-screen window") }
print("LaunchServices displayed the packaged Desktop window for PID \(app.processIdentifier).")
