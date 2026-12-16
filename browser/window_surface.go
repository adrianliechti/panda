package browser

import (
	"net/http"
	"strings"

	"panda/js"
)

// The global object's own properties as Chrome shows them, which scripts
// that fingerprint the browser enumerate (Object.keys(window)).

// esGlobals are the global's ECMAScript-defined and namespace properties
// with lowercase names: not enumerable, unlike the window's WebIDL members.
var esGlobals = map[string]bool{
	"globalThis": true, "undefined": true, "eval": true, "isFinite": true, "isNaN": true,
	"parseFloat": true, "parseInt": true, "decodeURI": true, "decodeURIComponent": true,
	"encodeURI": true, "encodeURIComponent": true, "escape": true, "unescape": true,
	"console": true, "offscreenBuffering": true,
}

// arrangeGlobal gives the global object the attributes of a [Global]
// interface (WebIDL §3.7.2): its attributes and operations are enumerable
// own properties, while interface objects (Event, webkitURL), namespaces
// (CSS, console) and the ECMAScript globals are not. It also takes away
// SharedArrayBuffer unless the realm is cross-origin isolated, as
// browsers do since Spectre.
func (c *Context) arrangeGlobal() {
	g := c.window
	if !c.isolated {
		_ = g.Delete("SharedArrayBuffer")
	}
	g.SetEnumerable(func(key string, v js.Value, cur bool) bool {
		if key == "" {
			return cur
		}
		switch ch := key[0]; {
		case ch >= 'A' && ch <= 'Z':
			return false
		case ch < 'a' || ch > 'z':
			return cur // not a platform name
		case esGlobals[key]:
			return false
		}
		if o := v.Object(); o != nil && o.IsConstructor() {
			return false // an interface object under a legacy name (webkitURL)
		}
		return true
	})
	if c.worker != nil {
		return
	}
	// Chrome's members first, in its order; the rest keep theirs.
	n := len(chromeWindowOrder)
	pos := 0
	g.SortOwn(func(key string) int {
		pos++
		if i, ok := chromeWindowOrder[key]; ok {
			return i
		}
		return n + pos
	})
}

// isolationHeaders reports whether a document response asks for the
// opener and embedder policies that make it cross-origin isolated.
func isolationHeaders(h http.Header) (coop, coep bool) {
	token := func(name string) string {
		v, _, _ := strings.Cut(h.Get(name), ";")
		return strings.ToLower(strings.TrimSpace(v))
	}
	coop = token("Cross-Origin-Opener-Policy") == "same-origin"
	switch token("Cross-Origin-Embedder-Policy") {
	case "require-corp", "credentialless":
		coep = true
	}
	return coop, coep
}

// chromeWindowOrder is the order of the window's enumerable members in
// Chrome (WebIDL order of Window and its partial interfaces), which
// Object.keys(window) follows.
var chromeWindowOrder = func() map[string]int {
	m := map[string]int{}
	for i, k := range strings.Fields(
		"window self document name location customElements history navigation " +
			"locationbar menubar personalbar scrollbars statusbar toolbar status " +
			"closed frames length top opener parent frameElement navigator origin " +
			"external screen innerWidth innerHeight scrollX pageXOffset scrollY " +
			"pageYOffset visualViewport screenX screenY outerWidth outerHeight " +
			"devicePixelRatio onpagereveal event clientInformation screenLeft " +
			"screenTop styleMedia onsearch onappinstalled onbeforeinstallprompt " +
			"onabort onbeforeinput onbeforematch onbeforetoggle onblur oncancel " +
			"oncanplay oncanplaythrough onchange onclick onclose oncommand " +
			"oncontentvisibilityautostatechange oncontextlost oncontextmenu " +
			"oncontextrestored oncuechange ondblclick ondrag ondragend ondragenter " +
			"ondragleave ondragover ondragstart ondrop ondurationchange onemptied " +
			"onended onerror onfocus onformdata oninput oninvalid onkeydown " +
			"onkeypress onkeyup onload onloadeddata onloadedmetadata onloadstart " +
			"onmousedown onmouseenter onmouseleave onmousemove onmouseout onmouseover " +
			"onmouseup onmousewheel onpause onplay onplaying onprogress onratechange " +
			"onreset onresize onscroll onscrollend onsecuritypolicyviolation onseeked " +
			"onseeking onselect onslotchange onstalled onsubmit onsuspend " +
			"ontimeupdate ontoggle onvolumechange onwaiting onwebkitanimationend " +
			"onwebkitanimationiteration onwebkitanimationstart onwebkittransitionend " +
			"onwheel onauxclick ongotpointercapture onlostpointercapture " +
			"onpointerdown onpointermove onpointerup onpointercancel onpointerover " +
			"onpointerout onpointerenter onpointerleave onselectstart " +
			"onselectionchange onanimationcancel onanimationend onanimationiteration " +
			"onanimationstart ontransitionrun ontransitionstart ontransitionend " +
			"ontransitioncancel onbeforexrselect onafterprint onbeforeprint " +
			"onbeforeunload onhashchange onlanguagechange onmessage onmessageerror " +
			"onoffline ononline onpagehide onpageshow onpopstate onrejectionhandled " +
			"onstorage onunhandledrejection onunload isSecureContext " +
			"crossOriginIsolated scheduler performance trustedTypes crypto indexedDB " +
			"localStorage sessionStorage alert atob blur btoa cancelAnimationFrame " +
			"cancelIdleCallback captureEvents clearInterval clearTimeout close " +
			"confirm createImageBitmap fetch find focus getComputedStyle getSelection " +
			"matchMedia moveBy moveTo open postMessage print prompt queueMicrotask " +
			"releaseEvents reportError requestAnimationFrame requestIdleCallback " +
			"resizeBy resizeTo scroll scrollBy scrollTo setInterval setTimeout stop " +
			"structuredClone webkitCancelAnimationFrame webkitRequestAnimationFrame " +
			"crashReport cookieStore ondevicemotion ondeviceorientation " +
			"ondeviceorientationabsolute onpointerrawupdate caches " +
			"documentPictureInPicture fetchLater getScreenDetails queryLocalFonts " +
			"showDirectoryPicker showOpenFilePicker showSaveFilePicker " +
			"originAgentCluster viewport onpageswap credentialless fence launchQueue " +
			"speechSynthesis oninstallresult onscrollsnapchange onscrollsnapchanging " +
			"ongamepadconnected ongamepaddisconnected requestResize " +
			"webkitRequestFileSystem webkitResolveLocalFileSystemURL ") {
		m[k] = i
	}
	return m
}()
