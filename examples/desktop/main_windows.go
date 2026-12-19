// The Windows window: plain Win32, called through package syscall, so the
// Windows build needs no cgo and cross-compiles from anywhere.

package main

import (
	"fmt"
	"image"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"github.com/adrianliechti/scout/browser"
)

func init() {
	// A window belongs to the thread that creates it, which handles its
	// messages.
	runtime.LockOSThread()
}

const width, height = 1200, 800 // in px at 100% scaling

var tab *Tab

func main() {
	b := browser.New(browser.Options{ViewportWidth: width, ViewportHeight: height})
	tab = NewTab(b, &ui, width, height, 1)
	defer tab.Close()

	if err := ui.create(); err != nil {
		fmt.Fprintln(os.Stderr, "scout:", err)
		os.Exit(1)
	}
	if len(os.Args) > 1 {
		tab.Navigate(os.Args[1])
		setFocus(ui.page)
	} else {
		tab.Home()
		ui.focusAddress()
	}
	ui.run() // until the window is closed
}

// window is the main window: a toolbar with back, forward and reload
// buttons and the address bar, above the page. Its methods run on the main
// thread, except the View methods, which the tab calls from its goroutines
// and which post a message to the main thread.
type window struct {
	main, page, address, back, forward, reload uintptr

	scale    float64 // device px per CSS px: the window's DPI / 96
	uiFont   uintptr
	iconFont uintptr
	focus    uintptr // the child that had the focus when the window was deactivated
	clicks   int     // the click count of the button pressed

	// Keys typed into the page, released on WM_KEYUP; a high surrogate
	// waiting for its low half.
	vk        int
	typed     map[int]browser.KeyInit
	surrogate uint16

	target atomic.Uintptr // the main window, once created

	mu      sync.Mutex // guards the fields below, which the tab sets
	frame   []byte     // the frame shown: BGRX, top-down
	frameW  int
	frameH  int
	dirty   image.Rectangle // the page's area to paint again
	loc     Location
	cursor  string
	loading bool
}

var ui = window{scale: 1, cursor: "default", typed: map[int]browser.KeyInit{}}

// Messages from the tab's goroutines.
const (
	wmFrame = wmApp + iota
	wmLocation
	wmCursor
)

// Child window ids.
const (
	idBack = 1 + iota
	idForward
	idReload
	idAddress
	idPage
)

// ---------------------------------------------------------------------------
// View

// ShowFrame updates the window's copy of the frames, which WM_PAINT copies
// to the page: the pixels move as the page scrolled, and only the areas
// the frame painted are converted, and painted again.
func (w *window) ShowFrame(f browser.RenderFrame) {
	img := f.Image
	b := img.Bounds()
	dx, dy := b.Dx(), b.Dy()
	damage := f.Damage
	w.mu.Lock()
	switch {
	case w.frame == nil || w.frameW != dx || w.frameH != dy:
		w.frame, w.frameW, w.frameH = make([]byte, dx*dy*4), dx, dy
		damage = []image.Rectangle{b}
		w.dirty = w.dirty.Union(b)
	case f.Shift != (image.Point{}):
		shiftPixels(w.frame, 4*dx, dx, dy, f.Shift)
		w.dirty = w.dirty.Union(b)
	}
	for _, d := range damage {
		copyBGRX(w.frame, 4*dx, img, d)
		w.dirty = w.dirty.Union(d)
	}
	w.mu.Unlock()
	w.post(wmFrame)
}

func (w *window) ShowLocation(loc Location) {
	w.mu.Lock()
	w.loc = loc
	w.mu.Unlock()
	w.post(wmLocation)
}

func (w *window) ShowCursor(cursor string) {
	w.mu.Lock()
	w.cursor = cursor
	w.mu.Unlock()
	w.post(wmCursor)
}

func (w *window) post(msg uint32) {
	if h := w.target.Load(); h != 0 {
		pPostMessageW.Call(h, uintptr(msg), 0, 0)
	}
}

// ---------------------------------------------------------------------------
// Creating the window

