package browser

import (
	_ "embed"
	"fmt"

	"github.com/dop251/goja"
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
)

type polyfillFile struct {
	name string
	prg  *goja.Program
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
		{"navigation.js", navigationSource}, // navigation.go
		{"worker.js", workerSource},         // last: reshapes a worker realm's global
	} {
		p, err := goja.Compile("panda:"+f.name, f.src, true)
		if err != nil {
			panic(fmt.Sprintf("%s: %v", f.name, err))
		}
		out = append(out, polyfillFile{f.name, p})
	}
	return out
}()

// runPolyfill installs the JavaScript part of the platform (URL, fetch,
// Blob, observers, ...). Each file receives the native helper object.
func (c *Context) runPolyfill() {
	c.installEventParents()
	c.installWebAPIHelpers(c.native)
	c.installClipboardNatives(c.native)
	c.installWorkerNatives(c.native)
	c.installNavigationNatives(c.native) // navigation.go
	for _, f := range polyfillPrograms {
		fn, err := c.vm.RunProgram(f.prg)
		if err != nil {
			panic(fmt.Sprintf("%s: %v", f.name, err))
		}
		call, ok := goja.AssertFunction(fn)
		if !ok {
			panic(f.name + ": not a function")
		}
		if _, err := call(goja.Undefined(), c.native); err != nil {
			panic(fmt.Sprintf("%s: %v", f.name, err))
		}
	}
}
