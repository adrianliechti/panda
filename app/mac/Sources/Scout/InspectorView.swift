// The web inspector: scout's devtools frontend (an HTML application) in a
// web view, connected to a page's engine tab. The frontend posts its
// messages to the "devtools" script message handler, which gives them to
// the engine; the engine's messages go to its DevTools.receive.

import AppKit
import WebKit

final class InspectorView: NSView, WKScriptMessageHandler, WKNavigationDelegate, WKUIDelegate {
    let webView: WKWebView
    private weak var tab: EngineTab?
    private var loaded = false
    private var pending: [String] = [] // the engine's messages, for the frontend
    private var flushing = false
    private var scripts: [String] = []  // to run once the frontend is loaded

    init(tab: EngineTab) {
        let config = WKWebViewConfiguration()
        let controller = WKUserContentController()
        config.userContentController = controller
        webView = WKWebView(frame: .zero, configuration: config)
        self.tab = tab
        super.init(frame: .zero)
        controller.add(WeakScriptMessageHandler(self), name: "devtools")
        webView.navigationDelegate = self
        webView.uiDelegate = self
        if #available(macOS 13.3, *) {
            webView.isInspectable = true // (Safari's Web Inspector can inspect this one)
        }
        webView.frame = bounds
        webView.autoresizingMask = [.width, .height]
        addSubview(webView)

        tab.onDevTools = { [weak self] messages in self?.receive(messages) }
        tab.devtoolsConnect()
        webView.loadHTMLString(EngineTab.frontendHTML, baseURL: nil)
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) { fatalError() }

    /// close disconnects the frontend: the tab goes on recording its
    /// page's console and network.
    func close() {
        tab?.onDevTools = nil
        tab?.devtoolsDisconnect()
        webView.configuration.userContentController.removeScriptMessageHandler(forName: "devtools")
        webView.navigationDelegate = nil
        webView.uiDelegate = nil
    }

    // MARK: Messages

    func userContentController(_ controller: WKUserContentController, didReceive message: WKScriptMessage) {
        if let s = message.body as? String {
            tab?.devtoolsSend(s)
        }
    }

    /// receive takes the engine's messages (a JSON array), and gives them
    /// to the frontend with the others that come in the same turn of the
    /// main run loop.
    private func receive(_ messages: String) {
        pending.append(messages)
        guard loaded, !flushing else { return }
        flushing = true
        DispatchQueue.main.async { [weak self] in self?.flush() }
    }

    private func flush() {
        flushing = false
        guard loaded, !pending.isEmpty else { return }
        // (JSON is a JavaScript expression)
        let script = pending.map { "DevTools.receive(\($0));" }.joined(separator: "\n")
        pending.removeAll()
        webView.evaluateJavaScript(script, completionHandler: nil)
    }

    /// run runs a script of the frontend's once it is loaded.
    func run(_ script: String) {
        if loaded {
            webView.evaluateJavaScript(script, completionHandler: nil)
        } else {
            scripts.append(script)
        }
    }

    /// showPanel shows a panel: elements, console, network or application.
    func showPanel(_ id: String) { run("DevTools.showPanel('\(id)')") }

    /// focusConsole shows the console, ready for input.
    func focusConsole() {
        window?.makeFirstResponder(webView)
        run("DevTools.focusConsole()")
    }

    /// startPicking turns the element picker on: a click on the page
    /// selects the element in the elements panel.
    func startPicking() { run("DevTools.togglePicker(true)") }

    // MARK: Navigation

    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        loaded = true
        for s in scripts {
            webView.evaluateJavaScript(s, completionHandler: nil)
        }
        scripts.removeAll()
        flush()
    }

    /// The frontend stays: links it shows open in a tab of their own.
    func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction,
                 decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
        if action.navigationType == .linkActivated, let url = action.request.url, url.scheme == "http" || url.scheme == "https" {
            decisionHandler(.cancel)
            AppDelegate.shared.openTab(url.absoluteString, beside: window?.windowController as? BrowserWindowController)
            return
        }
        // the frontend itself, and the frames of its previews
        if action.targetFrame?.isMainFrame == false || !loaded {
            decisionHandler(.allow)
            return
        }
        decisionHandler(.cancel)
    }
}

// MARK: Dialogs

extension InspectorView {
    /// The frontend asks before it deletes (a database, a file): a web
    /// view's confirm() is false unless its delegate asks the user.
    func webView(_ webView: WKWebView, runJavaScriptConfirmPanelWithMessage message: String,
                 initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping (Bool) -> Void) {
        let alert = NSAlert()
        alert.messageText = message
        alert.addButton(withTitle: "OK")
        alert.addButton(withTitle: "Cancel")
        guard let window else {
            completionHandler(alert.runModal() == .alertFirstButtonReturn)
            return
        }
        alert.beginSheetModal(for: window) { completionHandler($0 == .alertFirstButtonReturn) }
    }

    func webView(_ webView: WKWebView, runJavaScriptAlertPanelWithMessage message: String,
                 initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping () -> Void) {
        let alert = NSAlert()
        alert.messageText = message
        guard let window else {
            alert.runModal()
            completionHandler()
            return
        }
        alert.beginSheetModal(for: window) { _ in completionHandler() }
    }
}

/// The user content controller keeps its handlers: this one keeps the
/// inspector weakly.
private final class WeakScriptMessageHandler: NSObject, WKScriptMessageHandler {
    weak var target: WKScriptMessageHandler?

    init(_ target: WKScriptMessageHandler) {
        self.target = target
    }

    func userContentController(_ controller: WKUserContentController, didReceive message: WKScriptMessage) {
        target?.userContentController(controller, didReceive: message)
    }
}