func (w *window) create() error {
	enableVisualStyles()
	if pSetProcessDpiAwarenessContext.Find() == nil {
		pSetProcessDpiAwarenessContext.Call(dpiAwarenessPerMonitorV2)
	} else if pSetProcessDPIAware.Find() == nil {
		pSetProcessDPIAware.Call()
	}

	instance, _, _ := pGetModuleHandleW.Call(0)
	icon, _, _ := pLoadIconW.Call(0, idiApplication)
	if err := registerClass(&wndClassEx{
		style:      csHRedraw | csVRedraw,
		wndProc:    syscall.NewCallback(w.mainProc),
		instance:   instance,
		icon:       icon,
		cursor:     loadCursor(idcArrow),
		background: colorBtnFace + 1,
		className:  wstr("ScoutWindow"),
	}); err != nil {
		return err
	}
	if err := registerClass(&wndClassEx{
		style:     csDblClks,
		wndProc:   syscall.NewCallback(w.pageProc),
		instance:  instance,
		className: wstr("ScoutPage"),
	}); err != nil {
		return err
	}

	w.main = createWindow(0, "ScoutWindow", "scout", wsOverlappedWindow|wsClipChildren,
		cwUseDefault, cwUseDefault, width, height, 0, 0, instance)
	if w.main == 0 {
		return lastError("CreateWindowEx")
	}
	child := func(class, text string, style, exStyle, id uintptr) uintptr {
		return createWindow(exStyle, class, text, wsChild|wsVisible|style, 0, 0, 0, 0, w.main, id, instance)
	}
	w.back = child("BUTTON", "\ue72b", bsPushButton, 0, idBack) // Segoe MDL2 Assets: Back
	w.forward = child("BUTTON", "\ue72a", bsPushButton, 0, idForward)
	w.reload = child("BUTTON", "\ue72c", bsPushButton, 0, idReload)
	w.address = child("EDIT", "", esAutoHScroll|wsTabStop, wsExClientEdge, idAddress)
	w.page = child("ScoutPage", "", 0, 0, idPage)
	if w.back == 0 || w.address == 0 || w.page == 0 {
		return lastError("CreateWindowEx")
	}
	pSendMessageW.Call(w.address, emSetCueBanner, 1, uintptr(unsafe.Pointer(wstr("Search or enter address"))))
	pEnableWindow.Call(w.back, 0)
	pEnableWindow.Call(w.forward, 0)

	// Size the window for the DPI of its monitor.
	w.setDPI(dpiOf(w.main))
	pSetWindowPos.Call(w.main, 0, 0, 0, w.px(width), w.px(height), swpNoMove|swpNoZOrder|swpNoActivate)
	w.layout()

	w.target.Store(w.main)
	w.post(wmFrame)
	w.post(wmLocation)
	pShowWindow.Call(w.main, swShowDefault)
	return nil
}

// px converts CSS px to device px.
func (w *window) px(v float64) uintptr {
	return uintptr(w.dev(v))
}

func (w *window) dev(v float64) int32 {
	return int32(v*w.scale + 0.5)
}

// setDPI scales the fonts for a DPI.
func (w *window) setDPI(dpi uint32) {
	w.scale = float64(dpi) / 96
	old := []uintptr{w.uiFont, w.iconFont}
	w.uiFont = createFont(w.px(15), "Segoe UI")
	w.iconFont = createFont(w.px(14), "Segoe MDL2 Assets")
	pSendMessageW.Call(w.address, wmSetFont, w.uiFont, 1)
	for _, b := range []uintptr{w.back, w.forward, w.reload} {
		pSendMessageW.Call(b, wmSetFont, w.iconFont, 1)
	}
	for _, f := range old {
		if f != 0 {
			pDeleteObject.Call(f)
		}
	}
}

// layout places the toolbar's controls and the page.
func (w *window) layout() {
	if w.page == 0 {
		return
	}
	var r rect
	pGetClientRect.Call(w.main, uintptr(unsafe.Pointer(&r)))
	move := func(h uintptr, x, y, width, height int32) {
		pMoveWindow.Call(h, uintptr(x), uintptr(y), uintptr(max(width, 0)), uintptr(max(height, 0)), 1)
	}
	for i, b := range []uintptr{w.back, w.forward, w.reload} {
		move(b, w.dev(6+34*float64(i)), w.dev(6), w.dev(32), w.dev(28))
	}
	x := w.dev(6 + 34*3 + 6)
	move(w.address, x, w.dev(8), r.right-x-w.dev(8), w.dev(24))
	bar := w.dev(40)
	move(w.page, 0, bar, r.right, r.bottom-bar)
}

