package browser

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/dop251/goja"
	"github.com/evanw/esbuild/pkg/api"
)

// ES modules on an engine without module support.
//
// A module without top-level await is converted to CommonJS by esbuild and
// run synchronously with a synchronous require. A module with top-level
// await is bundled by esbuild as ESM with every import external: the output
// then has a fixed shape (import statements at the top, one export clause at
// the end) that is rewritten into an async function taking an import
// helper. Imports are snapshots, not live bindings.

// transformModule returns runnable code and whether it is an async module.
func transformModule(src, name string, forceAsync bool) (string, bool, error) {
	if !forceAsync {
		cjs, err := transformScript(src, name, true)
		if err == nil {
			return rewriteDynamicImport(cjs), false, nil
		}
		if !strings.Contains(err.Error(), "Top-level await") {
			return "", false, err
		}
	}
	res := api.Build(api.BuildOptions{
		Stdin:     &api.StdinOptions{Contents: src, Sourcefile: name, Loader: api.LoaderJS},
		Bundle:    true,
		Format:    api.FormatESModule,
		External:  []string{"*"},
		Target:    api.ES2017,
		Supported: map[string]bool{"top-level-await": true, "bigint": true},
		Define:    map[string]string{"import.meta": "__panda_import_meta.meta"},
		Write:     false,
		LogLevel:  api.LogLevelSilent,
	})
	if len(res.Errors) > 0 {
		return "", false, fmt.Errorf("transform %s: %s", name, res.Errors[0].Text)
	}
	if len(res.OutputFiles) == 0 {
		return "", true, nil
	}
	// A module without import/export syntax runs from its own source text
	// (esbuild reprints it: Function.prototype.toString would change), when
	// goja can compile it.
	if !reModuleSyntax.MatchString(src) {
		if _, err := goja.Compile(name, "(async function(){'use strict';"+src+"\n})", false); err == nil {
			return src, true, nil
		}
	}
	body, err := esmToAsyncBody(string(res.OutputFiles[0].Contents))
	if err != nil {
		return "", false, fmt.Errorf("transform %s: %v", name, err)
	}
	return rewriteDynamicImport(body), true, nil
}

// reModuleSyntax finds what may be module syntax (import/export, import.meta,
// dynamic import()), conservatively: also in strings and comments.
var reModuleSyntax = regexp.MustCompile(`\b(?:import|export)\b`)

var (
	reSideImport = regexp.MustCompile(`^import\s*"((?:[^"\\]|\\.)*)";?$`)
	reFromImport = regexp.MustCompile(`(?s)^import\s+(.*?)\s+from\s*"((?:[^"\\]|\\.)*)";?$`)
	reExportStar = regexp.MustCompile(`^export\s*\*\s*(?:as\s+([\w$]+)\s+)?from\s*"((?:[^"\\]|\\.)*)";?$`)
	reStmtStart  = regexp.MustCompile(`^(import\s*[\w${*"]|export\s*[{*])`)
)

