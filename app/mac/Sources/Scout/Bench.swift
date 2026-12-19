// A scrolling benchmark: SCOUT_BENCH=<url> opens the page, waits for it to
// load, scrolls it down at a fling's speed, one step a display frame, and
// prints how smooth that was: the display frames' intervals, the time the
// main thread spent on the engine's frames, and the frames that showed a
// part of the page the engine had not painted yet. SCOUT_BENCH_OUT=<dir>
// saves what the window showed, as PNGs.

import AppKit
import ImageIO
import QuartzCore
import UniformTypeIdentifiers

final class Bench {
    static let shared: Bench? = ProcessInfo.processInfo.environment["SCOUT_BENCH"].map { Bench(url: $0) }

    let url: String
    private let out = ProcessInfo.processInfo.environment["SCOUT_BENCH_OUT"]
    private let speed = Double(ProcessInfo.processInfo.environment["SCOUT_BENCH_SPEED"] ?? "") ?? 3000 // points a second
    private let duration = 5.0

    private weak var page: PageView?
    private var started = false
    private var link: CADisplayLink?
    private var last: CFTimeInterval = 0
    private var begin: CFTimeInterval = 0
    private var intervals: [Double] = []
    private var missing: [Int] = []
    private var applyTimes: [Double] = []
    private var tiles = 0, repainted = 0
    private var running = false

    init(url: String) { self.url = url }

    /// location starts the benchmark when the page has loaded.
    func location(_ loc: PageLocation, of page: PageView) {
        guard !started, !loc.loading, !loc.url.isEmpty else { return }
        started = true
        self.page = page
        DispatchQueue.main.asyncAfter(deadline: .now() + 2) { [self] in
            snapshot("top")
            log("loaded \(loc.url): document \(Int(page.documentView.frame.height)) pt high")
            applyTimes.removeAll()
            tiles = 0
            repainted = 0
            running = true
            let l = page.displayLink(target: self, selector: #selector(tick(_:)))
            l.add(to: .main, forMode: .common)
            link = l
        }
    }

    func frameApplied(_ u: FrameUpdate, seconds: Double) {
        guard running else { return }
        applyTimes.append(seconds)
        tiles += u.tiles.count
        repainted += u.repainted
    }

    func scrolled() {}

    @objc private func tick(_ l: CADisplayLink) {
        guard let page else { return }
        let now = l.timestamp
        if last == 0 {
            last = now
            begin = now
            return
        }
        let dt = now - last
        last = now
        intervals.append(dt)
        let clip = page.scrollView.contentView
        let maxY = page.documentView.frame.height - clip.bounds.height
        var o = clip.bounds.origin
        o.y = min(o.y + speed * dt, maxY)
        clip.scroll(to: o)
        page.scrollView.reflectScrolledClipView(clip)
        missing.append(page.missingTiles())
        if o.y >= maxY || now - begin > duration {
            l.invalidate()
            link = nil
            running = false
            DispatchQueue.main.asyncAfter(deadline: .now() + 1) { [self] in finish() }
        }
    }

    private func finish() {
        snapshot("end")
        let ms = intervals.map { $0 * 1000 }.sorted()
        func pct(_ a: [Double], _ p: Double) -> Double { a.isEmpty ? 0 : a[min(a.count - 1, Int(Double(a.count) * p))] }
        let median = pct(ms, 0.5)
        let long = ms.filter { $0 > median * 1.5 }.count
        let applied = applyTimes.map { $0 * 1000 }.sorted()
        let checker = missing.filter { $0 > 0 }.count
        log(String(format: "display frames %d: interval median %.2f ms (%.0f Hz), p95 %.2f, max %.2f, long %d",
                   ms.count, median, median > 0 ? 1000 / median : 0, pct(ms, 0.95), ms.last ?? 0, long))
        log(String(format: "engine frames %d (%d tiles, %d of them repainted): main thread %.2f ms median, %.2f p95, %.2f max, %.1f ms total",
                   applied.count, tiles, repainted, pct(applied, 0.5), pct(applied, 0.95), applied.last ?? 0, applied.reduce(0, +)))
        log(String(format: "frames showing unpainted tiles: %d of %d (%.1f%%), %d tiles missing at most",
                   checker, missing.count, missing.isEmpty ? 0 : Double(checker) * 100 / Double(missing.count), missing.max() ?? 0))
        NSApp.terminate(nil)
    }

    private func snapshot(_ name: String) {
        guard let out, let page, let img = page.snapshot() else { return }
        let url = URL(fileURLWithPath: out).appendingPathComponent("\(name).png")
        guard let dest = CGImageDestinationCreateWithURL(url as CFURL, UTType.png.identifier as CFString, 1, nil) else { return }
        CGImageDestinationAddImage(dest, img, nil)
        CGImageDestinationFinalize(dest)
    }

    private func log(_ s: String) {
        FileHandle.standardError.write(("bench: " + s + "\n").data(using: .utf8)!)
    }
}