func (w *window) focusAddress() {
	setFocus(w.address)
	pSendMessageW.Call(w.address, emSetSel, 0, ^uintptr(0))
}

// ---------------------------------------------------------------------------
// Messages

func (w *window) run() {
	var m msg
	for {
		r, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			return
		}
		if w.shortcut(&m) {
			continue
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		pDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}

// shortcut handles the browser's keyboard shortcuts, and Enter and Escape
// in the address bar.
func (w *window) shortcut(m *msg) bool {
	if m.message != wmKeyDown && m.message != wmSysKeyDown {
		return false
	}
	mods := keyModifiers()
	ctrl, alt := mods == 2, mods == 1
	switch vk := m.wParam; {
	case ctrl && vk == 'L', alt && vk == 'D', mods == 0 && vk == vkF6:
		w.focusAddress()
	case ctrl && vk == 'R', mods == 0 && vk == vkF5:
		tab.Reload()
	case alt && vk == vkLeft, vk == vkBrowserBack:
		tab.Back()
	case alt && vk == vkRight, vk == vkBrowserForward:
		tab.Forward()
	case ctrl && vk == 'W':
		pDestroyWindow.Call(w.main)
	case m.hwnd == w.address && mods == 0 && vk == vkReturn:
		tab.Navigate(windowText(w.address))
		setFocus(w.page)
	case m.hwnd == w.address && mods == 0 && vk == vkEscape:
		w.mu.Lock()
		u := w.loc.URL
		w.mu.Unlock()
		pSetWindowTextW.Call(w.address, uintptr(unsafe.Pointer(wstr(u))))
		setFocus(w.page)
	default:
		return false
	}
	return true
}

func (w *window) mainProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	switch uint32(msg) {
	case wmSize:
		w.layout()
		return 0
	case wmCommand:
		switch wParam & 0xffff {
		case idBack:
			tab.Back()
		case idForward:
			tab.Forward()
		case idReload:
			tab.Reload()
		default:
			return defWindowProc(hwnd, msg, wParam, lParam)
		}
		setFocus(w.page)
		return 0
	case wmActivate:
		if wParam&0xffff == waInactive {
			w.focus = getFocus()
		}
		// DefWindowProc gives the window the focus: see wmSetFocus.
	case wmSetFocus:
		f := w.focus
		if f == 0 {
			f = w.page
		}
		setFocus(f)
		return 0
	case wmDPIChanged:
		w.setDPI(uint32(wParam & 0xffff))
		r := (*rect)(pointer(lParam))
		pSetWindowPos.Call(hwnd, 0, uintptr(r.left), uintptr(r.top),
			uintptr(r.right-r.left), uintptr(r.bottom-r.top), swpNoZOrder|swpNoActivate)
		w.layout()
		return 0
	case wmGetMinMaxInfo:
		mmi := (*minMaxInfo)(pointer(lParam))
		mmi.minTrackSize = point{int32(w.px(480)), int32(w.px(320))}
		return 0
	case wmMouseWheel, wmMouseHWheel:
		// The wheel goes to the focused window: the address bar, say.
		w.wheel(uint32(msg), wParam, lParam)
		return 0
	case wmFrame:
		w.mu.Lock()
		d := w.dirty
		w.dirty = image.Rectangle{}
		w.mu.Unlock()
		if !d.Empty() {
			r := rect{int32(d.Min.X), int32(d.Min.Y), int32(d.Max.X), int32(d.Max.Y)}
			pInvalidateRect.Call(w.page, uintptr(unsafe.Pointer(&r)), 0)
		}
		return 0
	case wmLocation:
		w.showLocation()
		return 0
	case wmCursor:
		w.updateCursor()
		return 0
	case wmDestroy:
		pPostQuitMessage.Call(0)
		return 0
	}
	return defWindowProc(hwnd, msg, wParam, lParam)
}

// mouseButtons are the page's mouse button messages: the DOM button, and
// whether it is a press and a double click.
var mouseButtons = map[uint32]struct {
	button      int
	down, twice bool
}{
	wmLButtonDown: {0, true, false}, wmLButtonUp: {0, false, false}, wmLButtonDblClk: {0, true, true},
	wmRButtonDown: {2, true, false}, wmRButtonUp: {2, false, false}, wmRButtonDblClk: {2, true, true},
	wmMButtonDown: {1, true, false}, wmMButtonUp: {1, false, false}, wmMButtonDblClk: {1, true, true},
}

