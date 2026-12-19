// The macOS window: Cocoa, in app_darwin.m, built with cgo.

package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Cocoa -framework CoreGraphics -framework QuartzCore
#include <stdlib.h>

void appRun(int width, int height, int focusAddress);
void appShowFrame(const void *pixels, int width, int height, int stride, double scale,
                  const int *damage, int ndamage, int shiftX, int shiftY);
void appShowLocation(const char *url, const char *title, int back, int forward, int loading);
void appShowCursor(const char *cursor);
*/
import "C"

import (
	"os"
	"runtime"
	"unsafe"

	"github.com/adrianliechti/scout/browser"
)

func init() {
	// AppKit runs on the main thread.
	runtime.LockOSThread()
}

const width, height = 1200, 800

var tab *Tab

func main() {
	b := browser.New(browser.Options{ViewportWidth: width, ViewportHeight: height})
	tab = NewTab(b, cocoaView{}, width, height, 2)

	focusAddress := C.int(1)
	if len(os.Args) > 1 {
		tab.Navigate(os.Args[1])
		focusAddress = 0
	} else {
		tab.Home()
	}

	// Closing the window quits the app: appRun does not return.
	C.appRun(width, height, focusAddress)
}

// cocoaView shows the tab in the window (app_darwin.m).
type cocoaView struct{}

func (cocoaView) ShowFrame(f browser.RenderFrame) {
	img := f.Image
	b := img.Bounds()
	if b.Empty() {
		return
	}
	damage := make([]C.int, 0, 4*len(f.Damage))
	for _, d := range f.Damage {
		damage = append(damage, C.int(d.Min.X), C.int(d.Min.Y), C.int(d.Max.X), C.int(d.Max.Y))
	}
	var dp *C.int
	if len(damage) > 0 {
		dp = &damage[0]
	}
	// The pixels are copied before the call returns.
	C.appShowFrame(unsafe.Pointer(&img.Pix[0]), C.int(b.Dx()), C.int(b.Dy()), C.int(img.Stride), C.double(f.Scale),
		dp, C.int(len(f.Damage)), C.int(f.Shift.X), C.int(f.Shift.Y))
}

func (cocoaView) ShowLocation(loc Location) {
	u, title := C.CString(loc.URL), C.CString(loc.Title)
	defer C.free(unsafe.Pointer(u))
	defer C.free(unsafe.Pointer(title))
	C.appShowLocation(u, title, cbool(loc.CanGoBack), cbool(loc.CanGoForward), cbool(loc.Loading))
}

func (cocoaView) ShowCursor(cursor string) {
	s := C.CString(cursor)
	defer C.free(unsafe.Pointer(s))
	C.appShowCursor(s)
}

func cbool(b bool) C.int {
	if b {
		return 1
	}
	return 0
}

// The window calls these on the main thread; the tab queues the work and
// returns at once.

//export goNavigate
func goNavigate(input *C.char) { tab.Navigate(C.GoString(input)) }

//export goBack
func goBack() { tab.Back() }

//export goForward
func goForward() { tab.Forward() }

//export goReload
func goReload() { tab.Reload() }

//export goResize
func goResize(width, height, scale C.double) {
	tab.Resize(float64(width), float64(height), float64(scale))
}

//export goMouseMove
func goMouseMove(x, y C.double, buttons C.int) {
	tab.MouseMove(float64(x), float64(y), int(buttons))
}

//export goMouseButton
func goMouseButton(down C.int, x, y C.double, button, clicks C.int, flags C.ulong) {
	if down != 0 {
		tab.MouseDown(float64(x), float64(y), int(button), int(clicks), modifiers(uint64(flags)))
	} else {
		tab.MouseUp(float64(x), float64(y), int(button), int(clicks), modifiers(uint64(flags)))
	}
}

//export goScroll
func goScroll(x, y, dx, dy C.double) {
	tab.Wheel(float64(x), float64(y), float64(dx), float64(dy))
}

//export goKey
func goKey(down C.int, keyCode C.int, chars *C.char, flags C.ulong) {
	if k, ok := macKey(int(keyCode), C.GoString(chars), uint64(flags)); ok {
		tab.Key(down != 0, k)
	}
}

//export goPaste
func goPaste(text *C.char) { tab.InsertText(C.GoString(text)) }