// esmToAsyncBody rewrites esbuild's normalized ESM output into the body of
// an async function(exports, __import, __export, __reexport).
func esmToAsyncBody(code string) (string, error) {
	lines := strings.Split(code, "\n")
	var head, out []string
	var exports []string
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if !reStmtStart.MatchString(line) {
			out = append(out, line)
			continue
		}
		// Gather a possibly multi-line statement.
		stmt := line
		start := i
		for !strings.HasSuffix(strings.TrimSpace(stmt), ";") && i+1 < len(lines) {
			i++
			stmt += "\n" + lines[i]
		}
		pad := strings.Repeat("\n", i-start)
		s := strings.TrimSpace(stmt)
		switch {
		case strings.HasPrefix(s, "export {") || strings.HasPrefix(s, "export{"):
			inner := s[strings.IndexByte(s, '{')+1 : strings.LastIndexByte(s, '}')]
			for _, item := range strings.Split(inner, ",") {
				item = strings.TrimSpace(item)
				if item == "" {
					continue
				}
				local, exported := item, item
				if l, e, ok := strings.Cut(item, " as "); ok {
					local, exported = strings.TrimSpace(l), strings.TrimSpace(e)
				}
				exports = append(exports, fmt.Sprintf("%q: () => %s", strings.Trim(exported, `"`), local))
			}
			out = append(out, pad)
		case reExportStar.MatchString(s):
			m := reExportStar.FindStringSubmatch(s)
			if m[1] != "" {
				exports = append(exports, fmt.Sprintf("%q: () => __ns_%s", m[1], m[1]))
				out = append(out, fmt.Sprintf("var __ns_%s = await __import(%q);", m[1], m[2])+pad)
			} else {
				out = append(out, fmt.Sprintf("__reexport(exports, await __import(%q));", m[2])+pad)
			}
		case reSideImport.MatchString(s):
			m := reSideImport.FindStringSubmatch(s)
			out = append(out, fmt.Sprintf("await __import(%q);", m[1])+pad)
		case reFromImport.MatchString(s):
			m := reFromImport.FindStringSubmatch(s)
			tmp := fmt.Sprintf("__imp%d", start)
			parts := []string{fmt.Sprintf("var %s = await __import(%q);", tmp, m[2])}
			clause := strings.TrimSpace(m[1])
			if !strings.HasPrefix(clause, "{") && !strings.HasPrefix(clause, "*") {
				def, rest, _ := strings.Cut(clause, ",")
				parts = append(parts, fmt.Sprintf("var %s = %s.default;", strings.TrimSpace(def), tmp))
				clause = strings.TrimSpace(rest)
			}
			if strings.HasPrefix(clause, "*") {
				ns := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(clause[1:]), "as"))
				parts = append(parts, fmt.Sprintf("var %s = %s;", ns, tmp))
			} else if strings.HasPrefix(clause, "{") {
				inner := clause[1:strings.LastIndexByte(clause, '}')]
				for _, item := range strings.Split(inner, ",") {
					item = strings.TrimSpace(item)
					if item == "" {
						continue
					}
					imported, local := item, item
					if a, b, ok := strings.Cut(item, " as "); ok {
						imported, local = strings.Trim(strings.TrimSpace(a), `"`), strings.TrimSpace(b)
					}
					parts = append(parts, fmt.Sprintf("var %s = %s[%q];", local, tmp, imported))
				}
			}
			out = append(out, strings.Join(parts, " ")+pad)
		default:
			return "", fmt.Errorf("unsupported module statement: %.80s", s)
		}
	}
	if len(exports) > 0 {
		head = append(head, "__export(exports, {"+strings.Join(exports, ", ")+"});")
	}
	return strings.Join(head, " ") + strings.Join(out, "\n"), nil
}