func (w *window) pageProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	switch m := uint32(msg); m {
	case wmSize:
		tab.Resize(float64(lParam&0xffff)/w.scale, float64(lParam>>16&0xffff)/w.scale, w.scale)
		return 0
	case wmEraseBkgnd:
		return 1
	case wmPaint:
		w.paint(hwnd)
		return 0
	case wmSetCursor:
		if lParam&0xffff == htClient {
			w.updateCursor()
			return 1
		}
	case wmMouseMove:
		x, y := w.point(lParam)
		buttons := 0
		for _, b := range [...]struct{ mk, dom uintptr }{{mkLButton, 1}, {mkRButton, 2}, {mkMButton, 4}} {
			if wParam&b.mk != 0 {
				buttons |= int(b.dom)
			}
		}
		tab.MouseMove(x, y, buttons)
		return 0
	case wmLButtonDown, wmLButtonUp, wmLButtonDblClk, wmRButtonDown, wmRButtonUp, wmRButtonDblClk,
		wmMButtonDown, wmMButtonUp, wmMButtonDblClk:
		b := mouseButtons[m]
		x, y := w.point(lParam)
		if b.down {
			w.clicks = 1
			if b.twice {
				w.clicks = 2
			}
			setFocus(hwnd)
			pSetCapture.Call(hwnd)
			tab.MouseDown(x, y, b.button, w.clicks, keyModifiers())
		} else {
			pReleaseCapture.Call()
			tab.MouseUp(x, y, b.button, w.clicks, keyModifiers())
		}
		return 0
	case wmXButtonUp:
		// The mouse's back and forward buttons.
		if wParam>>16&0xffff == 1 {
			tab.Back()
		} else {
			tab.Forward()
		}
		return 1
	case wmMouseWheel, wmMouseHWheel:
		w.wheel(m, wParam, lParam)
		return 0
	case wmKeyDown:
		w.keyDown(int(wParam))
		return 0
	case wmKeyUp:
		w.keyUp(int(wParam))
		return 0
	case wmChar:
		w.char(uint16(wParam))
		return 0
	}
	return defWindowProc(hwnd, msg, wParam, lParam)
}

// point converts a mouse message's position to CSS px.
func (w *window) point(lParam uintptr) (x, y float64) {
	return float64(int16(lParam)) / w.scale, float64(int16(lParam>>16)) / w.scale
}

// wheel scrolls the page: a notch of the wheel is 100 CSS px.
func (w *window) wheel(msg uint32, wParam, lParam uintptr) {
	delta := float64(int16(wParam>>16)) / 120 * 100
	pt := point{int32(int16(lParam)), int32(int16(lParam >> 16))} // in screen coordinates
	pScreenToClient.Call(w.page, uintptr(unsafe.Pointer(&pt)))
	x, y := float64(pt.x)/w.scale, float64(pt.y)/w.scale
	if msg == wmMouseWheel {
		tab.Wheel(x, y, 0, -delta)
	} else {
		tab.Wheel(x, y, delta, 0)
	}
}

func (w *window) keyDown(vk int) {
	w.vk = vk
	mods := keyModifiers()
	if k, ok := winNamedKeys[vk]; ok {
		k.Modifiers = mods
		tab.Key(true, k)
		return
	}
	if mods&3 != 2 {
		return // the key types text: see char
	}
	// Ctrl without Alt types nothing.
	if vk == 'V' {
		if s := clipboardText(w.main); s != "" {
			tab.InsertText(s)
		}
		return
	}
	if k, ok := winShortcutKey(vk, mods); ok {
		w.typed[vk] = k
		tab.Key(true, k)
	}
}

func (w *window) keyUp(vk int) {
	if k, ok := winNamedKeys[vk]; ok {
		k.Modifiers = keyModifiers()
		tab.Key(false, k)
		return
	}
	if k, ok := w.typed[vk]; ok {
		delete(w.typed, vk)
		tab.Key(false, k)
	}
}

