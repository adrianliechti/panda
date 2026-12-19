package browser

import (
	_ "embed"
	"fmt"

	"golang.org/x/text/language"
	"golang.org/x/text/language/display"

	"github.com/adrianliechti/scout/internal/grapheme"
	"github.com/adrianliechti/scout/js"
)

// The JavaScript part of the platform is split by area. Each file is a
// function expression called with the native helper object N, in this order.
var (
	//go:embed polyfill.js
	polyfillSource string
	//go:embed webcrypto.js
	webcryptoSource string
	//go:embed idb.js
	idbSource string
	//go:embed urlpattern.js
	urlpatternSource string
	//go:embed streams.js
	streamsSource string
	//go:embed geometry.js
	geometrySource string
	//go:embed fetch.js
	fetchSource string
	//go:embed xhr.js
	xhrSource string
	//go:embed net.js
	netSource string
	//go:embed perf.js
	perfSource string
	//go:embed observers.js
	observersSource string
	//go:embed navapis.js
	navapisSource string
	//go:embed cache.js
	cacheSource string
	//go:embed media.js
	mediaSource string
	//go:embed canvas.js
	canvasSource string
	//go:embed clipboard.js
	clipboardSource string
	//go:embed webapis.js
	webapisSource string
	//go:embed dom.js
	domPolyfillSource string
	//go:embed cssom.js
	cssomPolyfillSource string
	//go:embed worker.js
	workerSource string
	//go:embed serviceworker.js
	serviceWorkerSource string
	//go:embed opfs.js
	opfsSource string
	//go:embed wasm.js
	wasmSource string
)

type polyfillFile struct {
	name string
	prg  *js.Script
}

var polyfillPrograms = func() []polyfillFile {
	var out []polyfillFile
	for _, f := range []struct{ name, src string }{
		{"polyfill.js", polyfillSource},
		{"webcrypto.js", webcryptoSource},
		{"idb.js", idbSource},
		{"urlpattern.js", urlpatternSource},
		{"streams.js", streamsSource},
		{"geometry.js", geometrySource},
		{"fetch.js", fetchSource},
		{"xhr.js", xhrSource},
		{"net.js", netSource},
		{"perf.js", perfSource},
		{"observers.js", observersSource},
		{"navapis.js", navapisSource},
		{"cache.js", cacheSource},
		{"media.js", mediaSource},
		{"canvas.js", canvasSource},
		{"clipboard.js", clipboardSource},
		{"webapis.js", webapisSource},
		{"dom.js", domPolyfillSource},
		{"cssom.js", cssomPolyfillSource},
		{"svg.js", svgSource},
		{"navigation.js", navigationSource},       // navigation.go
		{"worker.js", workerSource},               // reshapes a worker realm's global
		{"serviceworker.js", serviceWorkerSource}, // after worker.js too
		{"opfs.js", opfsSource},                   // after worker.js: it needs the shaped worker globals
		{"wasm.js", wasmSource},                   // wasm.go
		{"idl.js", idlFixupSource},                // last: WebIDL shape of the interfaces above
	} {
		p, err := js.CompileBuiltin("scout:"+f.name, f.src)
		if err != nil {
			panic(fmt.Sprintf("%s: %v", f.name, err))
		}
		out = append(out, polyfillFile{f.name, p})
	}
	return out
}()

// idlFixupSource gives the interfaces defined with JavaScript class syntax
// the property attributes of WebIDL: their attributes and operations,
// static ones included, are enumerable (class members are not).
const idlFixupSource = `(function () {
  'use strict';
  const G = globalThis;
  const fnToString = Function.prototype.toString;
  const enumerate = (obj, skip) => {
    for (const k of Object.getOwnPropertyNames(obj)) {
      if (skip.has(k)) continue;
      const d = Object.getOwnPropertyDescriptor(obj, k);
      if (d.enumerable || !d.configurable) continue;
      d.enumerable = true;
      Object.defineProperty(obj, k, d);
    }
  };
  const protoSkip = new Set(['constructor']);
  const staticSkip = new Set(['length', 'name', 'prototype']);
  for (const k of Object.getOwnPropertyNames(G)) {
    if (!/^[A-Z]/.test(k)) continue;
    const v = Object.getOwnPropertyDescriptor(G, k).value;
    if (typeof v !== 'function' || !v.prototype) continue;
    let src;
    try { src = fnToString.call(v); } catch (e) { continue; }
    if (!src.startsWith('class')) continue;
    enumerate(v.prototype, protoSkip);
    enumerate(v, staticSkip);
  }
})`

// runPolyfill installs the JavaScript part of the platform (URL, fetch,
// Blob, observers, ...). Each file receives the native helper object.
func (c *Context) runPolyfill() {
	c.installEventParents()
	c.installWebAPIHelpers(c.native)
	c.installClipboardNatives(c.native)
	c.installWorkerNatives(c.native)
	c.installStorageNatives(c.native)       // storage_natives.go
	c.installServiceWorkerNatives(c.native) // serviceworker_natives.go
	c.installWasmNatives(c.native)          // wasm_natives.go
	c.installNavigationNatives(c.native)    // navigation.go
	c.installTimeZoneNatives(c.native)      // timezone.go
	_ = c.native.Set("languageName", newFn(c.realm, "languageName", languageName))
	_ = c.native.Set("graphemes", newFn(c.realm, "graphemes", func(call *js.Call) (js.Value, error) {
		var parts []js.Value
		for s := call.String(0); s != ""; {
			n := grapheme.Next(s)
			parts = append(parts, js.Str(s[:n]))
			s = s[n:]
		}
		return c.realm.NewArrayOf(parts).Value(), nil
	}))
	c.installCustomStateNatives(c.native) // internals.go
	for _, f := range polyfillPrograms {
		fn, err := c.realm.Run(f.prg)
		if err != nil {
			panic(fmt.Sprintf("%s: %v", f.name, err))
		}
		call, ok := assertFunction(fn)
		if !ok {
			panic(f.name + ": not a function")
		}
		if _, err := call(js.Undefined, c.native.Value()); err != nil {
			panic(fmt.Sprintf("%s: %v", f.name, err))
		}
	}
}

// languageName looks up an Intl.DisplayNames language tag in the requested
// locale, including names for regional varieties and scripts.
func languageName(call *js.Call) (js.Value, error) {
	tag, err := language.Parse(call.String(1))
	if err != nil {
		return js.Undefined, nil
	}
	names := display.Tags(language.Make(call.String(0)))
	if names == nil {
		names = display.Tags(language.English)
	}
	if name := names.Name(tag); name != "" {
		return js.Str(name), nil
	}
	return js.Undefined, nil
}