// rewriteDynamicImport replaces import(...) expressions with
// __panda_import(...). It skips strings, template text, comments and regular
// expression literals.
func rewriteDynamicImport(code string) string {
	if !strings.Contains(code, "import(") && !strings.Contains(code, "import (") {
		return code
	}
	var sb strings.Builder
	sb.Grow(len(code) + 64)
	n := len(code)
	// templateDepth tracks brace depth inside ${ } of template literals.
	var tmplStack []int
	braces := 0
	lastSig := byte(0) // last significant (non-space) char outside literals
	lastWord := ""
	regexAllowed := func() bool {
		switch lastSig {
		case 0, '(', ',', '=', ':', '[', '!', '&', '|', '?', '{', '}', ';', '+', '-', '*', '%', '<', '>', '~', '^':
			return true
		}
		switch lastWord {
		case "return", "typeof", "instanceof", "in", "of", "new", "delete", "void", "throw", "case", "do", "else", "yield", "await":
			return true
		}
		return false
	}
	isIdent := func(b byte) bool {
		return b == '_' || b == '$' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b >= 0x80
	}
	i := 0
	for i < n {
		ch := code[i]
		switch {
		case ch == '"' || ch == '\'':
			j := i + 1
			for j < n && code[j] != ch && code[j] != '\n' {
				if code[j] == '\\' {
					j++
				}
				j++
			}
			j = min(j+1, n)
			sb.WriteString(code[i:j])
			i = j
			lastSig, lastWord = ch, ""
			continue
		case ch == '`':
			sb.WriteByte('`')
			i = copyTemplate(&sb, code, i+1, &tmplStack, braces)
			lastSig, lastWord = '`', ""
			continue
		case ch == '/' && i+1 < n && code[i+1] == '/':
			j := strings.IndexByte(code[i:], '\n')
			if j < 0 {
				j = n - i
			}
			sb.WriteString(code[i : i+j])
			i += j
			continue
		case ch == '/' && i+1 < n && code[i+1] == '*':
			j := strings.Index(code[i+2:], "*/")
			end := n
			if j >= 0 {
				end = i + 2 + j + 2
			}
			sb.WriteString(code[i:end])
			i = end
			continue
		case ch == '/' && regexAllowed():
			j := i + 1
			inClass := false
			for j < n && code[j] != '\n' {
				c := code[j]
				if c == '\\' {
					j += 2
					continue
				}
				if c == '[' {
					inClass = true
				} else if c == ']' {
					inClass = false
				} else if c == '/' && !inClass {
					break
				}
				j++
			}
			j = min(j+1, n)
			for j < n && isIdent(code[j]) {
				j++
			}
			sb.WriteString(code[i:j])
			i = j
			lastSig, lastWord = 'r', ""
			continue
		case ch == '{':
			braces++
		case ch == '}':
			if len(tmplStack) > 0 && tmplStack[len(tmplStack)-1] == braces {
				tmplStack = tmplStack[:len(tmplStack)-1]
				sb.WriteByte('}')
				i = copyTemplate(&sb, code, i+1, &tmplStack, braces)
				lastSig, lastWord = '`', ""
				continue
			}
			braces--
		case isIdent(ch):
			j := i
			for j < n && isIdent(code[j]) {
				j++
			}
			word := code[i:j]
			prevDot := i > 0 && code[i-1] == '.'
			if word == "import" && !prevDot {
				k := j
				for k < n && (code[k] == ' ' || code[k] == '\t') {
					k++
				}
				if k < n && code[k] == '(' {
					sb.WriteString("__panda_import")
					i = j
					lastSig, lastWord = 't', word
					continue
				}
			}
			sb.WriteString(word)
			i = j
			lastSig, lastWord = 'w', word
			if ch >= '0' && ch <= '9' {
				lastWord = ""
			}
			continue
		}
		sb.WriteByte(ch)
		if ch != ' ' && ch != '\t' && ch != '\n' && ch != '\r' {
			lastSig, lastWord = ch, ""
		}
		i++
	}
	return sb.String()
}

// copyTemplate copies template text starting after a backtick (or after the
// closing brace of a substitution) up to the closing backtick or the next
// "${", pushing the brace depth for substitutions.
func copyTemplate(sb *strings.Builder, code string, i int, stack *[]int, braces int) int {
	n := len(code)
	j := i
	for j < n {
		c := code[j]
		if c == '\\' {
			j += 2
			continue
		}
		if c == '`' {
			sb.WriteString(code[i : j+1])
			return j + 1
		}
		if c == '$' && j+1 < n && code[j+1] == '{' {
			sb.WriteString(code[i : j+2])
			*stack = append(*stack, braces)
			return j + 2
		}
		j++
	}
	sb.WriteString(code[i:])
	return n
}

// ---------------------------------------------------------------------------