// char types text: WM_CHAR follows the WM_KEYDOWN of the key that typed it.
func (w *window) char(c uint16) {
	r := rune(c)
	switch {
	case utf16.IsSurrogate(r) && c < 0xdc00:
		w.surrogate = c
		return
	case utf16.IsSurrogate(r):
		r = utf16.DecodeRune(rune(w.surrogate), r)
	case r < 0x20 || r == 0x7f || r == ' ':
		return // control characters and Space, which keyDown sent
	}
	k := winCharKey(w.vk, string(r), keyModifiers())
	w.typed[w.vk] = k
	tab.Key(true, k)
}

// keyModifiers returns the modifier keys held down as Alt 1, Ctrl 2,
// Meta 4, Shift 8.
func keyModifiers() int {
	m := 0
	for _, k := range [...]struct{ vk, bit uintptr }{{vkMenu, 1}, {vkControl, 2}, {vkLWin, 4}, {vkRWin, 4}, {vkShift, 8}} {
		if s, _, _ := pGetKeyState.Call(k.vk); int16(s) < 0 {
			m |= int(k.bit)
		}
	}
	return m
}

// paint copies the frame to the page. BeginPaint clips the copy to the
// areas invalidated: those the frames changed, or that were uncovered.
func (w *window) paint(hwnd uintptr) {
	var ps paintStruct
	hdc, _, _ := pBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	var r rect
	pGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	w.mu.Lock()
	fw, fh := 0, 0
	if w.frame != nil {
		fw, fh = w.frameW, w.frameH
		bi := bitmapInfoHeader{width: int32(fw), height: -int32(fh), planes: 1, bitCount: 32}
		bi.size = uint32(unsafe.Sizeof(bi))
		pSetDIBitsToDevice.Call(hdc, 0, 0, uintptr(fw), uintptr(fh), 0, 0, 0, uintptr(fh),
			uintptr(unsafe.Pointer(&w.frame[0])), uintptr(unsafe.Pointer(&bi)), dibRGBColors)
	}
	w.mu.Unlock()
	// White where the frame doesn't reach, while a resize is being painted.
	white, _, _ := pGetStockObject.Call(whiteBrush)
	if int32(fw) < r.right {
		pFillRect.Call(hdc, uintptr(unsafe.Pointer(&rect{int32(fw), 0, r.right, r.bottom})), white)
	}
	if int32(fh) < r.bottom {
		pFillRect.Call(hdc, uintptr(unsafe.Pointer(&rect{0, int32(fh), min(int32(fw), r.right), r.bottom})), white)
	}
	pEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
}

func (w *window) showLocation() {
	w.mu.Lock()
	loc := w.loc
	w.loading = loc.Loading
	w.mu.Unlock()
	title := loc.Title
	if title == "" {
		title = loc.URL
	}
	if title == "" {
		title = "scout"
	}
	pSetWindowTextW.Call(w.main, uintptr(unsafe.Pointer(wstr(title))))
	// Don't overwrite what is being typed.
	if getFocus() != w.address {
		pSetWindowTextW.Call(w.address, uintptr(unsafe.Pointer(wstr(loc.URL))))
	}
	pEnableWindow.Call(w.back, bool2uintptr(loc.CanGoBack))
	pEnableWindow.Call(w.forward, bool2uintptr(loc.CanGoForward))
	w.updateCursor()
}

// cursors maps CSS cursors to Windows' own.
var cursors = map[string]uintptr{
	"pointer": idcHand, "text": idcIBeam, "crosshair": idcCross, "not-allowed": idcNo,
	"grab": idcSizeAll, "grabbing": idcSizeAll, "move": idcSizeAll, "wait": idcWait, "progress": idcAppStarting,
}

// updateCursor shows the page's cursor if the mouse is over the page.
func (w *window) updateCursor() {
	var pt point
	pGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	pScreenToClient.Call(w.page, uintptr(unsafe.Pointer(&pt)))
	var r rect
	pGetClientRect.Call(w.page, uintptr(unsafe.Pointer(&r)))
	if pt.x < 0 || pt.y < 0 || pt.x >= r.right || pt.y >= r.bottom {
		return
	}
	w.mu.Lock()
	id, ok := cursors[w.cursor]
	if !ok {
		id = idcArrow
		if w.loading {
			id = idcAppStarting
		}
	}
	w.mu.Unlock()
	pSetCursor.Call(loadCursor(id))
}

