package browser

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

const (
	chromeMacUA     = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	chromeAndroidUA = "Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36"
)

// fingerprintPage opens a page with opts on a local http server (a
// potentially trustworthy origin, like the https sites that probe).
func fingerprintPage(t *testing.T, opts Options) *Page {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(`<!doctype html><title>fp</title>`))
	}))
	t.Cleanup(srv.Close)
	b := New(opts)
	t.Cleanup(b.Close)
	p := b.NewPage()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, srv.URL+"/"); err != nil {
		t.Fatal(err)
	}
	return p
}

func expectEval(t *testing.T, p *Page, checks [][2]string) {
	t.Helper()
	for _, c := range checks {
		if g := eval(t, p, c[0]); g != c[1] {
			t.Errorf("%s = %q, want %q", c[0], g, c[1])
		}
	}
}

// TestFingerprintDesktop checks what fingerprinting scripts read in a
// desktop Chrome against what Chrome itself shows.
func TestFingerprintDesktop(t *testing.T) {
	p := fingerprintPage(t, Options{UserAgent: chromeMacUA})
	expectEval(t, p, [][2]string{
		// Media features follow the device profile.
		{`matchMedia('(hover: hover) and (any-hover: hover)').matches`, "true"},
		{`matchMedia('(pointer: fine) and (any-pointer: fine)').matches`, "true"},
		{`matchMedia('(pointer: coarse)').matches`, "false"},
		{`matchMedia('(resolution: ' + devicePixelRatio + 'dppx)').matches`, "true"},
		{`matchMedia('(-webkit-device-pixel-ratio: ' + devicePixelRatio + ')').matches`, "true"},
		{`matchMedia('(forced-colors: none) and (inverted-colors: none)').matches`, "true"},
		{`matchMedia('(color-gamut: srgb)').matches`, "true"},
		// The PDF viewer plugins of current Chrome.
		{`navigator.plugins.length + ',' + navigator.mimeTypes.length`, "5,2"},
		{`Array.from(navigator.plugins, p => p.name).join('|')`, "PDF Viewer|Chrome PDF Viewer|Chromium PDF Viewer|Microsoft Edge PDF Viewer|WebKit built-in PDF"},
		{`navigator.plugins[0].filename + ',' + navigator.plugins[0].length + ',' + navigator.plugins[0][0].type`, "internal-pdf-viewer,2,application/pdf"},
		{`navigator.mimeTypes['application/pdf'].enabledPlugin === navigator.plugins[0]`, "true"},
		{`navigator.plugins.namedItem('Chrome PDF Viewer') === navigator.plugins[1]`, "true"},
		{`Object.keys(navigator.plugins).join()`, "0,1,2,3,4"},
		{`navigator.pdfViewerEnabled`, "true"},
		// window.chrome.
		{`typeof chrome + ',' + typeof chrome.app + ',' + typeof chrome.loadTimes + ',' + typeof chrome.csi`, "object,object,function,function"},
		// configurable, as Chrome's ordinary Set makes it (stealth plugins
		// define it non-configurable)
		{`JSON.stringify(Object.getOwnPropertyDescriptor(window, 'chrome').configurable)`, "true"},
		// Navigator methods are data properties with V8's natives.
		{`typeof Object.getOwnPropertyDescriptor(Navigator.prototype, 'getGamepads').value`, "function"},
		{`navigator.getGamepads().length`, "4"},
		{`String(navigator.vibrate)`, "function vibrate() { [native code] }"},
		// Built-in functions read as V8's.
		{`String(Object.getOwnPropertyDescriptor(Navigator.prototype, 'plugins').get)`, "function get plugins() { [native code] }"},
		{`String(Intl.DateTimeFormat)`, "function DateTimeFormat() { [native code] }"},
		{`'prototype' in fetch`, "false"},
		{`(() => { try { new fetch(); return 'constructed' } catch (e) { return e.constructor.name } })()`, "TypeError"},
		{`new Intl.NumberFormat('en-US').format(1234.5)`, "1,234.5"},
		{`Intl.NumberFormat() instanceof Intl.NumberFormat`, "true"},
		{`(() => { try { Function.prototype.toString.call({}) } catch (e) { return e.message } })()`, "Function.prototype.toString requires that 'this' be a Function"},
		// The window's members are enumerable own properties in Chrome's
		// order; interfaces and ECMAScript globals are not enumerable.
		{`Object.keys(window).slice(0, 6).join()`, "window,self,document,name,location,customElements"},
		{`['fetch', 'atob', 'crypto', 'performance', 'onclick', 'speechSynthesis', 'locationbar'].every(k => Object.keys(window).includes(k))`, "true"},
		{`['Event', 'parseInt', 'console', 'WebKitMutationObserver', 'webkitURL', 'Math'].some(k => Object.keys(window).includes(k))`, "false"},
		{`Object.getOwnPropertyNames(Window.prototype).sort().join()`, "PERSISTENT,TEMPORARY,constructor"},
		{`String(Object.getOwnPropertyDescriptor(window, 'onclick').get)`, "function get onclick() { [native code] }"},
		{`[String(external), String(locationbar), locationbar.visible, String(speechSynthesis), speechSynthesis.getVoices().length, String(styleMedia)].join()`, "[object External],[object BarProp],true,[object SpeechSynthesis],0,[object StyleMedia]"},
		{`typeof navigator.getBattery + ',' + typeof navigator.webkitTemporaryStorage.queryUsageAndQuota + ',' + typeof showOpenFilePicker`, "function,function,function"},
		{`typeof SharedArrayBuffer + ',' + crossOriginIsolated`, "undefined,false"},
		// High-resolution time is coarsened to 100 µs, as in Chrome.
		{`[performance.now(), performance.timeOrigin].every(t => Math.abs(t * 10 - Math.round(t * 10)) < 1e-3)`, "true"},
	})
}

