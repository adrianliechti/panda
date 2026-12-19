// A browser window: one page, with a unified toolbar. Windows join as
// native tabs.

import AppKit

final class BrowserWindowController: NSWindowController, NSWindowDelegate, NSToolbarDelegate, NSTextFieldDelegate, PageViewHost {
    let page: PageView
    private let address = AddressField()
    private let backButton = NSButton()
    private let forwardButton = NSButton()
    private let reloadButton = NSButton()
    var onClose: ((BrowserWindowController) -> Void)?

    private static let toolbarNavigation = NSToolbarItem.Identifier("navigation")
    private static let toolbarReload = NSToolbarItem.Identifier("reload")
    private static let toolbarAddress = NSToolbarItem.Identifier("address")
    private static let toolbarNewTab = NSToolbarItem.Identifier("newTab")

    init(input: String, frame: NSRect? = nil) {
        let size = frame?.size ?? NSSize(width: 1280, height: 860)
        let window = NSWindow(contentRect: NSRect(origin: .zero, size: size),
                              styleMask: [.titled, .closable, .miniaturizable, .resizable],
                              backing: .buffered, defer: false)
        window.title = "Scout"
        window.titleVisibility = .hidden
        window.toolbarStyle = .unified
        window.tabbingMode = .preferred
        window.tabbingIdentifier = "Scout"
        window.minSize = NSSize(width: 400, height: 300)
        window.isReleasedWhenClosed = false
        window.collectionBehavior.insert(.fullScreenPrimary)
        if let frame {
            window.setFrame(frame, display: false)
        } else {
            window.center()
        }
        window.setFrameAutosaveName("ScoutWindow")

        let content = window.contentLayoutRect.size
        page = PageView(input: input, size: content, scale: window.backingScaleFactor)
        super.init(window: window)

        page.host = self
        page.autoresizingMask = [.width, .height]
        window.contentView = page
        window.delegate = self

        let toolbar = NSToolbar(identifier: "ScoutToolbar")
        toolbar.delegate = self
        toolbar.displayMode = .iconOnly
        toolbar.allowsUserCustomization = false
        window.toolbar = toolbar

        address.delegate = self
        address.target = self
        address.action = #selector(go(_:))
        updateButtons()
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) { fatalError() }

    func show(focusLocation: Bool) {
        window?.makeKeyAndOrderFront(nil)
        if focusLocation {
            focusAddress(nil)
        } else {
            window?.makeFirstResponder(page.documentView)
        }
    }

    // MARK: Toolbar

    func toolbarAllowedItemIdentifiers(_ toolbar: NSToolbar) -> [NSToolbarItem.Identifier] {
        [Self.toolbarNavigation, Self.toolbarReload, Self.toolbarAddress, Self.toolbarNewTab, .flexibleSpace]
    }

    func toolbarDefaultItemIdentifiers(_ toolbar: NSToolbar) -> [NSToolbarItem.Identifier] {
        [Self.toolbarNavigation, Self.toolbarReload, Self.toolbarAddress, Self.toolbarNewTab]
    }

    func toolbar(_ toolbar: NSToolbar, itemForItemIdentifier id: NSToolbarItem.Identifier, willBeInsertedIntoToolbar flag: Bool) -> NSToolbarItem? {
        switch id {
        case Self.toolbarNavigation:
            let back = NSToolbarItem(itemIdentifier: NSToolbarItem.Identifier("back"))
            back.label = "Back"
            back.image = NSImage(systemSymbolName: "chevron.backward", accessibilityDescription: "Back")
            back.action = #selector(goBack(_:))
            back.target = self
            back.isBordered = true
            let forward = NSToolbarItem(itemIdentifier: NSToolbarItem.Identifier("forward"))
            forward.label = "Forward"
            forward.image = NSImage(systemSymbolName: "chevron.forward", accessibilityDescription: "Forward")
            forward.action = #selector(goForward(_:))
            forward.target = self
            forward.isBordered = true
            let group = NSToolbarItemGroup(itemIdentifier: id)
            group.subitems = [back, forward]
            group.label = "Back/Forward"
            navigationItems = (back, forward)
            updateButtons()
            return group
        case Self.toolbarReload:
            let item = NSToolbarItem(itemIdentifier: id)
            item.label = "Reload"
            item.target = self
            item.action = #selector(reloadOrStop(_:))
            item.isBordered = true
            reloadItem = item
            updateButtons()
            return item
        case Self.toolbarAddress:
            let item = NSToolbarItem(itemIdentifier: id)
            item.label = "Address"
            item.view = address
            address.translatesAutoresizingMaskIntoConstraints = false
            // No preferred width: the toolbar takes a view's fitting size for
            // the room it needs (an item that doesn't fit goes to the
            // overflow menu), and stretches it into the room left.
            NSLayoutConstraint.activate([
                address.widthAnchor.constraint(greaterThanOrEqualToConstant: 240),
                address.widthAnchor.constraint(lessThanOrEqualToConstant: 2400),
            ])
            return item
        case Self.toolbarNewTab:
            let item = NSToolbarItem(itemIdentifier: id)
            item.label = "New Tab"
            item.image = NSImage(systemSymbolName: "plus", accessibilityDescription: "New Tab")
            item.action = #selector(AppDelegate.newTab(_:))
            item.isBordered = true
            return item
        default:
            return nil
        }
    }