// ---------------------------------------------------------------------------
// Win32

var (
	// Known DLLs, which Windows loads from the system directory.
	user32   = syscall.NewLazyDLL("user32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	// Version 6, by the activation context of enableVisualStyles.
	comctl32 = syscall.NewLazyDLL("comctl32.dll")

	pBeginPaint                    = user32.NewProc("BeginPaint")
	pCloseClipboard                = user32.NewProc("CloseClipboard")
	pCreateWindowExW               = user32.NewProc("CreateWindowExW")
	pDefWindowProcW                = user32.NewProc("DefWindowProcW")
	pDestroyWindow                 = user32.NewProc("DestroyWindow")
	pDispatchMessageW              = user32.NewProc("DispatchMessageW")
	pEnableWindow                  = user32.NewProc("EnableWindow")
	pEndPaint                      = user32.NewProc("EndPaint")
	pFillRect                      = user32.NewProc("FillRect")
	pGetClientRect                 = user32.NewProc("GetClientRect")
	pGetClipboardData              = user32.NewProc("GetClipboardData")
	pGetCursorPos                  = user32.NewProc("GetCursorPos")
	pGetDpiForWindow               = user32.NewProc("GetDpiForWindow")
	pGetFocus                      = user32.NewProc("GetFocus")
	pGetKeyState                   = user32.NewProc("GetKeyState")
	pGetMessageW                   = user32.NewProc("GetMessageW")
	pGetWindowTextLengthW          = user32.NewProc("GetWindowTextLengthW")
	pGetWindowTextW                = user32.NewProc("GetWindowTextW")
	pInvalidateRect                = user32.NewProc("InvalidateRect")
	pLoadCursorW                   = user32.NewProc("LoadCursorW")
	pLoadIconW                     = user32.NewProc("LoadIconW")
	pMoveWindow                    = user32.NewProc("MoveWindow")
	pOpenClipboard                 = user32.NewProc("OpenClipboard")
	pPostMessageW                  = user32.NewProc("PostMessageW")
	pPostQuitMessage               = user32.NewProc("PostQuitMessage")
	pRegisterClassExW              = user32.NewProc("RegisterClassExW")
	pReleaseCapture                = user32.NewProc("ReleaseCapture")
	pScreenToClient                = user32.NewProc("ScreenToClient")
	pSendMessageW                  = user32.NewProc("SendMessageW")
	pSetCapture                    = user32.NewProc("SetCapture")
	pSetCursor                     = user32.NewProc("SetCursor")
	pSetFocus                      = user32.NewProc("SetFocus")
	pSetProcessDPIAware            = user32.NewProc("SetProcessDPIAware")
	pSetProcessDpiAwarenessContext = user32.NewProc("SetProcessDpiAwarenessContext")
	pSetWindowPos                  = user32.NewProc("SetWindowPos")
	pSetWindowTextW                = user32.NewProc("SetWindowTextW")
	pShowWindow                    = user32.NewProc("ShowWindow")
	pTranslateMessage              = user32.NewProc("TranslateMessage")

	pCreateFontW       = gdi32.NewProc("CreateFontW")
	pDeleteObject      = gdi32.NewProc("DeleteObject")
	pGetStockObject    = gdi32.NewProc("GetStockObject")
	pSetDIBitsToDevice = gdi32.NewProc("SetDIBitsToDevice")

	pActivateActCtx   = kernel32.NewProc("ActivateActCtx")
	pCreateActCtxW    = kernel32.NewProc("CreateActCtxW")
	pGetModuleHandleW = kernel32.NewProc("GetModuleHandleW")
	pGlobalLock       = kernel32.NewProc("GlobalLock")
	pGlobalUnlock     = kernel32.NewProc("GlobalUnlock")

	pInitCommonControlsEx = comctl32.NewProc("InitCommonControlsEx")
)

const (
	wmDestroy       = 0x0002
	wmSize          = 0x0005
	wmActivate      = 0x0006
	wmSetFocus      = 0x0007
	wmPaint         = 0x000f
	wmEraseBkgnd    = 0x0014
	wmSetCursor     = 0x0020
	wmGetMinMaxInfo = 0x0024
	wmSetFont       = 0x0030
	wmKeyDown       = 0x0100
	wmKeyUp         = 0x0101
	wmChar          = 0x0102
	wmSysKeyDown    = 0x0104
	wmCommand       = 0x0111
	wmMouseMove     = 0x0200
	wmLButtonDown   = 0x0201
	wmLButtonUp     = 0x0202
	wmLButtonDblClk = 0x0203
	wmRButtonDown   = 0x0204
	wmRButtonUp     = 0x0205
	wmRButtonDblClk = 0x0206
	wmMButtonDown   = 0x0207
	wmMButtonUp     = 0x0208
	wmMButtonDblClk = 0x0209
	wmMouseWheel    = 0x020a
	wmXButtonUp     = 0x020c
	wmMouseHWheel   = 0x020e
	wmDPIChanged    = 0x02e0
	wmApp           = 0x8000

	emSetSel       = 0x00b1
	emSetCueBanner = 0x1501

	mkLButton = 0x0001
	mkRButton = 0x0002
	mkMButton = 0x0010

	vkReturn         = 0x0d
	vkShift          = 0x10
	vkControl        = 0x11
	vkMenu           = 0x12
	vkEscape         = 0x1b
	vkLeft           = 0x25
	vkRight          = 0x27
	vkLWin           = 0x5b
	vkRWin           = 0x5c
	vkF5             = 0x74
	vkF6             = 0x75
	vkBrowserBack    = 0xa6
	vkBrowserForward = 0xa7

	csVRedraw          = 0x0001
	csHRedraw          = 0x0002
	csDblClks          = 0x0008
	wsOverlappedWindow = 0x00cf0000
	wsClipChildren     = 0x02000000
	wsChild            = 0x40000000
	wsVisible          = 0x10000000
	wsTabStop          = 0x00010000
	wsExClientEdge     = 0x00000200
	bsPushButton       = 0x0000
	esAutoHScroll      = 0x0080
	cwUseDefault       = 0x80000000
	swShowDefault      = 10
	swpNoMove          = 0x0002
	swpNoZOrder        = 0x0004
	swpNoActivate      = 0x0010
	colorBtnFace       = 15
	whiteBrush         = 0
	dibRGBColors       = 0
	htClient           = 1
	waInactive         = 0
	cfUnicodeText      = 13

	idcArrow       = 32512
	idcIBeam       = 32513
	idcWait        = 32514
	idcCross       = 32515
	idcSizeAll     = 32646
	idcNo          = 32648
	idcHand        = 32649
	idcAppStarting = 32650
	idiApplication = 32512

	dpiAwarenessPerMonitorV2 = ^uintptr(3) // (DPI_AWARENESS_CONTEXT)-4
	iccStandardClasses       = 0x4000
)

type point struct{ x, y int32 }

type rect struct{ left, top, right, bottom int32 }

type msg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
	private uint32
}