// TestFingerprintMobile checks the touch device profile of an Android Chrome.
func TestFingerprintMobile(t *testing.T) {
	p := fingerprintPage(t, Options{UserAgent: chromeAndroidUA})
	expectEval(t, p, [][2]string{
		{`matchMedia('(hover: none) and (pointer: coarse)').matches`, "true"},
		{`matchMedia('(resolution: ' + devicePixelRatio + 'dppx)').matches`, "true"},
		{`navigator.plugins.length + ',' + navigator.mimeTypes.length + ',' + navigator.pdfViewerEnabled`, "0,0,false"},
		{`typeof chrome + ',' + typeof chrome.app`, "object,undefined"},
	})
}

// TestTimeZone checks the emulated time zone across Date and Intl.
func TestTimeZone(t *testing.T) {
	p := fingerprintPage(t, Options{UserAgent: chromeMacUA, TimeZone: "Asia/Tokyo"})
	expectEval(t, p, [][2]string{
		{`new Date(0).toString()`, "Thu Jan 01 1970 09:00:00 GMT+0900 (Japan Standard Time)"},
		{`Intl.DateTimeFormat().resolvedOptions().timeZone`, "Asia/Tokyo"},
		{`new Date(0).getTimezoneOffset()`, "-540"},
		{`new Date(Date.UTC(2026, 6, 1, 12)).toLocaleString('en-US', {timeZone: 'America/New_York'})`, "7/1/2026, 8:00:00 AM"},
		{`(() => { try { new Intl.DateTimeFormat('en-US', {timeZone: 'Foo/Bar'}) } catch (e) { return String(e) } })()`, "RangeError: Invalid time zone specified: Foo/Bar"},
	})
	if err := p.SetTimeZone("Asia/Kolkata"); err != nil {
		t.Fatal(err)
	}
	if g := p.TimeZone(); g != "Asia/Calcutta" {
		t.Errorf("TimeZone() = %q", g)
	}
	expectEval(t, p, [][2]string{
		{`Intl.DateTimeFormat().resolvedOptions().timeZone`, "Asia/Calcutta"},
		{`new Date(0).getTimezoneOffset()`, "-330"},
		{`new Date(0).toString()`, "Thu Jan 01 1970 05:30:00 GMT+0530 (India Standard Time)"},
	})
	if err := p.SetTimeZone("Nowhere/Land"); err == nil {
		t.Error("SetTimeZone accepted an unknown zone")
	}
}

// TestCrossOriginIsolation checks that SharedArrayBuffer exists only in a
// document served with COOP same-origin and COEP require-corp.
func TestCrossOriginIsolation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/isolated" {
			w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
			w.Header().Set("Cross-Origin-Embedder-Policy", "require-corp")
		}
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(`<!doctype html><title>coi</title>`))
	}))
	defer srv.Close()
	b := New(Options{})
	defer b.Close()
	p := b.NewPage()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for path, want := range map[string]string{"/isolated": "function,true", "/plain": "undefined,false"} {
		if err := p.Navigate(ctx, srv.URL+path); err != nil {
			t.Fatal(err)
		}
		if g := eval(t, p, `typeof SharedArrayBuffer + ',' + crossOriginIsolated`); g != want {
			t.Errorf("%s: SharedArrayBuffer, crossOriginIsolated = %q, want %q", path, g, want)
		}
	}
}
