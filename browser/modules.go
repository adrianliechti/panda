package browser

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"panda/js"
)

// ES modules run natively in the engine. The engine's module fetcher
// (Page.jsRuntime installs fetchModule) resolves specifiers against the
// referrer and the document's import map, and downloads sources through
// the page's network stack: synchronously when loadModuleGraph prefetched
// them, else from a task once they arrive. Module maps are per realm.

// inlineModuleTag marks the URL fragment that makes an inline module's
// name unique (runModule); import.meta.url leaves it out.
const inlineModuleTag = "panda-inline-"

// fetchModule implements js.ModuleFetcher.
func (p *Page) fetchModule(re *js.Realm, specifier, referrer string, done func(name, src string, err error)) {
	c := ctxOf(re)
	if c == nil || c.disposed {
		done("", "", js.Errorf("Cannot import module from an inactive browsing context."))
		return
	}
	base := c.baseURL()
	if referrer != "" {
		if u, err := url.Parse(referrer); err == nil {
			base = u
		}
	}
	target, err := c.resolveModuleSpecifier(specifier, base)
	if err != nil {
		done("", "", js.TypeError("%s", err.Error()))
		return
	}
	f := c.moduleSource(target)
	finish := func() {
		if f.err != nil {
			done("", "", js.TypeError("Failed to fetch dynamically imported module: %s", target))
			return
		}
		done(f.url.String(), f.src, nil)
	}
	// Prefetched (a module script's static graph): link it now. import()
	// already runs in a task of its own (importScheduler).
	select {
	case <-f.done:
		finish()
		return
	default:
	}
	go func() {
		<-f.done
		c.page.post(func() {
			if c.disposed {
				return
			}
			_, _ = c.guard(func() (js.Value, error) {
				finish()
				return js.Undefined, nil
			})
		})
	}()
}

// moduleSource returns the (pending) download of the module at u, shared by
// every import of it in this realm.
func (c *Context) moduleSource(u *url.URL) *scriptFetch {
	if c.moduleSrc == nil {
		c.moduleSrc = map[string]*scriptFetch{}
	}
	key := u.String()
	f := c.moduleSrc[key]
	if f == nil {
		f = c.fetchScript(u)
		c.moduleSrc[key] = f
	}
	return f
}

// importScheduler runs an import() from a task of its own: even a module
// map hit settles in a later task, as in browsers.
func (p *Page) importScheduler(re *js.Realm, cont func()) {
	c := ctxOf(re)
	if c == nil {
		cont()
		return
	}
	p.post(func() {
		if c.disposed {
			// The fetcher rejects it ("inactive browsing context").
			cont()
			return
		}
		_, _ = c.guard(func() (js.Value, error) {
			cont()
			return js.Undefined, nil
		})
	})
}

// importMetaHook implements the engine's import.meta hook: url (preset by
// the engine) and resolve().
func (p *Page) importMetaHook(module string, meta *js.Object) {
	c := p.currentContext()
	if c == nil {
		return
	}
	if c.disposed {
		// First used after its realm is gone: an empty object, as in
		// browsers.
		_ = meta.Delete("url")
		return
	}
	name := module
	if i := strings.Index(name, "#"+inlineModuleTag); i >= 0 {
		name = name[:i]
		_ = meta.Set("url", js.Str(name))
	}
	u, err := url.Parse(name)
	if err != nil {
		u = c.url
	}
	_ = meta.Set("resolve", newFn(c.realm, "resolve", func(call *js.Call) (js.Value, error) {
		target, err := c.resolveModuleSpecifier(call.String(0), u)
		if err != nil {
			return js.Undefined, js.TypeError("%s", err.Error())
		}
		return js.Str(target.String()), nil
	}))
}

func (c *Context) resolveModuleSpecifier(spec string, base *url.URL) (*url.URL, error) {
	ref, err := url.Parse(spec)
	if err != nil {
		return nil, fmt.Errorf("bad module specifier %q", spec)
	}
	if !strings.HasPrefix(spec, ".") && !strings.HasPrefix(spec, "/") && ref.Scheme == "" {
		mapped := ""
		if !c.disposed { // the import map goes with the realm
			mapped = c.importMap(spec)
		}
		if mapped == "" {
			return nil, fmt.Errorf("Failed to resolve module specifier %q. Relative references must start with either \"/\", \"./\", or \"../\".", spec)
		}
		ref, _ = url.Parse(mapped)
	}
	return base.ResolveReference(ref), nil
}

// ---------------------------------------------------------------------------
// Module graph prefetching: the static imports of a module are downloaded
// before it runs, while the event loop keeps going (timers, other scripts),
// so that the engine then links the graph synchronously.

var staticImportRe = regexp.MustCompile(`(?m)(?:^|[;}\s])(?:import\s*(?:[\w$*{}\s,]+?\s*from\s*)?|export\s*(?:\*(?:\s*as\s+[\w$]+)?|\{[^}]*\})\s*from\s*)["']([^"'\n]+)["']`)

// moduleDeps lists the static import specifiers of module source code (a
// cheap scan; the engine does the real parse).
func moduleDeps(code string) []string {
	var out []string
	for _, m := range staticImportRe.FindAllStringSubmatch(code, -1) {
		out = append(out, m[1])
	}
	return out
}

// loadModuleGraph fetches every module statically imported (transitively)
// by code at base, then calls then: synchronously when nothing needs
// downloading, else from a task once everything arrived.
func (c *Context) loadModuleGraph(base *url.URL, code string, then func()) {
	pending := 0
	finished := false
	visited := map[string]bool{}
	var visit func(base *url.URL, code string)
	done := func() {
		if pending == 0 && !finished {
			finished = true
			then()
		}
	}
	visit = func(base *url.URL, code string) {
		for _, spec := range moduleDeps(code) {
			target, err := c.resolveModuleSpecifier(spec, base)
			if err != nil {
				continue // reported when the module is linked
			}
			key := target.String()
			if visited[key] {
				continue
			}
			visited[key] = true
			f := c.moduleSource(target)
			select {
			case <-f.done:
				if f.err == nil {
					visit(f.url, f.src)
				}
				continue
			default:
			}
			pending++
			go func() {
				<-f.done
				c.page.post(func() {
					pending--
					if c.disposed {
						return
					}
					if f.err == nil {
						visit(f.url, f.src)
					}
					done()
				})
			}()
		}
	}
	visit(base, code)
	done()
}