type wndClassEx struct {
	size       uint32
	style      uint32
	wndProc    uintptr
	clsExtra   int32
	wndExtra   int32
	instance   uintptr
	icon       uintptr
	cursor     uintptr
	background uintptr
	menuName   *uint16
	className  *uint16
	iconSm     uintptr
}

type paintStruct struct {
	hdc       uintptr
	erase     int32
	paint     rect
	restore   int32
	incUpdate int32
	reserved  [32]byte
}

type bitmapInfoHeader struct {
	size          uint32
	width         int32
	height        int32
	planes        uint16
	bitCount      uint16
	compression   uint32
	sizeImage     uint32
	xPelsPerMeter int32
	yPelsPerMeter int32
	clrUsed       uint32
	clrImportant  uint32
}

type minMaxInfo struct {
	reserved, maxSize, maxPosition, minTrackSize, maxTrackSize point
}

type actCtx struct {
	size         uint32
	flags        uint32
	source       *uint16
	architecture uint16
	langID       uint16
	assemblyDir  *uint16
	resourceName *uint16
	application  *uint16
	module       uintptr
}

type initCommonControlsEx struct{ size, icc uint32 }

// visualStylesManifest asks for version 6 of the common controls.
const visualStylesManifest = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <dependency>
    <dependentAssembly>
      <assemblyIdentity type="win32" name="Microsoft.Windows.Common-Controls" version="6.0.0.0"
        processorArchitecture="*" publicKeyToken="6595b64144ccf1df" language="*"/>
    </dependentAssembly>
  </dependency>