// moduleImport resolves and loads spec relative to base, returning a promise
// for its exports (dynamic import and the async module path).
func (c *Context) moduleImport(spec string, base *url.URL) goja.Value {
	vm := c.vm
	promise, resolve, reject := vm.NewPromise()
	if c.disposed { // a function outliving its realm (frames.go)
		if ctor, ok := goja.AssertConstructor(vm.Get("Error")); ok {
			if e, err := ctor(nil, vm.ToValue("Cannot import module from an inactive browsing context.")); err == nil {
				_ = reject(e)
			}
		}
		return vm.ToValue(promise)
	}
	target, err := c.resolveModuleSpecifier(spec, base)
	if err != nil {
		_ = reject(vm.NewTypeError(err.Error()))
		return vm.ToValue(promise)
	}
	key := target.String()
	settle := func(v goja.Value, err error) {
		if err == nil {
			_ = resolve(v)
		} else if ex, ok := err.(*goja.Exception); ok {
			_ = reject(ex.Value())
		} else {
			_ = reject(vm.NewGoError(err))
		}
	}
	// A module map hit still settles in a later task, as in browsers.
	if v, err, ok := c.moduleSettled(key); ok {
		c.page.post(func() {
			if !c.disposed {
				settle(v, err)
			}
		})
		return vm.ToValue(promise)
	}
	if p, ok := c.importsInFlight[key]; ok {
		c.page.post(func() {
			if !c.disposed {
				_ = resolve(p)
			}
		})
		return vm.ToValue(promise)
	}
	pv := vm.ToValue(promise)
	if c.importsInFlight == nil {
		c.importsInFlight = map[string]goja.Value{}
	}
	c.importsInFlight[key] = pv
	f := c.takeModuleSource(key)
	if f == nil {
		f = c.fetchScript(target)
	}
	go func() {
		<-f.done
		c.page.post(func() {
			if c.disposed {
				return
			}
			if f.err != nil {
				delete(c.importsInFlight, key)
				_ = reject(vm.NewTypeError(fmt.Sprintf("Failed to fetch dynamically imported module: %s", target)))
				return
			}
			c.loadModuleGraph(f.url, f.src, func() {
				delete(c.importsInFlight, key)
				// A static import may have evaluated it meanwhile.
				if v, err, ok := c.moduleSettled(key); ok {
					settle(v, err)
					return
				}
				settle(c.evalModule(key, f.url, f.src))
			})
		})
	}()
	return pv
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

// evalModule evaluates module code (once per key). It returns the exports
// object, or for an async module a promise resolving to it.
func (c *Context) evalModule(key string, u *url.URL, code string) (res goja.Value, err error) {
	if err, ok := c.moduleErrors[key]; ok {
		return nil, err // the module map keeps a module's error
	}
	if p, ok := c.modulePromises[key]; ok && c.modules[key] != nil {
		return p, nil
	}
	if m := c.modules[key]; m != nil {
		return m.Get("exports"), nil
	}
	defer func() {
		if err != nil {
			if c.moduleErrors == nil {
				c.moduleErrors = map[string]error{}
			}
			c.moduleErrors[key] = err
		}
	}()
	body, async, err := c.transformModuleCached(key, code, u, c.moduleDepsAsync(u, code, map[string]bool{key: true}))
	if err != nil {
		return nil, c.moduleSyntaxError(err)
	}
	vm := c.vm
	module := vm.NewObject()
	exports := vm.NewObject()
	_ = module.Set("exports", exports)
	c.modules[key] = module
	base := u
	importFn := vm.ToValue(func(call goja.FunctionCall) goja.Value {
		return c.moduleImport(argString(call, 0), base)
	})
	if !async {
		wrapper := "(function(exports, require, module, __panda_import_meta, __panda_import){" + body + "\n})"
		prg, err := c.page.b.compile(u.String(), wrapper, false)
		if err != nil {
			return nil, err
		}
		fnv, err := c.guard(func() (goja.Value, error) { return vm.RunProgram(prg) })
		if err != nil {
			return nil, err
		}
		fn, _ := goja.AssertFunction(fnv)
		_, err = c.guard(func() (goja.Value, error) {
			return fn(goja.Undefined(), exports, c.moduleRequire(base), module, c.importMeta(u), importFn)
		})
		if err != nil {
			return nil, err
		}
		return module.Get("exports"), nil
	}
	wrapper := "(async function(exports, __import, __export, __reexport, __panda_import_meta, __panda_import){'use strict';" + body + "\nreturn exports;\n})"
	prg, err := c.page.b.compile(u.String(), wrapper, false)
	if err != nil {
		return nil, err
	}
	fnv, err := c.guard(func() (goja.Value, error) { return vm.RunProgram(prg) })
	if err != nil {
		return nil, err
	}
	fn, _ := goja.AssertFunction(fnv)
	helpers, _ := vm.RunString(`({
		export(o, m) { for (const k in m) Object.defineProperty(o, k, { get: m[k], enumerable: true }); },
		reexport(o, src) { for (const k of Object.keys(src)) if (k !== 'default' && !(k in o)) Object.defineProperty(o, k, { get: () => src[k], enumerable: true }); },
	})`)
	h := helpers.ToObject(vm)
	p, err := c.guard(func() (goja.Value, error) {
		return fn(goja.Undefined(), exports, importFn, h.Get("export"), h.Get("reexport"), c.importMeta(u), importFn)
	})
	if err != nil {
		return nil, err
	}
	c.modulePromises[key] = p
	return p, nil
}

type moduleTransform struct {
	body  string
	async bool
	err   error
}

// transformModuleCached transforms a module's source once per (key, mode).
func (c *Context) transformModuleCached(key, code string, u *url.URL, forceAsync bool) (string, bool, error) {
	ck := key
	if forceAsync {
		ck = "async:" + key
	}
	if t, ok := c.moduleTransforms[ck]; ok {
		return t.body, t.async, t.err
	}
	body, async, err := transformModule(code, u.String(), forceAsync)
	if c.moduleTransforms == nil {
		c.moduleTransforms = map[string]moduleTransform{}
	}
	c.moduleTransforms[ck] = moduleTransform{body, async, err}
	return body, async, err
}

// moduleDepsAsync reports whether a static import of the module (code at
// u) is asynchronous (has top-level await, itself or through its imports):
// the importer must then await it, so it is evaluated as an async module.
func (c *Context) moduleDepsAsync(u *url.URL, code string, visiting map[string]bool) bool {
	for _, spec := range moduleDeps(code) {
		target, err := c.resolveModuleSpecifier(spec, u)
		if err != nil {
			continue
		}
		key := target.String()
		if visiting[key] {
			continue // a cycle
		}
		if _, ok := c.modulePromises[key]; ok {
			return true
		}
		if c.modules[key] != nil {
			continue
		}
		f := c.moduleSrc[key]
		if f == nil {
			continue
		}
		select {
		case <-f.done:
		default:
			continue
		}
		if f.err != nil {
			continue
		}
		visiting[key] = true
		_, async, err := c.transformModuleCached(key, f.src, f.url, false)
		if (err == nil && async) || c.moduleDepsAsync(f.url, f.src, visiting) {
			return true
		}
	}
	return false
}

// moduleSyntaxError turns a module transform (parse) error into a JS
// SyntaxError exception.
func (c *Context) moduleSyntaxError(err error) error {
	msg := err.Error()
	if i := strings.LastIndex(msg, ": "); i >= 0 && strings.HasPrefix(msg, "transform ") {
		msg = msg[i+2:]
	}
	thrower, rerr := c.vm.RunString("(m) => { throw new SyntaxError(m); }")
	if rerr != nil {
		return err
	}
	fn, ok := goja.AssertFunction(thrower)
	if !ok {
		return err
	}
	if _, jsErr := fn(goja.Undefined(), c.vm.ToValue(msg)); jsErr != nil {
		return jsErr
	}
	return err
}

// moduleSettled reports a module already in the module map: its error, or
// its exports (or evaluation promise).
func (c *Context) moduleSettled(key string) (goja.Value, error, bool) {
	if err, ok := c.moduleErrors[key]; ok {
		return nil, err, true
	}
	if p, ok := c.modulePromises[key]; ok {
		return p, nil, true
	}
	if m := c.modules[key]; m != nil {
		return m.Get("exports"), nil, true
	}
	return nil, nil, false
}

func (c *Context) moduleRequire(base *url.URL) goja.Value {
	vm := c.vm
	return vm.ToValue(func(call goja.FunctionCall) goja.Value {
		spec := argString(call, 0)
		target, err := c.resolveModuleSpecifier(spec, base)
		if err != nil {
			panic(vm.NewTypeError(err.Error()))
		}
		key := target.String()
		if err, ok := c.moduleErrors[key]; ok {
			if ex, ok := err.(*goja.Exception); ok {
				panic(ex.Value())
			}
			panic(vm.NewGoError(err))
		}
		if m := c.modules[key]; m != nil {
			return m.Get("exports")
		}
		f := c.takeModuleSource(key)
		if f == nil {
			f = c.fetchScript(target)
		}
		<-f.done
		if f.err != nil {
			panic(vm.NewTypeError(fmt.Sprintf("Failed to fetch module %s: %v", target, f.err)))
		}
		if _, err := c.evalModule(key, f.url, f.src); err != nil {
			if ex, ok := err.(*goja.Exception); ok {
				panic(ex.Value())
			}
			panic(vm.NewGoError(err))
		}
		return c.modules[key].Get("exports")
	})
}

// ---------------------------------------------------------------------------
// Module graph fetching: the static imports of a module are downloaded
// before it runs, while the event loop keeps going (timers, other scripts).

var staticImportRe = regexp.MustCompile(`(?m)(?:^|[;}\s])(?:import\s*(?:[\w$*{}\s,]+?\s*from\s*)?|export\s*(?:\*(?:\s*as\s+[\w$]+)?|\{[^}]*\})\s*from\s*)["']([^"'\n]+)["']`)

// moduleDeps lists the static import specifiers of module source code.
func moduleDeps(code string) []string {
	var out []string
	for _, m := range staticImportRe.FindAllStringSubmatch(code, -1) {
		out = append(out, m[1])
	}
	return out
}

// loadModuleGraph fetches every module statically imported (transitively)
// by code at base that isn't loaded yet, then calls then: synchronously when
// nothing needs downloading, else from a task once everything arrived.
func (c *Context) loadModuleGraph(base *url.URL, code string, then func()) {
	if c.moduleSrc == nil {
		c.moduleSrc = map[string]*scriptFetch{}
	}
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
			if c.modules[key] != nil || visited[key] {
				continue
			}
			visited[key] = true
			f := c.moduleSrc[key]
			if f == nil {
				f = c.fetchScript(target)
				c.moduleSrc[key] = f
			}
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

// takeModuleSource returns a module source fetched by loadModuleGraph.
func (c *Context) takeModuleSource(key string) *scriptFetch {
	return c.moduleSrc[key]
}

// importMeta builds a module's import.meta: its url, and resolve() bound to
// that url.
func (c *Context) importMeta(u *url.URL) goja.Value {
	// import.meta is created on first use (it compiles to
	// __panda_import_meta.meta): a module function first using it after
	// its realm is gone gets an empty object, as in browsers.
	vm := c.vm
	holder := vm.NewObject()
	var meta *goja.Object
	get := vm.ToValue(func(goja.FunctionCall) goja.Value {
		if meta != nil {
			return meta
		}
		meta = vm.NewObject()
		_ = meta.SetPrototype(nil)
		if c.disposed {
			return meta
		}
		_ = meta.Set("url", u.String())
		resolve := vm.ToValue(func(call goja.FunctionCall) goja.Value {
			target, err := c.resolveModuleSpecifier(call.Argument(0).String(), u)
			if err != nil {
				panic(vm.NewTypeError(err.Error()))
			}
			return vm.ToValue(target.String())
		})
		_ = meta.Set("resolve", resolve)
		return meta
	})
	_ = holder.DefineAccessorProperty("meta", get, nil, goja.FLAG_FALSE, goja.FLAG_FALSE)
	return holder
}
