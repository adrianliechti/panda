// icon draws the app icon from the mascot: the macOS rounded square with
// its shadow, a light or a dark background, and the mascot in it, at the
// sizes of an iconset.
//
//	swift Tools/icon.swift ../internal/engine/mascot.svg <dir>
//
// writes <dir>/AppIcon.iconset and <dir>/AppIconDark.iconset, for iconutil.

import AppKit

let args = CommandLine.arguments
guard args.count == 3, let mascot = NSImage(contentsOf: URL(fileURLWithPath: args[1])) else {
    FileHandle.standardError.write("usage: icon <mascot.svg> <dir>\n".data(using: .utf8)!)
    exit(2)
}
let dir = URL(fileURLWithPath: args[2])

// The icon grid (1024 points, y down): the shape is 824 points square.
let shape = CGRect(x: 100, y: 100, width: 824, height: 824)

/// squircle is the shape of a macOS icon: a superellipse.
func squircle(_ r: CGRect) -> CGPath {
    let p = CGMutablePath()
    let n = 5.0, steps = 720
    for i in 0 ..< steps {
        let t = Double(i) / Double(steps) * 2 * .pi
        let c = cos(t), s = sin(t)
        let x = r.midX + r.width / 2 * copysign(pow(abs(c), 2 / n), c)
        let y = r.midY + r.height / 2 * copysign(pow(abs(s), 2 / n), s)
        i == 0 ? p.move(to: CGPoint(x: x, y: y)) : p.addLine(to: CGPoint(x: x, y: y))
    }
    p.closeSubpath()
    return p
}

func rgb(_ hex: UInt32, _ a: CGFloat = 1) -> CGColor {
    CGColor(srgbRed: CGFloat(hex >> 16 & 0xff) / 255, green: CGFloat(hex >> 8 & 0xff) / 255, blue: CGFloat(hex & 0xff) / 255, alpha: a)
}

struct Style {
    var top: UInt32, bottom: UInt32 // the background's gradient
    var glow: CGColor // behind the head
    var rim: CGColor // the shape's inner edge
    var stars: Bool
}

let light = Style(top: 0xfff8ec, bottom: 0xf7d9a8, glow: rgb(0xffffff, 0.75), rim: rgb(0xffffff, 0.5), stars: false)
let dark = Style(top: 0x2f3b52, bottom: 0x121722, glow: rgb(0xf4b03c, 0.30), rim: rgb(0xffffff, 0.12), stars: true)

func draw(_ style: Style, pixels: Int) -> NSBitmapImageRep {
    let rep = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: pixels, pixelsHigh: pixels, bitsPerSample: 8,
                               samplesPerPixel: 4, hasAlpha: true, isPlanar: false, colorSpaceName: .deviceRGB,
                               bytesPerRow: 0, bitsPerPixel: 0)!
    let ns = NSGraphicsContext(bitmapImageRep: rep)!
    NSGraphicsContext.saveGraphicsState()
    NSGraphicsContext.current = ns
    let g = ns.cgContext
    // 1024 points, y down
    let k = CGFloat(pixels) / 1024
    g.translateBy(x: 0, y: CGFloat(pixels))
    g.scaleBy(x: k, y: -k)
    let path = squircle(shape)

    // the shadow under the shape
    g.saveGState()
    // (a shadow's offset and blur are in pixels, y up, not in the grid)
    g.setShadow(offset: CGSize(width: 0, height: -10 * k), blur: 24 * k, color: rgb(0, 0.32))
    g.addPath(path)
    g.setFillColor(rgb(style.bottom))
    g.fillPath()
    g.restoreGState()

    g.saveGState()
    g.addPath(path)
    g.clip()
    let space = CGColorSpace(name: CGColorSpace.sRGB)!
    let bg = CGGradient(colorsSpace: space, colors: [rgb(style.top), rgb(style.bottom)] as CFArray, locations: [0, 1])!
    g.drawLinearGradient(bg, start: CGPoint(x: 512, y: 100), end: CGPoint(x: 512, y: 924), options: [])
    let glow = CGGradient(colorsSpace: space, colors: [style.glow, style.glow.copy(alpha: 0)!] as CFArray, locations: [0, 1])!
    g.drawRadialGradient(glow, startCenter: CGPoint(x: 512, y: 470), startRadius: 0,
                         endCenter: CGPoint(x: 512, y: 470), endRadius: 400, options: [])
    if style.stars {
        for (x, y, r) in [(236.0, 250.0, 7.0), (306, 186, 4.5), (188, 372, 4), (792, 236, 6), (722, 170, 4), (842, 358, 4.5)] {
            g.setFillColor(rgb(0xfff4d6, 0.85))
            g.fillEllipse(in: CGRect(x: x - r, y: y - r, width: 2 * r, height: 2 * r))
        }
    }
    // the mascot (an NSImage draws right side up in a y-up space)
    g.saveGState()
    g.translateBy(x: 0, y: 1024)
    g.scaleBy(x: 1, y: -1)
    mascot.draw(in: NSRect(x: shape.minX, y: 1024 - shape.maxY, width: shape.width, height: shape.height))
    g.restoreGState()
    // a fine edge inside the shape
    g.addPath(path)
    g.setStrokeColor(style.rim)
    g.setLineWidth(4)
    g.strokePath()
    g.restoreGState()

    NSGraphicsContext.restoreGraphicsState()
    return rep
}

let sizes = [(16, 1), (16, 2), (32, 1), (32, 2), (128, 1), (128, 2), (256, 1), (256, 2), (512, 1), (512, 2)]
for (name, style) in [("AppIcon", light), ("AppIconDark", dark)] {
    let set = dir.appendingPathComponent("\(name).iconset")
    try? FileManager.default.removeItem(at: set)
    try! FileManager.default.createDirectory(at: set, withIntermediateDirectories: true)
    for (size, scale) in sizes {
        let file = "icon_\(size)x\(size)\(scale == 2 ? "@2x" : "").png"
        let png = draw(style, pixels: size * scale).representation(using: .png, properties: [:])!
        try! png.write(to: set.appendingPathComponent(file))
    }
}