    private var navigationItems: (back: NSToolbarItem, forward: NSToolbarItem)?
    private var reloadItem: NSToolbarItem?

    private func updateButtons() {
        let loc = page.location
        navigationItems?.back.isEnabled = loc.canGoBack
        navigationItems?.forward.isEnabled = loc.canGoForward
        if let reloadItem {
            let name = loc.loading ? "xmark" : "arrow.clockwise"
            reloadItem.image = NSImage(systemSymbolName: name, accessibilityDescription: loc.loading ? "Stop" : "Reload")
            reloadItem.label = loc.loading ? "Stop" : "Reload"
        }
    }

    // MARK: Actions

    @objc func go(_ sender: Any?) {
        let input = address.stringValue.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !input.isEmpty else { return }
        page.tab.navigate(input)
        window?.makeFirstResponder(page.documentView)
    }

    @objc func goBack(_ sender: Any?) { page.tab.back() }
    @objc func goForward(_ sender: Any?) { page.tab.forward() }
    @objc func reload(_ sender: Any?) { page.tab.reload() }
    @objc func stopLoading(_ sender: Any?) { page.tab.stop() }

    @objc func reloadOrStop(_ sender: Any?) {
        if page.location.loading {
            page.tab.stop()
        } else {
            page.tab.reload()
        }
    }

    @objc func focusAddress(_ sender: Any?) {
        window?.makeFirstResponder(address)
        address.currentEditor()?.selectAll(nil)
    }

    @objc func zoomIn(_ sender: Any?) { page.setZoom((page.zoom * 1.1 * 100).rounded() / 100) }
    @objc func zoomOut(_ sender: Any?) { page.setZoom((page.zoom / 1.1 * 100).rounded() / 100) }
    @objc func actualSize(_ sender: Any?) { page.setZoom(1) }

    /// The "+" button of the tab bar.
    override func newWindowForTab(_ sender: Any?) {
        AppDelegate.shared.newTab(sender)
    }

    func validateMenuItem(_ item: NSMenuItem) -> Bool {
        switch item.action {
        case #selector(goBack(_:)): return page.location.canGoBack
        case #selector(goForward(_:)): return page.location.canGoForward
        case #selector(stopLoading(_:)): return page.location.loading
        default: return true
        }
    }

    // MARK: The page

    func page(_ page: PageView, location: PageLocation) {
        if window?.firstResponder != address.currentEditor() || address.currentEditor() == nil {
            address.stringValue = location.url
        }
        let title = location.title.isEmpty ? (location.url.isEmpty ? "New Tab" : location.url) : location.title
        window?.title = title
        window?.tab.title = title
        updateButtons()
        Bench.shared?.location(location, of: page)
    }

    func page(_ page: PageView, open url: String) {
        AppDelegate.shared.openTab(url, beside: self)
    }

    func windowWillClose(_ notification: Notification) {
        page.close()
        onClose?(self)
    }
}

/// The address field: an editable, rounded field that selects all of its
/// text when clicked into.
final class AddressField: NSTextField {
    init() {
        super.init(frame: NSRect(x: 0, y: 0, width: 600, height: 28))
        placeholderString = "Search or enter website name"
        bezelStyle = .roundedBezel
        isBordered = true
        isBezeled = true
        lineBreakMode = .byTruncatingTail
        usesSingleLineMode = true
        cell?.isScrollable = true
        cell?.wraps = false
        font = .systemFont(ofSize: 13)
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) { fatalError() }

    override func becomeFirstResponder() -> Bool {
        let ok = super.becomeFirstResponder()
        if ok {
            DispatchQueue.main.async { [weak self] in self?.currentEditor()?.selectAll(nil) }
        }
        return ok
    }
}