</assembly>
`

// enableVisualStyles gives the buttons and the address bar the look of
// current Windows. They need version 6 of the common controls, which an
// application asks for in its manifest. This one has no resources, so it
// activates the manifest from a temporary file.
func enableVisualStyles() {
	f, err := os.CreateTemp("", "scout-*.manifest")
	if err != nil {
		return
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(visualStylesManifest)
	if f.Close() != nil || err != nil {
		return
	}
	ctx := actCtx{source: wstr(f.Name())}
	ctx.size = uint32(unsafe.Sizeof(ctx))
	h, _, _ := pCreateActCtxW.Call(uintptr(unsafe.Pointer(&ctx)))
	if h == ^uintptr(0) {
		return
	}
	var cookie uintptr
	pActivateActCtx.Call(h, uintptr(unsafe.Pointer(&cookie)))
	if pInitCommonControlsEx.Find() == nil {
		icc := initCommonControlsEx{icc: iccStandardClasses}
		icc.size = uint32(unsafe.Sizeof(icc))
		pInitCommonControlsEx.Call(uintptr(unsafe.Pointer(&icc)))
	}
}

func registerClass(c *wndClassEx) error {
	c.size = uint32(unsafe.Sizeof(*c))
	if r, _, err := pRegisterClassExW.Call(uintptr(unsafe.Pointer(c))); r == 0 {
		return err
	}
	return nil
}

func createWindow(exStyle uintptr, class, title string, style, x, y, w, h, parent, id, instance uintptr) uintptr {
	r, _, _ := pCreateWindowExW.Call(exStyle, uintptr(unsafe.Pointer(wstr(class))), uintptr(unsafe.Pointer(wstr(title))),
		style, x, y, w, h, parent, id, instance, 0)
	return r
}

func lastError(what string) error {
	return &os.SyscallError{Syscall: what, Err: syscall.GetLastError()}
}

func defWindowProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	r, _, _ := pDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return r
}

func createFont(height uintptr, face string) uintptr {
	const fwNormal, defaultCharset, clearTypeQuality = 400, 1, 5
	// A negative height is the height of the characters, not of the cell.
	f, _, _ := pCreateFontW.Call(-height, 0, 0, 0, fwNormal, 0, 0, 0, defaultCharset, 0, 0, clearTypeQuality, 0,
		uintptr(unsafe.Pointer(wstr(face))))
	return f
}

func loadCursor(id uintptr) uintptr {
	c, _, _ := pLoadCursorW.Call(0, id)
	return c
}

func dpiOf(hwnd uintptr) uint32 {
	if pGetDpiForWindow.Find() == nil {
		if dpi, _, _ := pGetDpiForWindow.Call(hwnd); dpi != 0 {
			return uint32(dpi)
		}
	}
	return 96
}

func setFocus(hwnd uintptr) { pSetFocus.Call(hwnd) }

func getFocus() uintptr {
	h, _, _ := pGetFocus.Call()
	return h
}

func windowText(hwnd uintptr) string {
	n, _, _ := pGetWindowTextLengthW.Call(hwnd)
	buf := make([]uint16, n+1)
	pGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), n+1)
	return syscall.UTF16ToString(buf)
}

func clipboardText(owner uintptr) string {
	if r, _, _ := pOpenClipboard.Call(owner); r == 0 {
		return ""
	}
	defer pCloseClipboard.Call()
	h, _, _ := pGetClipboardData.Call(cfUnicodeText)
	if h == 0 {
		return ""
	}
	p, _, _ := pGlobalLock.Call(h)
	if p == 0 {
		return ""
	}
	defer pGlobalUnlock.Call(h)
	s := pointer(p)
	n := 0
	for *(*uint16)(unsafe.Add(s, 2*n)) != 0 {
		n++
	}
	return string(utf16.Decode(unsafe.Slice((*uint16)(s), n)))
}

// pointer converts an address Windows passed, of memory that Windows owns.
func pointer(p uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&p))
}

// wstr converts s to a NUL-terminated UTF-16 string.
func wstr(s string) *uint16 {
	return &utf16.Encode([]rune(s + "\x00"))[0]
}

func bool2uintptr(b bool) uintptr {
	if b {
		return 1
	}
	return 0
}
