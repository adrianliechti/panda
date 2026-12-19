// The application: its menus and windows.

import AppKit

final class AppDelegate: NSObject, NSApplicationDelegate, NSMenuItemValidation {
    static var shared: AppDelegate!
    private var windows: [BrowserWindowController] = []
    private var appearance: NSKeyValueObservation?

    override init() {
        super.init()
        AppDelegate.shared = self
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        NSWindow.allowsAutomaticWindowTabbing = true
        NSApp.mainMenu = makeMenu()
        appearance = NSApp.observe(\.effectiveAppearance, options: [.initial]) { _, _ in
            DispatchQueue.main.async { AppDelegate.updateIcon() }
        }
        // scout [url]
        let args = CommandLine.arguments.dropFirst().filter { !$0.hasPrefix("-") }
        openWindow(args.first ?? Bench.shared?.url ?? "")
        if Bench.shared == nil { // (a benchmark leaves the keyboard where it is)
            NSApp.activate(ignoringOtherApps: true)
        }
    }

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool { true }

    /// updateIcon shows the dark icon in the Dock in dark mode. (Finder
    /// shows the bundle's icon, the light one: an icon with a dark variant
    /// takes an asset catalog, which only Xcode's tools build.)
    private static func updateIcon() {
        let dark = NSApp.effectiveAppearance.bestMatch(from: [.aqua, .darkAqua]) == .darkAqua
        if let icon = Bundle.main.image(forResource: dark ? "AppIconDark" : "AppIcon") {
            NSApp.applicationIconImage = icon
        }
    }

    // MARK: Windows

    @discardableResult
    func openWindow(_ input: String, frame: NSRect? = nil) -> BrowserWindowController {
        let c = BrowserWindowController(input: input, frame: frame)
        c.onClose = { [weak self] c in self?.windows.removeAll { $0 === c } }
        windows.append(c)
        c.show(focusLocation: input.isEmpty)
        return c
    }

    /// A new tab beside the key window's, or a window.
    @objc func newTab(_ sender: Any?) {
        openTab("", beside: NSApp.keyWindow?.windowController as? BrowserWindowController)
    }

    func openTab(_ url: String, beside: BrowserWindowController?) {
        guard let beside, let window = beside.window else {
            openWindow(url)
            return
        }
        let c = BrowserWindowController(input: url, frame: window.frame)
        c.onClose = { [weak self] c in self?.windows.removeAll { $0 === c } }
        windows.append(c)
        if let w = c.window {
            window.addTabbedWindow(w, ordered: .above)
        }
        c.show(focusLocation: url.isEmpty)
    }

    @objc func newWindow(_ sender: Any?) {
        openWindow("")
    }

    func validateMenuItem(_ item: NSMenuItem) -> Bool { true }

    // MARK: Menus

    private func makeMenu() -> NSMenu {
        let main = NSMenu()

        func submenu(_ title: String, _ items: [NSMenuItem]) -> NSMenu {
            let item = NSMenuItem(title: title, action: nil, keyEquivalent: "")
            let menu = NSMenu(title: title)
            items.forEach(menu.addItem)
            item.submenu = menu
            main.addItem(item)
            return menu
        }
        func item(_ title: String, _ action: Selector?, _ key: String = "", _ mods: NSEvent.ModifierFlags = .command) -> NSMenuItem {
            let i = NSMenuItem(title: title, action: action, keyEquivalent: key)
            i.keyEquivalentModifierMask = mods
            return i
        }

        _ = submenu("Scout", [
            item("About Scout", #selector(NSApplication.orderFrontStandardAboutPanel(_:))),
            .separator(),
            item("Hide Scout", #selector(NSApplication.hide(_:)), "h"),
            item("Hide Others", #selector(NSApplication.hideOtherApplications(_:)), "h", [.command, .option]),
            item("Show All", #selector(NSApplication.unhideAllApplications(_:))),
            .separator(),
            item("Quit Scout", #selector(NSApplication.terminate(_:)), "q"),
        ])
        _ = submenu("File", [
            item("New Window", #selector(newWindow(_:)), "n"),
            item("New Tab", #selector(newTab(_:)), "t"),
            item("Open Location…", #selector(BrowserWindowController.focusAddress(_:)), "l"),
            .separator(),
            item("Close Tab", #selector(NSWindow.performClose(_:)), "w"),
        ])
        _ = submenu("Edit", [
            item("Undo", Selector(("undo:")), "z"),
            item("Redo", Selector(("redo:")), "z", [.command, .shift]),
            .separator(),
            item("Cut", #selector(NSText.cut(_:)), "x"),
            item("Copy", #selector(NSText.copy(_:)), "c"),
            item("Paste", #selector(NSText.paste(_:)), "v"),
            item("Select All", #selector(NSText.selectAll(_:)), "a"),
        ])
        _ = submenu("View", [
            item("Reload Page", #selector(BrowserWindowController.reload(_:)), "r"),
            item("Stop", #selector(BrowserWindowController.stopLoading(_:)), "."),
            .separator(),
            item("Actual Size", #selector(BrowserWindowController.actualSize(_:)), "0"),
            item("Zoom In", #selector(BrowserWindowController.zoomIn(_:)), "+"),
            item("Zoom Out", #selector(BrowserWindowController.zoomOut(_:)), "-"),
            .separator(),
            item("Enter Full Screen", #selector(NSWindow.toggleFullScreen(_:)), "f", [.command, .control]),
        ])
        _ = submenu("Develop", [
            item("Show Web Inspector", #selector(BrowserWindowController.toggleInspector(_:)), "i", [.command, .option]),
            item("Show JavaScript Console", #selector(BrowserWindowController.showConsole(_:)), "c", [.command, .option]),
            item("Inspect Element", #selector(BrowserWindowController.inspectElement(_:)), "c", [.command, .shift]),
        ])
        _ = submenu("History", [
            item("Back", #selector(BrowserWindowController.goBack(_:)), "["),
            item("Forward", #selector(BrowserWindowController.goForward(_:)), "]"),
        ])
        let window = submenu("Window", [
            item("Minimize", #selector(NSWindow.performMiniaturize(_:)), "m"),
            item("Zoom", #selector(NSWindow.performZoom(_:))),
            .separator(),
            item("Show Previous Tab", #selector(NSWindow.selectPreviousTab(_:)), "\t", [.control, .shift]),
            item("Show Next Tab", #selector(NSWindow.selectNextTab(_:)), "\t", .control),
            .separator(),
            item("Bring All to Front", #selector(NSApplication.arrangeInFront(_:))),
        ])
        NSApp.windowsMenu = window
        // Cmd-= zooms in too
        if let view = main.item(withTitle: "View")?.submenu {
            let alt = item("Zoom In", #selector(BrowserWindowController.zoomIn(_:)), "=")
            alt.isAlternate = false
            alt.isHidden = true
            alt.allowsKeyEquivalentWhenHidden = true
            view.addItem(alt)
        }
        return main
    }
}
