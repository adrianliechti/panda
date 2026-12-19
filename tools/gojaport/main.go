//go:build ignore

// Command gojaport translates scout's Go code from the goja JavaScript
// engine to scout/js. It type-checks goja-era sources and rewrites the
// repetitive patterns (see browser/ENGINE.md for the list and for the
// patterns left to hand fixes):
//
//	go run ./tools/gojaport -src /path/to/goja-era/checkout -dst . browser cdp agent ax
//
// Natives (func(goja.FunctionCall) goja.Value) become js.Func values that
// return (js.Value, error); getters and setters passed to the class layer
// return errors too; panic(vm.NewTypeError(...)) and c.throwType/throwDOM
// statements inside natives become return statements. Values are converted
// by their static type (vm.ToValue(s) -> js.Str(s), ...).
//
// The output is gofmt'ed. Lines the tool cannot translate are left in goja
// form (or use the GOJAPORT_* placeholders) so that they fail to compile.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"go/ast"
	"go/format"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const gojaPath = "github.com/dop251/goja"

func main() {
	src := flag.String("src", "", "root of the goja-era module checkout")
	dst := flag.String("dst", ".", "root of the output module")
	only := flag.String("files", "", "comma-separated file base names to write (default: all)")
	stats := flag.Bool("stats", false, "print per-file rewrite counts")
	flag.Parse()
	if *src == "" || flag.NArg() == 0 {
		fmt.Fprintln(os.Stderr, "usage: gojaport -src DIR [-dst DIR] [-files a.go,b.go] pkgdir...")
		os.Exit(2)
	}
	srcAbs, err := filepath.Abs(*src)
	check(err)
	dstAbs, err := filepath.Abs(*dst)
	check(err)
	check(os.Chdir(srcAbs)) // the importer resolves packages from here
	keep := map[string]bool{}
	for _, f := range strings.Split(*only, ",") {
		if f != "" {
			keep[f] = true
		}
	}
	total := map[string]int{}
	for _, dir := range flag.Args() {
		p := &porter{fset: token.NewFileSet(), stats: map[string]int{}}
		p.load(filepath.Join(srcAbs, dir))
		for _, f := range p.files {
			name := filepath.Base(p.fset.Position(f.Pos()).Filename)
			if len(keep) > 0 && !keep[name] {
				continue
			}
			if !p.importsGoja(f) {
				continue
			}
			out := p.rewriteFile(f)
			check(os.WriteFile(filepath.Join(dstAbs, dir, name), out, 0o644))
		}
		if *stats {
			for k, v := range p.stats {
				total[k] += v
			}
		}
	}
	if *stats {
		keys := make([]string, 0, len(total))
		n := 0
		for k, v := range total {
			keys = append(keys, k)
			n += v
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Printf("%6d %s\n", total[k], k)
		}
		fmt.Printf("%6d total rewrites\n", n)
	}
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "gojaport:", err)
		os.Exit(1)
	}
}

type porter struct {
	fset  *token.FileSet
	files []*ast.File
	info  *types.Info
	pkg   *types.Package
	stats map[string]int
}

func (p *porter) load(dir string) {
	matches, err := filepath.Glob(filepath.Join(dir, "*.go"))
	check(err)
	pkgName := ""
	var files []*ast.File
	for _, m := range matches {
		f, err := parser.ParseFile(p.fset, m, nil, parser.ParseComments)
		check(err)
		if strings.HasSuffix(f.Name.Name, "_test") {
			continue // external test package
		}
		if pkgName == "" {
			pkgName = f.Name.Name
		}
		files = append(files, f)
	}
	p.files = files
	p.info = &types.Info{
		Types:  map[ast.Expr]types.TypeAndValue{},
		Defs:   map[*ast.Ident]types.Object{},
		Uses:   map[*ast.Ident]types.Object{},
		Scopes: map[ast.Node]*types.Scope{},
	}
	conf := types.Config{Importer: importer.ForCompiler(p.fset, "source", nil), Error: func(err error) {
		fmt.Fprintln(os.Stderr, "typecheck:", err)
	}}
	p.pkg, _ = conf.Check(pkgName, p.fset, files, p.info)
}

func (p *porter) importsGoja(f *ast.File) bool {
	for _, im := range f.Imports {
		if strings.Trim(im.Path.Value, `"`) == gojaPath {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// type predicates

func gojaNamed(t types.Type, name string) bool {
	n, ok := t.(*types.Named)
	if !ok || n.Obj().Pkg() == nil {
		return false
	}
	return n.Obj().Pkg().Path() == gojaPath && n.Obj().Name() == name
}

func gojaPtr(t types.Type, name string) bool {
	if pt, ok := t.(*types.Pointer); ok {
		return gojaNamed(pt.Elem(), name)
	}
	return false
}

func isValue(t types.Type) bool    { return t != nil && gojaNamed(t, "Value") }
func isObj(t types.Type) bool      { return t != nil && gojaPtr(t, "Object") }
func isRuntime(t types.Type) bool  { return t != nil && gojaPtr(t, "Runtime") }
func isFnCall(t types.Type) bool   { return t != nil && gojaNamed(t, "FunctionCall") }
func isCtorCall(t types.Type) bool { return t != nil && gojaNamed(t, "ConstructorCall") }
func isPromise(t types.Type) bool  { return t != nil && gojaPtr(t, "Promise") }

func isUntypedNil(t types.Type) bool {
	b, ok := t.(*types.Basic)
	return ok && b.Kind() == types.UntypedNil
}

// isLocalNamed reports a named type of the package being ported.
func (p *porter) isLocalNamed(t types.Type, name string) bool {
	if pt, ok := t.(*types.Pointer); ok {
		t = pt.Elem()
	}
	n, ok := t.(*types.Named)
	return ok && n.Obj().Pkg() == p.pkg && n.Obj().Name() == name
}

// isResolveFunc reports the type of goja's promise resolving functions.
func isResolveFunc(t types.Type) bool {
	sig, ok := t.Underlying().(*types.Signature)
	if !ok || sig.Params().Len() != 1 || sig.Results().Len() != 1 || sig.Variadic() {
		return false
	}
	if it, ok := sig.Params().At(0).Type().Underlying().(*types.Interface); !ok || !it.Empty() {
		return false
	}
	return sig.Results().At(0).Type().String() == "error"
}

// ---------------------------------------------------------------------------
// function kinds

type fkind int

const (
	kNone fkind = iota
	kNative
	kGetter
	kSetter
	kCtor
)

func sigOf(p *porter, n ast.Node) *types.Signature {
	switch f := n.(type) {
	case *ast.FuncLit:
		if tv, ok := p.info.Types[f]; ok {
			s, _ := tv.Type.(*types.Signature)
			return s
		}
	case *ast.FuncDecl:
		if o := p.info.Defs[f.Name]; o != nil {
			s, _ := o.Type().(*types.Signature)
			return s
		}
	}
	return nil
}

func funcType(n ast.Node) *ast.FuncType {
	switch f := n.(type) {
	case *ast.FuncLit:
		return f.Type
	case *ast.FuncDecl:
		return f.Type
	}
	return nil
}

func firstParamName(ft *ast.FuncType) string {
	if ft == nil || ft.Params == nil || len(ft.Params.List) == 0 || len(ft.Params.List[0].Names) == 0 {
		return ""
	}
	return ft.Params.List[0].Names[0].Name
}

// ---------------------------------------------------------------------------
// file rewriting

type fileRW struct {
	dropped map[ast.Node]bool // statements deleted (later rules leave them alone)
	p       *porter
	f       *ast.File
	src     []byte
	tf      *token.File
	edits   map[ast.Node]string
	parent  map[ast.Node]ast.Node
	kinds   map[ast.Node]fkind
	convObj map[types.Object]bool // variables/functions whose type gains an error result
	inCtx   map[ast.Node]fkind    // func literals whose kind is set by their call site
	usesJS  bool
	needFmt bool
}

func (p *porter) rewriteFile(f *ast.File) []byte {
	fn := p.fset.Position(f.Pos()).Filename
	src, err := os.ReadFile(fn)
	check(err)
	r := &fileRW{p: p, f: f, src: src, tf: p.fset.File(f.Pos()), edits: map[ast.Node]string{},
		parent: map[ast.Node]ast.Node{}, kinds: map[ast.Node]fkind{}, convObj: map[types.Object]bool{}, inCtx: map[ast.Node]fkind{}}
	r.prepass()
	r.walk()
	out := r.render(f)
	out = r.fixImports(out)
	out = removeUnusedVM(out)
	b, err := format.Source([]byte(out))
	if err != nil {
		fmt.Fprintf(os.Stderr, "gojaport: %s: gofmt: %v (writing unformatted)\n", fn, err)
		return []byte(out)
	}
	return b
}

func (r *fileRW) off(pos token.Pos) int { return r.tf.Offset(pos) }

func (r *fileRW) text(n ast.Node) string { return string(r.src[r.off(n.Pos()):r.off(n.End())]) }

// render returns the source of n with all edits applied.
func (r *fileRW) render(n ast.Node) string {
	if e, ok := r.edits[n]; ok {
		return e
	}
	var sb strings.Builder
	cur := r.off(n.Pos())
	ast.Inspect(n, func(m ast.Node) bool {
		if m == nil || m == n {
			return true
		}
		if e, ok := r.edits[m]; ok {
			sb.Write(r.src[cur:r.off(m.Pos())])
			sb.WriteString(e)
			cur = r.off(m.End())
			return false
		}
		return true
	})
	sb.Write(r.src[cur:r.off(n.End())])
	return sb.String()
}

func (r *fileRW) set(n ast.Node, text, rule string) {
	if r.dropped[n] {
		return
	}
	if rule == "drop unreachable return" {
		if r.dropped == nil {
			r.dropped = map[ast.Node]bool{}
		}
		r.dropped[n] = true
	}
	r.edits[n] = text
	r.p.stats[rule]++
	if strings.Contains(text, "js.") {
		r.usesJS = true
	}
}

func (r *fileRW) typeOf(e ast.Expr) types.Type {
	if tv, ok := r.p.info.Types[e]; ok {
		return tv.Type
	}
	if id, ok := e.(*ast.Ident); ok {
		if o := r.p.info.Uses[id]; o != nil {
			return o.Type()
		}
		if o := r.p.info.Defs[id]; o != nil {
			return o.Type()
		}
	}
	return nil
}

// prepass records parents and function kinds.
func (r *fileRW) prepass() {
	var stack []ast.Node
	ast.Inspect(r.f, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		if len(stack) > 0 {
			r.parent[n] = stack[len(stack)-1]
		}
		stack = append(stack, n)
		// call-site kinds: cl.getter(name, get), cl.accessor(name, get, set),
		// defineAccessor(vm, obj, name, get, set)
		if call, ok := n.(*ast.CallExpr); ok {
			name := ""
			switch fn := call.Fun.(type) {
			case *ast.SelectorExpr:
				name = fn.Sel.Name
			case *ast.Ident:
				name = fn.Name
			}
			mark := func(i int, k fkind) {
				if i < len(call.Args) {
					if lit, ok := call.Args[i].(*ast.FuncLit); ok {
						r.inCtx[lit] = k
					}
				}
			}
			switch name {
			case "getter":
				mark(1, kGetter)
			case "accessor":
				mark(1, kGetter)
				mark(2, kSetter)
			case "defineAccessor":
				mark(3, kGetter)
				mark(4, kSetter)
			}
		}
		return true
	})
	ast.Inspect(r.f, func(n ast.Node) bool {
		switch n.(type) {
		case *ast.FuncLit, *ast.FuncDecl:
			k := r.classify(n)
			if k != kNone {
				r.kinds[n] = k
				r.recordConv(n, k)
			}
		}
		return true
	})
	// Functions of other files of the package that gain an error result.
	for _, f := range r.p.files {
		if f == r.f {
			continue
		}
		for _, d := range f.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok {
				if k := r.classify(fd); k == kNative || k == kGetter {
					if o := r.p.info.Defs[fd.Name]; o != nil {
						r.convObj[o] = true
					}
				}
			}
		}
	}
}

func (r *fileRW) classify(n ast.Node) fkind {
	sig := sigOf(r.p, n)
	if sig == nil {
		return kNone
	}
	ps, rs := sig.Params(), sig.Results()
	switch {
	case ps.Len() == 1 && rs.Len() == 1 && isFnCall(ps.At(0).Type()) && isValue(rs.At(0).Type()):
		return kNative
	case ps.Len() == 1 && rs.Len() == 1 && isCtorCall(ps.At(0).Type()) && isObj(rs.At(0).Type()):
		return kCtor
	}
	ctx, hasCtx := r.inCtx[n]
	this := firstParamName(funcType(n)) == "this"
	if _, isDecl := n.(*ast.FuncDecl); isDecl {
		this = false
	}
	switch {
	case ps.Len() == 1 && rs.Len() == 1 && isValue(ps.At(0).Type()) && isValue(rs.At(0).Type()):
		if (hasCtx && ctx == kGetter) || (!hasCtx && this) {
			return kGetter
		}
	case ps.Len() == 2 && rs.Len() == 0 && isValue(ps.At(0).Type()) && isValue(ps.At(1).Type()):
		if (hasCtx && ctx == kSetter) || (!hasCtx && this) {
			return kSetter
		}
	}
	return kNone
}

// recordConv notes the variable or function a converted native/getter is
// bound to, so calls through it get must(...).
func (r *fileRW) recordConv(n ast.Node, k fkind) {
	if k != kNative && k != kGetter {
		return
	}
	if fd, ok := n.(*ast.FuncDecl); ok {
		if o := r.p.info.Defs[fd.Name]; o != nil {
			r.convObj[o] = true
		}
		return
	}
	switch par := r.parent[n].(type) {
	case *ast.AssignStmt:
		for i, rhs := range par.Rhs {
			if rhs == n && i < len(par.Lhs) {
				if id, ok := par.Lhs[i].(*ast.Ident); ok {
					if o := r.p.info.Defs[id]; o != nil {
						r.convObj[o] = true
					} else if o := r.p.info.Uses[id]; o != nil {
						r.convObj[o] = true
					}
				}
			}
		}
	case *ast.ValueSpec:
		for i, v := range par.Values {
			if v == n && i < len(par.Names) {
				if o := r.p.info.Defs[par.Names[i]]; o != nil {
					r.convObj[o] = true
				}
			}
		}
	}
}

// enclosingKind returns the kind of the innermost function containing n.
func (r *fileRW) enclosingKind(n ast.Node) (fkind, ast.Node) {
	for m := r.parent[n]; m != nil; m = r.parent[m] {
		switch m.(type) {
		case *ast.FuncLit, *ast.FuncDecl:
			return r.kinds[m], m
		}
	}
	return kNone, nil
}

// walk visits the tree in post-order and records edits.
func (r *fileRW) walk() {
	var stack []ast.Node
	ast.Inspect(r.f, func(n ast.Node) bool {
		if n == nil {
			m := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			r.visit(m)
			return true
		}
		stack = append(stack, n)
		return true
	})
}

func isPrimary(e ast.Expr) bool {
	switch e.(type) {
	case *ast.Ident, *ast.SelectorExpr, *ast.CallExpr, *ast.IndexExpr, *ast.ParenExpr, *ast.TypeAssertExpr, *ast.BasicLit, *ast.CompositeLit:
		return true
	}
	return false
}

// recv renders e for use as the receiver of a method call.
func (r *fileRW) recv(e ast.Expr) string {
	s := r.render(e)
	if isPrimary(e) {
		return s
	}
	return "(" + s + ")"
}

// asValue renders e converted to js.Value when its static type is an
// object pointer (or untyped nil).
func (r *fileRW) asValue(e ast.Expr) string {
	t := r.typeOf(e)
	switch {
	case isObj(t), isPromise(t):
		return r.recv(e) + ".Value()"
	case isUntypedNil(t):
		return "js.Undefined"
	}
	return r.render(e)
}

// valueCtx rewrites expression e in a context expecting a goja.Value.
func (r *fileRW) valueCtx(e ast.Expr, want types.Type, rule string) {
	if !isValue(want) {
		return
	}
	t := r.typeOf(e)
	if isObj(t) || isPromise(t) || isUntypedNil(t) {
		r.set(e, r.asValue(e), rule)
	}
}

// isConvCall reports a call to a function that gained an error result.
func (r *fileRW) isConvCall(e ast.Expr) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return false
	}
	var id *ast.Ident
	switch fn := call.Fun.(type) {
	case *ast.Ident:
		id = fn
	case *ast.SelectorExpr:
		id = fn.Sel
	case *ast.FuncLit:
		k := r.kinds[fn]
		return k == kNative || k == kGetter
	}
	if id == nil {
		return false
	}
	o := r.p.info.Uses[id]
	if o == nil {
		return false
	}
	if r.convObj[o] {
		return true
	}
	// a variable or parameter whose function type gains an error result
	if v, ok := o.(*types.Var); ok {
		if sig, ok := v.Type().Underlying().(*types.Signature); ok {
			ps, rs := sig.Params(), sig.Results()
			if ps.Len() == 1 && rs.Len() == 1 && isValue(rs.At(0).Type()) &&
				(isFnCall(ps.At(0).Type()) || isValue(ps.At(0).Type()) && ps.At(0).Name() == "this") {
				return true
			}
		}
	}
	return false
}

// realmExpr finds an expression for the current realm at n: a goja runtime
// variable named vm, or c.realm for a *Context named c.
func (r *fileRW) realmExpr(n ast.Node) string {
	scope := r.p.info.Scopes[r.f]
	if scope == nil {
		return "GOJAPORT_REALM"
	}
	inner := scope.Innermost(n.Pos())
	if inner == nil {
		inner = scope
	}
	if _, o := inner.LookupParent("vm", n.Pos()); o != nil && isRuntime(o.Type()) {
		return "vm"
	}
	if _, o := inner.LookupParent("c", n.Pos()); o != nil && r.p.isLocalNamed(o.Type(), "Context") {
		return "c.realm"
	}
	return "GOJAPORT_REALM"
}

// conv renders a Go value converted to js.Value (goja's ToValue and the
// interface{} parameters of Set, NewArray, resolve, ...). realm renders the
// realm expression when needed; name names a converted Go function.
func (r *fileRW) conv(e ast.Expr, realm func() string, name string) string {
	tv := r.p.info.Types[e]
	t := tv.Type
	s := r.render(e)
	if tv.Value != nil { // constant
		switch {
		case isStringType(t):
			if strings.HasPrefix(s, `"`) || strings.HasPrefix(s, "`") {
				return "js.Str(" + s + ")"
			}
			return "js.Str(string(" + s + "))"
		case isBoolType(t):
			return "js.Bool(" + s + ")"
		case isIntType(t):
			return "js.Int(" + s + ")"
		case isFloatType(t):
			return "js.Number(" + s + ")"
		}
	}
	switch {
	case t == nil:
		return "toValue(" + realm() + ", " + s + ")"
	case isUntypedNil(t):
		return "js.Null"
	case isValue(t):
		return s
	case isObj(t), isPromise(t):
		return r.recv(e) + ".Value()"
	case isStringType(t):
		if b, ok := t.(*types.Basic); ok && b.Kind() == types.String {
			return "js.Str(" + s + ")"
		}
		return "js.Str(string(" + s + "))"
	case isBoolType(t):
		return "js.Bool(" + s + ")"
	case isIntType(t):
		if b, ok := t.(*types.Basic); ok && b.Kind() == types.Int64 {
			return "js.Int(" + s + ")"
		}
		return "js.Int(int64(" + s + "))"
	case isFloatType(t):
		if b, ok := t.(*types.Basic); ok && b.Kind() == types.Float64 {
			return "js.Number(" + s + ")"
		}
		return "js.Number(float64(" + s + "))"
	}
	if sig, ok := t.Underlying().(*types.Signature); ok {
		if sig.Params().Len() == 1 && isFnCall(sig.Params().At(0).Type()) {
			return "newFn(" + realm() + ", " + strconvQuote(name) + ", " + s + ")"
		}
	}
	if sl, ok := t.Underlying().(*types.Slice); ok && isValue(sl.Elem()) {
		return realm() + ".NewArray(" + s + "...).Value()"
	}
	return "toValue(" + realm() + ", " + s + ")"
}

func strconvQuote(s string) string { return fmt.Sprintf("%q", s) }

func basicInfo(t types.Type) types.BasicInfo {
	if t == nil {
		return 0
	}
	if b, ok := t.Underlying().(*types.Basic); ok {
		return b.Info()
	}
	return 0
}

func isStringType(t types.Type) bool { return basicInfo(t)&types.IsString != 0 }
func isBoolType(t types.Type) bool   { return basicInfo(t)&types.IsBoolean != 0 }
func isIntType(t types.Type) bool    { return basicInfo(t)&types.IsInteger != 0 }
func isFloatType(t types.Type) bool  { return basicInfo(t)&types.IsFloat != 0 }

func (r *fileRW) isGojaPkg(e ast.Expr) bool {
	id, ok := e.(*ast.Ident)
	if !ok {
		return false
	}
	pn, ok := r.p.info.Uses[id].(*types.PkgName)
	return ok && pn.Imported().Path() == gojaPath
}

var typeMap = map[string]string{
	"Value":                     "js.Value",
	"Object":                    "js.Object",
	"FunctionCall":              "*js.Call",
	"ConstructorCall":           "*js.Call",
	"Callable":                  "callable",
	"Runtime":                   "js.Realm",
	"Promise":                   "js.Object",
	"Exception":                 "js.Exception",
	"InterruptedError":          "js.InterruptedError",
	"Program":                   "js.Script",
	"PromiseState":              "js.PromiseState",
	"PromiseRejectionOperation": "js.RejectionOp",
}

var constMap = map[string]string{
	"FLAG_TRUE":              "true",
	"FLAG_FALSE":             "false",
	"SymToStringTag":         "js.SymbolToStringTag",
	"SymIterator":            "js.SymbolIterator",
	"SymAsyncIterator":       "js.SymbolAsyncIterator",
	"PromiseStatePending":    "js.PromisePending",
	"PromiseStateFulfilled":  "js.PromiseFulfilled",
	"PromiseStateRejected":   "js.PromiseRejected",
	"PromiseRejectionReject": "js.RejectionReject",
	"PromiseRejectionHandle": "js.RejectionHandle",
}

func (r *fileRW) visit(n ast.Node) {
	switch n := n.(type) {
	case *ast.SelectorExpr:
		r.visitSelector(n)
	case *ast.CallExpr:
		r.visitCall(n)
	case *ast.TypeAssertExpr:
		r.visitTypeAssert(n)
	case *ast.BinaryExpr:
		r.visitBinary(n)
	case *ast.IndexExpr:
		r.visitIndex(n)
	case *ast.ReturnStmt:
		r.visitReturn(n)
	case *ast.AssignStmt:
		r.visitAssign(n)
	case *ast.ExprStmt:
		r.visitExprStmt(n)
	case *ast.CompositeLit:
		r.visitComposite(n)
	case *ast.ValueSpec:
		if n.Type != nil {
			want := r.typeOf(n.Type)
			for _, v := range n.Values {
				r.valueCtx(v, want, "implicit Value (var)")
			}
		}
	case *ast.FuncLit:
		r.visitFunc(n, n.Type, n.Body)
	case *ast.FuncDecl:
		r.visitFunc(n, n.Type, n.Body)
	case *ast.FuncType:
		r.visitFuncTypeExpr(n)
	}
}

// visitFuncTypeExpr rewrites function types in type positions (parameter,
// field and variable types) with the shapes of natives, getters, setters
// and constructors.
func (r *fileRW) visitFuncTypeExpr(ft *ast.FuncType) {
	switch r.parent[ft].(type) {
	case *ast.FuncLit, *ast.FuncDecl:
		return
	}
	sig, ok := r.typeOf(ft).(*types.Signature)
	if !ok {
		return
	}
	ps, rs := sig.Params(), sig.Results()
	this := firstParamName(ft) == "this"
	switch {
	case ps.Len() == 1 && rs.Len() == 1 && isFnCall(ps.At(0).Type()) && isValue(rs.At(0).Type()):
		r.set(ft.Results, "(js.Value, error)", "native func type")
	case ps.Len() == 1 && rs.Len() == 1 && isCtorCall(ps.At(0).Type()) && isObj(rs.At(0).Type()):
		r.set(ft.Params, "(call *js.Call, this *js.Object)", "ctor func type")
		r.set(ft.Results, "(*js.Object, error)", "ctor func type")
	case this && ps.Len() == 1 && rs.Len() == 1 && isValue(ps.At(0).Type()) && isValue(rs.At(0).Type()):
		r.set(ft.Results, "(js.Value, error)", "getter func type")
	case this && ps.Len() == 2 && rs.Len() == 0 && isValue(ps.At(0).Type()) && isValue(ps.At(1).Type()):
		r.set(ft.Params, r.render(ft.Params)+" error", "setter func type")
	}
}

func (r *fileRW) visitSelector(n *ast.SelectorExpr) {
	if r.isGojaPkg(n.X) {
		name := n.Sel.Name
		if t, ok := typeMap[name]; ok {
			if _, isType := r.p.info.Uses[n.Sel].(*types.TypeName); isType {
				r.set(n, t, "type goja."+name)
				return
			}
		}
		if c, ok := constMap[name]; ok {
			r.set(n, c, "const goja."+name)
		}
		return
	}
	xt := r.typeOf(n.X)
	// a field of goja.FunctionCall / ConstructorCall (not a method call)
	if isFnCall(xt) || isCtorCall(xt) {
		if _, isCall := r.parent[n].(*ast.CallExpr); isCall && r.parent[n].(*ast.CallExpr).Fun == n {
			return // method (Argument) handled in visitCall
		}
		switch n.Sel.Name {
		case "This":
			if isCtorCall(xt) {
				if k, _ := r.enclosingKind(n); k == kCtor {
					r.set(n, "this", "ctor call.This")
				} else {
					r.set(n, "GOJAPORT_CTOR_THIS("+r.render(n.X)+")", "ctor call.This (hand)")
				}
			} else {
				r.set(n, r.recv(n.X)+".This()", "call.This")
			}
		case "Arguments":
			r.set(n, r.recv(n.X)+".Args()", "call.Arguments")
		case "NewTarget":
			r.set(n, r.recv(n.X)+".NewTarget()", "call.NewTarget")
		}
		return
	}
	if n.Sel.Name == "vm" && r.p.isLocalNamed(xt, "Context") {
		r.set(n, r.recv(n.X)+".realm", "c.vm")
	}
}

func (r *fileRW) callArgs(args []ast.Expr) []string {
	out := make([]string, len(args))
	for i, a := range args {
		out[i] = r.render(a)
	}
	return out
}

func (r *fileRW) visitCall(n *ast.CallExpr) {
	// builtin len(call.Arguments)
	if id, ok := n.Fun.(*ast.Ident); ok && id.Name == "len" && len(n.Args) == 1 {
		if sel, ok := n.Args[0].(*ast.SelectorExpr); ok && sel.Sel.Name == "Arguments" && (isFnCall(r.typeOf(sel.X)) || isCtorCall(r.typeOf(sel.X))) {
			r.set(n, r.recv(sel.X)+".Len()", "len(call.Arguments)")
			return
		}
	}
	// argString(call, i)
	if id, ok := n.Fun.(*ast.Ident); ok && id.Name == "argString" && len(n.Args) == 2 {
		r.set(n, r.recv(n.Args[0])+".String("+r.render(n.Args[1])+")", "argString")
		return
	}
	// promise resolving functions: resolve(x)
	if ft := r.typeOf(n.Fun); ft != nil && isResolveFunc(ft) && len(n.Args) == 1 && r.isVar(n.Fun) {
		if _, isSel := n.Fun.(*ast.SelectorExpr); !isSel || !r.isGojaPkg(n.Fun.(*ast.SelectorExpr).X) {
			r.set(n, r.render(n.Fun)+"("+r.conv(n.Args[0], func() string { return r.realmExpr(n) }, "")+")", "resolve(x)")
			return
		}
	}
	sel, isSel := n.Fun.(*ast.SelectorExpr)
	if isSel && r.isGojaPkg(sel.X) {
		r.visitGojaFunc(n, sel.Sel.Name)
		return
	}
	if isSel {
		xt := r.typeOf(sel.X)
		if _, isPkg := r.p.info.Uses[identOf(sel.X)].(*types.PkgName); !isPkg {
			switch {
			case isFnCall(xt) || isCtorCall(xt):
				if r.visitCallMethod(n, sel) {
					return
				}
			case isValue(xt):
				if r.visitValueMethod(n, sel, false) {
					return
				}
			case isObj(xt):
				if r.visitObjMethod(n, sel) {
					return
				}
			case isRuntime(xt):
				if r.visitRuntimeMethod(n, sel) {
					return
				}
			case isPromise(xt):
				if r.visitPromiseMethod(n, sel) {
					return
				}
			}
		}
	}
	// generic: implicit conversions of arguments
	if sig, ok := r.typeOf(n.Fun).(*types.Signature); ok {
		r.convArgs(n, sig)
	} else if ft := r.typeOf(n.Fun); ft != nil {
		if sig, ok := ft.Underlying().(*types.Signature); ok {
			r.convArgs(n, sig)
		}
	}
	// a native or getter called from Go now also returns an error
	if r.isConvCall(n) && !r.isDirectReturn(n) {
		if _, isStmt := r.parent[n].(*ast.ExprStmt); isStmt {
			r.set(n, "_, _ = "+r.render(n), "conv call stmt")
		} else {
			r.set(n, "must("+r.render(n)+")", "must(conv call)")
		}
	}
}

// isDirectReturn reports `return f(...)` in a native or getter.
func (r *fileRW) isDirectReturn(n ast.Expr) bool {
	ret, ok := r.parent[n].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return false
	}
	k, _ := r.enclosingKind(ret)
	return k == kNative || k == kGetter
}

// isVar reports a variable or field (not a declared function).
func (r *fileRW) isVar(e ast.Expr) bool {
	var id *ast.Ident
	switch x := e.(type) {
	case *ast.Ident:
		id = x
	case *ast.SelectorExpr:
		id = x.Sel
	}
	if id == nil {
		return false
	}
	_, ok := r.p.info.Uses[id].(*types.Var)
	return ok
}

func identOf(e ast.Expr) *ast.Ident {
	id, _ := e.(*ast.Ident)
	return id
}

func (r *fileRW) convArgs(n *ast.CallExpr, sig *types.Signature) {
	ps := sig.Params()
	for i, a := range n.Args {
		var want types.Type
		switch {
		case sig.Variadic() && i >= ps.Len()-1:
			if n.Ellipsis.IsValid() {
				continue
			}
			want = ps.At(ps.Len() - 1).Type().(*types.Slice).Elem()
		case i < ps.Len():
			want = ps.At(i).Type()
		}
		if want != nil {
			r.valueCtx(a, want, "implicit Value (arg)")
		}
	}
}

func (r *fileRW) visitGojaFunc(n *ast.CallExpr, name string) {
	args := r.callArgs(n.Args)
	switch name {
	case "Undefined":
		r.set(n, "js.Undefined", "goja.Undefined()")
	case "Null":
		r.set(n, "js.Null", "goja.Null()")
	case "IsUndefined", "IsNull":
		if len(n.Args) == 1 {
			m := "IsUndefined"
			if name == "IsNull" {
				m = "IsNull"
			}
			r.set(n, r.asValueRecv(n.Args[0])+"."+m+"()", "goja."+name)
		}
	case "AssertFunction":
		r.set(n, "assertFunction("+r.asValue(n.Args[0])+")", "goja.AssertFunction")
	case "AssertConstructor":
		r.set(n, "assertConstructor("+r.asValue(n.Args[0])+")", "goja.AssertConstructor")
	case "Compile":
		if len(args) == 3 {
			r.set(n, "js.Compile("+args[0]+", "+args[1]+")", "goja.Compile")
		}
	case "MustCompile":
		if len(args) == 3 {
			r.set(n, "must(js.Compile("+args[0]+", "+args[1]+"))", "goja.MustCompile")
		}
	}
}

// asValueRecv renders e as a js.Value usable as a method receiver.
func (r *fileRW) asValueRecv(e ast.Expr) string {
	t := r.typeOf(e)
	if isObj(t) || isPromise(t) {
		return r.recv(e) + ".Value()"
	}
	return r.recv(e)
}

func (r *fileRW) visitCallMethod(n *ast.CallExpr, sel *ast.SelectorExpr) bool {
	if sel.Sel.Name != "Argument" || len(n.Args) != 1 {
		return false
	}
	// call.Argument(i).String() and friends are handled by the parent
	r.set(n, r.recv(sel.X)+".Arg("+r.render(n.Args[0])+")", "call.Argument")
	return true
}

// argCall matches call.Argument(i) (before rewriting) and returns the call
// receiver and index.
func (r *fileRW) argCall(e ast.Expr) (recv, idx string, ok bool) {
	c, ok := e.(*ast.CallExpr)
	if !ok || len(c.Args) != 1 {
		return "", "", false
	}
	sel, ok := c.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Argument" || !(isFnCall(r.typeOf(sel.X)) || isCtorCall(r.typeOf(sel.X))) {
		return "", "", false
	}
	return r.recv(sel.X), r.render(c.Args[0]), true
}

func (r *fileRW) visitValueMethod(n *ast.CallExpr, sel *ast.SelectorExpr, isObject bool) bool {
	x := sel.X
	v := r.asValueRecv(x)
	switch sel.Sel.Name {
	case "String":
		if rc, idx, ok := r.argCall(x); ok {
			r.set(n, rc+".String("+idx+")", "call.Argument(i).String()")
			return true
		}
		r.set(n, "toStr("+r.asValue(x)+")", "Value.String()")
	case "ToBoolean":
		if rc, idx, ok := r.argCall(x); ok {
			r.set(n, rc+".Bool("+idx+")", "call.Argument(i).ToBoolean()")
			return true
		}
		r.set(n, v+".Truthy()", "Value.ToBoolean()")
	case "ToInteger":
		r.set(n, "toInt("+r.asValue(x)+")", "Value.ToInteger()")
	case "ToFloat":
		if rc, idx, ok := r.argCall(x); ok {
			r.set(n, rc+".Float("+idx+")", "call.Argument(i).ToFloat()")
			return true
		}
		r.set(n, "toNum("+r.asValue(x)+")", "Value.ToFloat()")
	case "ToNumber":
		r.set(n, "js.Number(toNum("+r.asValue(x)+"))", "Value.ToNumber()")
	case "ToString":
		r.set(n, "js.Str(toStr("+r.asValue(x)+"))", "Value.ToString()")
	case "ToObject":
		if isObject {
			r.set(n, r.recv(x), "Object.ToObject()")
		} else {
			r.set(n, "toObj("+r.asValue(x)+")", "Value.ToObject()")
		}
	case "Export":
		r.set(n, "exportValue("+r.asValue(x)+")", "Value.Export()")
	case "SameAs":
		if len(n.Args) == 1 {
			if isObject && isObj(r.typeOf(n.Args[0])) {
				r.set(n, r.recv(x)+" == "+r.render(n.Args[0]), "Object.SameAs")
			} else {
				r.set(n, v+".SameValue("+r.asValue(n.Args[0])+")", "Value.SameAs")
			}
		}
	case "StrictEquals":
		if len(n.Args) == 1 {
			r.set(n, v+".StrictEquals("+r.asValue(n.Args[0])+")", "Value.StrictEquals")
		}
	default:
		return false
	}
	return true
}

func (r *fileRW) visitObjMethod(n *ast.CallExpr, sel *ast.SelectorExpr) bool {
	o := r.recv(sel.X)
	args := r.callArgs(n.Args)
	realm := func() string { return r.realmExpr(n) }
	switch sel.Sel.Name {
	case "Get":
		if len(args) == 1 {
			r.set(n, "jsGet("+o+", "+args[0]+")", "Object.Get")
			return true
		}
	case "Set":
		if len(args) == 2 {
			name := ""
			if lit, ok := n.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
				name = strings.Trim(lit.Value, "\"`")
			}
			r.set(n, o+".Set("+args[0]+", "+r.conv(n.Args[1], realm, name)+")", "Object.Set")
			return true
		}
	case "Keys":
		r.set(n, "keysOf("+o+")", "Object.Keys")
		return true
	case "Prototype":
		r.set(n, "protoOf("+o+")", "Object.Prototype")
		return true
	case "DefineDataProperty":
		if len(args) == 5 {
			r.set(n, "defineData("+o+", "+args[0]+", "+r.conv(n.Args[1], realm, "")+", "+args[2]+", "+args[3]+", "+args[4]+")", "Object.DefineDataProperty")
			return true
		}
	case "DefineDataPropertySymbol":
		if len(args) == 5 {
			r.set(n, "defineDataAtom("+o+", "+args[0]+", "+r.conv(n.Args[1], realm, "")+", "+args[2]+", "+args[3]+", "+args[4]+")", "Object.DefineDataPropertySymbol")
			return true
		}
	case "DefineAccessorProperty":
		if len(args) == 5 {
			r.set(n, "defineAccessorProp("+o+", "+args[0]+", "+r.asValue(n.Args[1])+", "+r.asValue(n.Args[2])+", "+args[3]+", "+args[4]+")", "Object.DefineAccessorProperty")
			return true
		}
	case "String", "ToBoolean", "ToInteger", "ToFloat", "ToNumber", "ToString", "Export", "SameAs", "StrictEquals", "ToObject":
		return r.visitValueMethod(n, sel, true)
	}
	if sig, ok := r.typeOf(n.Fun).(*types.Signature); ok {
		r.convArgs(n, sig)
	}
	return false
}

func (r *fileRW) visitRuntimeMethod(n *ast.CallExpr, sel *ast.SelectorExpr) bool {
	vm := r.recv(sel.X)
	args := r.callArgs(n.Args)
	realm := func() string { return vm }
	switch sel.Sel.Name {
	case "ToValue":
		if len(n.Args) == 1 {
			// vm.ToValue(vm.NewArrayBuffer(b))
			if inner, ok := n.Args[0].(*ast.CallExpr); ok {
				if s2, ok := inner.Fun.(*ast.SelectorExpr); ok && s2.Sel.Name == "NewArrayBuffer" && isRuntime(r.typeOf(s2.X)) {
					r.set(n, r.recv(s2.X)+".NewArrayBuffer("+r.render(inner.Args[0])+").Value()", "vm.ToValue(NewArrayBuffer)")
					return true
				}
			}
			r.set(n, r.conv(n.Args[0], realm, ""), "vm.ToValue")
			return true
		}
	case "NewObject":
		return false // same API
	case "NewArray":
		if n.Ellipsis.IsValid() {
			if sl, ok := r.typeOf(n.Args[0]).Underlying().(*types.Slice); ok && isValue(sl.Elem()) {
				return false
			}
			r.set(n, "toValue("+vm+", "+args[0]+").Object()", "vm.NewArray(xs...)")
			return true
		}
		parts := make([]string, len(n.Args))
		for i, a := range n.Args {
			parts[i] = r.conv(a, realm, "")
		}
		r.set(n, vm+".NewArray("+strings.Join(parts, ", ")+")", "vm.NewArray")
		return true
	case "NewTypeError":
		if r.inPanic(n) {
			return false // handled by the panic statement
		}
		if len(n.Args) == 1 {
			if _, lit := n.Args[0].(*ast.BasicLit); !lit {
				args = append([]string{`"%s"`}, args...)
			}
		}
		r.set(n, "newTypeError("+vm+", "+strings.Join(args, ", ")+")", "vm.NewTypeError (value)")
		return true
	case "NewGoError":
		if r.inPanic(n) {
			return false
		}
		r.set(n, vm+".NewError(js.KindError, ("+args[0]+").Error())", "vm.NewGoError (value)")
		return true
	case "Get":
		if len(args) == 1 {
			r.set(n, "jsGet("+vm+".Global(), "+args[0]+")", "vm.Get")
			return true
		}
	case "Set":
		if len(args) == 2 {
			name := ""
			if lit, ok := n.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
				name = strings.Trim(lit.Value, "\"`")
			}
			r.set(n, vm+".Global().Set("+args[0]+", "+r.conv(n.Args[1], realm, name)+")", "vm.Set")
			return true
		}
	case "GlobalObject":
		r.set(n, vm+".Global()", "vm.GlobalObject")
		return true
	case "RunString":
		if len(args) == 1 {
			r.set(n, vm+".RunScript(\"\", "+args[0]+")", "vm.RunString")
			return true
		}
	case "RunProgram":
		if len(args) == 1 {
			r.set(n, vm+".Run("+args[0]+")", "vm.RunProgram")
			return true
		}
	case "Interrupt", "ClearInterrupt":
		r.set(n, vm+".Runtime()."+sel.Sel.Name+"("+strings.Join(args, ", ")+")", "vm.Interrupt")
		return true
	case "New":
		parts := make([]string, len(n.Args))
		for i, a := range n.Args {
			parts[i] = r.asValue(a)
		}
		r.set(n, "jsConstruct("+strings.Join(parts, ", ")+")", "vm.New")
		return true
	}
	return false
}

func (r *fileRW) visitPromiseMethod(n *ast.CallExpr, sel *ast.SelectorExpr) bool {
	p := r.recv(sel.X)
	switch sel.Sel.Name {
	case "State":
		r.set(n, "promiseState("+p+")", "Promise.State")
		return true
	case "Result":
		r.set(n, "promiseResult("+p+")", "Promise.Result")
		return true
	}
	return false
}

// inPanic reports whether n is the argument of a panic statement that the
// statement rewrite will translate.
func (r *fileRW) inPanic(n ast.Expr) bool {
	call, ok := r.parent[n].(*ast.CallExpr)
	if !ok || len(call.Args) != 1 || call.Args[0] != n {
		return false
	}
	id, ok := call.Fun.(*ast.Ident)
	if !ok || id.Name != "panic" {
		return false
	}
	_, isStmt := r.parent[call].(*ast.ExprStmt)
	return isStmt
}

func (r *fileRW) visitTypeAssert(n *ast.TypeAssertExpr) {
	if n.Type == nil || !isObj(r.typeOf(n.Type)) {
		return
	}
	if !isValue(r.typeOf(n.X)) {
		return
	}
	two := false
	switch par := r.parent[n].(type) {
	case *ast.AssignStmt:
		two = len(par.Lhs) == 2 && len(par.Rhs) == 1
	case *ast.ValueSpec:
		two = len(par.Names) == 2 && len(par.Values) == 1
	}
	if two {
		r.set(n, "asObj("+r.render(n.X)+")", "x.(*goja.Object) ok")
	} else {
		r.set(n, r.recv(n.X)+".Object()", "x.(*goja.Object)")
	}
}

func (r *fileRW) visitBinary(n *ast.BinaryExpr) {
	if n.Op != token.EQL && n.Op != token.NEQ {
		if n.Op == token.LOR || n.Op == token.LAND {
			// collapse "a || a" produced by nil/undefined checks
			if l, rr := r.render(n.X), r.render(n.Y); l == rr && r.edits[n.X] != "" {
				r.set(n, l, "dedupe a||a")
			}
		}
		return
	}
	xt, yt := r.typeOf(n.X), r.typeOf(n.Y)
	neg := ""
	if n.Op == token.NEQ {
		neg = "!"
	}
	switch {
	case isValue(xt) && isUntypedNil(yt):
		r.set(n, neg+r.recv(n.X)+".IsUndefined()", "Value == nil")
	case isValue(yt) && isUntypedNil(xt):
		r.set(n, neg+r.recv(n.Y)+".IsUndefined()", "Value == nil")
	case isValue(xt) && isObj(yt):
		r.set(n, neg+"sameObj("+r.render(n.X)+", "+r.render(n.Y)+")", "Value == *Object")
	case isObj(xt) && isValue(yt):
		r.set(n, neg+"sameObj("+r.render(n.Y)+", "+r.render(n.X)+")", "Value == *Object")
	}
}

// c.nodes[o] -> c.nodeOfObj(o)
func (r *fileRW) isNodesMap(e ast.Expr) (string, bool) {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "nodes" || !r.p.isLocalNamed(r.typeOf(sel.X), "Context") {
		return "", false
	}
	return r.recv(sel.X), true
}

func (r *fileRW) visitIndex(n *ast.IndexExpr) {
	c, ok := r.isNodesMap(n.X)
	if !ok {
		return
	}
	if as, ok := r.parent[n].(*ast.AssignStmt); ok {
		for _, l := range as.Lhs {
			if l == n {
				return // handled by visitAssign
			}
		}
	}
	r.set(n, c+".nodeOfObj("+r.render(n.Index)+")", "c.nodes[o]")
}

func (r *fileRW) visitAssign(n *ast.AssignStmt) {
	// c.nodes[o] = n
	if len(n.Lhs) == 1 && len(n.Rhs) == 1 {
		if ix, ok := n.Lhs[0].(*ast.IndexExpr); ok {
			if _, ok := r.isNodesMap(ix.X); ok {
				r.set(n, r.recv(ix.Index)+".SetHost("+r.render(n.Rhs[0])+")", "c.nodes[o] = n")
				return
			}
		}
	}
	// _ = resolve(x): resolving functions return nothing now
	if len(n.Lhs) == 1 && len(n.Rhs) == 1 {
		if id, ok := n.Lhs[0].(*ast.Ident); ok && id.Name == "_" {
			if call, ok := n.Rhs[0].(*ast.CallExpr); ok {
				if ft := r.typeOf(call.Fun); ft != nil && isResolveFunc(ft) {
					r.set(n, r.render(call), "_ = resolve(x)")
					return
				}
			}
		}
	}
	if n.Tok == token.DEFINE {
		return
	}
	if len(n.Lhs) == len(n.Rhs) {
		for i := range n.Lhs {
			r.valueCtx(n.Rhs[i], r.typeOf(n.Lhs[i]), "implicit Value (assign)")
		}
	}
}

func (r *fileRW) visitComposite(n *ast.CompositeLit) {
	t := r.typeOf(n)
	if t == nil {
		return
	}
	switch u := t.Underlying().(type) {
	case *types.Slice:
		for _, e := range n.Elts {
			r.valueCtx(e, u.Elem(), "implicit Value (slice lit)")
		}
	case *types.Array:
		for _, e := range n.Elts {
			r.valueCtx(e, u.Elem(), "implicit Value (array lit)")
		}
	case *types.Map:
		for _, e := range n.Elts {
			if kv, ok := e.(*ast.KeyValueExpr); ok {
				r.valueCtx(kv.Value, u.Elem(), "implicit Value (map lit)")
			}
		}
	case *types.Struct:
		for i, e := range n.Elts {
			if kv, ok := e.(*ast.KeyValueExpr); ok {
				if id, ok := kv.Key.(*ast.Ident); ok {
					for j := 0; j < u.NumFields(); j++ {
						if u.Field(j).Name() == id.Name {
							r.valueCtx(kv.Value, u.Field(j).Type(), "implicit Value (struct lit)")
						}
					}
				}
			} else if i < u.NumFields() {
				r.valueCtx(e, u.Field(i).Type(), "implicit Value (struct lit)")
			}
		}
	}
}

// errExpr translates the argument of panic() into an error expression;
// ok is false when the argument is not understood.
func (r *fileRW) errExpr(e ast.Expr) (string, bool) {
	if call, ok := e.(*ast.CallExpr); ok {
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok && isRuntime(r.typeOf(sel.X)) {
			switch sel.Sel.Name {
			case "NewTypeError":
				return "js.TypeError(" + strings.Join(r.callArgs(call.Args), ", ") + ")", true
			case "NewGoError":
				return r.render(call.Args[0]), true
			}
		}
	}
	t := r.typeOf(e)
	switch {
	case isValue(t):
		return "js.Throw(" + r.render(e) + ")", true
	case isObj(t):
		return "js.Throw(" + r.asValue(e) + ")", true
	case t != nil && types.Implements(t, errorIface()):
		return r.render(e), true
	}
	return "", false
}

// isGoErrorType reports a concrete Go error type of the program (not a
// goja type, not an interface): its panics are not JS exceptions.
func isGoErrorType(t types.Type) bool {
	if t == nil || isValue(t) || isObj(t) || types.IsInterface(t) {
		return false
	}
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	if n, ok := t.(*types.Named); ok && n.Obj().Pkg() != nil && strings.Contains(n.Obj().Pkg().Path(), "goja") {
		return false
	}
	return true
}

func errorIface() *types.Interface {
	return types.Universe.Lookup("error").Type().Underlying().(*types.Interface)
}

func (r *fileRW) retWith(kind fkind, errText string) string {
	switch kind {
	case kNative, kGetter:
		return "return js.Undefined, " + errText
	case kCtor:
		return "return nil, " + errText
	case kSetter:
		return "return " + errText
	}
	return ""
}

func (r *fileRW) visitExprStmt(n *ast.ExprStmt) {
	call, ok := n.X.(*ast.CallExpr)
	if !ok {
		return
	}
	kind, _ := r.enclosingKind(n)
	// panic(x)
	if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "panic" && len(call.Args) == 1 {
		if _, isBuiltin := r.p.info.Uses[id].(*types.Builtin); !isBuiltin {
			return
		}
		errText, ok := r.errExpr(call.Args[0])
		if kind != kNone && ok {
			r.set(n, r.retWith(kind, errText), "panic -> return err")
			r.dropNextReturn(n)
			return
		}
		if t := r.typeOf(call.Args[0]); ok && !isGoErrorType(t) {
			// A thrown JS value or error interface value (a goja exception
			// returned by a call). A concrete Go error type panics on, as
			// in goja, where only goja values are exceptions.
			r.set(n, "throwErr("+errText+")", "panic -> throwErr")
			return
		}
		t := r.typeOf(call.Args[0])
		if t != nil && (isStringType(t) || isValue(t)) {
			return
		}
		return
	}
	// c.throwType(...) / c.throwDOM(name, msg) as statements in natives
	if sel, ok := call.Fun.(*ast.SelectorExpr); ok && kind != kNone && r.p.isLocalNamed(r.typeOf(sel.X), "Context") {
		args := r.callArgs(call.Args)
		switch sel.Sel.Name {
		case "throwType":
			r.set(n, r.retWith(kind, "js.TypeError("+strings.Join(args, ", ")+")"), "c.throwType -> return")
			r.dropNextReturn(n)
		case "throwDOM":
			if len(args) == 2 {
				r.set(n, r.retWith(kind, "js.DOMException("+args[0]+", "+args[1]+")"), "c.throwDOM -> return")
				r.dropNextReturn(n)
			}
		}
	}
}

// dropNextReturn deletes the return statement that follows a statement
// turned into a return (it became unreachable).
func (r *fileRW) dropNextReturn(n ast.Stmt) {
	b, ok := r.parent[n].(*ast.BlockStmt)
	if !ok {
		return
	}
	for i, st := range b.List {
		if st == n && i+1 < len(b.List) {
			if ret, ok := b.List[i+1].(*ast.ReturnStmt); ok {
				r.set(ret, "", "drop unreachable return")
			}
			return
		}
	}
}

func (r *fileRW) visitReturn(n *ast.ReturnStmt) {
	kind, fn := r.enclosingKind(n)
	switch kind {
	case kNative, kGetter:
		if len(n.Results) != 1 {
			return
		}
		res := n.Results[0]
		if r.isConvCall(res) {
			return // already (Value, error)
		}
		r.set(n, "return "+r.asValue(res)+", nil", "return x -> return x, nil")
	case kCtor:
		if len(n.Results) == 1 {
			r.set(n, "return "+r.render(n.Results[0])+", nil", "ctor return")
		}
	case kSetter:
		if len(n.Results) == 0 {
			r.set(n, "return nil", "setter return")
		}
	default:
		// implicit conversions to the result types
		if fn == nil {
			return
		}
		sig := sigOf(r.p, fn)
		if sig == nil || sig.Results().Len() != len(n.Results) {
			return
		}
		for i, res := range n.Results {
			r.valueCtx(res, sig.Results().At(i).Type(), "implicit Value (return)")
		}
	}
}

func (r *fileRW) visitFunc(n ast.Node, ft *ast.FuncType, body *ast.BlockStmt) {
	kind := r.kinds[n]
	switch kind {
	case kNative, kGetter:
		if ft.Results != nil {
			if len(ft.Results.List) == 1 && len(ft.Results.List[0].Names) == 1 {
				r.set(ft.Results, "("+ft.Results.List[0].Names[0].Name+" js.Value, err error)", "native results")
			} else {
				r.set(ft.Results, "(js.Value, error)", "native results")
			}
		}
	case kCtor:
		name := firstParamName(ft)
		if name == "" {
			name = "call"
		}
		r.set(ft.Params, "("+name+" *js.Call, this *js.Object)", "ctor params")
		r.set(ft.Results, "(*js.Object, error)", "ctor results")
	case kSetter:
		r.set(ft.Params, r.render(ft.Params)+" error", "setter results")
		if body != nil {
			b := r.render(body)
			last := ""
			if len(body.List) > 0 {
				if _, ok := body.List[len(body.List)-1].(*ast.ReturnStmt); ok {
					last = "return"
				}
			}
			if last == "" {
				i := strings.LastIndex(b, "}")
				b = strings.TrimRight(b[:i], " \t\n") + "\nreturn nil\n}"
				r.set(body, b, "setter final return")
			}
		}
	}
}

// fixImports replaces the goja import with scout/js.
func (r *fileRW) fixImports(out string) string {
	q := `"` + gojaPath + `"`
	if strings.Contains(out, "js.") || r.usesJS {
		return strings.Replace(out, q, `"github.com/adrianliechti/scout/js"`, 1)
	}
	// drop the import line
	lines := strings.Split(out, "\n")
	for i, l := range lines {
		if strings.TrimSpace(l) == q {
			return strings.Join(append(lines[:i:i], lines[i+1:]...), "\n")
		}
	}
	return out
}

// removeUnusedVM deletes `vm := ...` declarations whose variable is no
// longer used (most vm uses were conversions).
func removeUnusedVM(src string) string {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "", src, parser.ParseComments)
	if err != nil {
		return src
	}
	var dels [][2]int
	ast.Inspect(f, func(n ast.Node) bool {
		var body *ast.BlockStmt
		switch fn := n.(type) {
		case *ast.FuncDecl:
			body = fn.Body
		case *ast.FuncLit:
			body = fn.Body
		}
		if body == nil {
			return true
		}
		for _, st := range body.List {
			as, ok := st.(*ast.AssignStmt)
			if !ok || as.Tok != token.DEFINE || len(as.Lhs) != 1 {
				continue
			}
			id, ok := as.Lhs[0].(*ast.Ident)
			if !ok || id.Name != "vm" {
				continue
			}
			used := false
			ast.Inspect(body, func(m ast.Node) bool {
				if x, ok := m.(*ast.Ident); ok && x != id && x.Name == "vm" && x.Pos() > id.Pos() {
					used = true
				}
				return !used
			})
			if !used {
				start, end := fset.Position(st.Pos()).Offset, fset.Position(st.End()).Offset
				for start > 0 && (src[start-1] == '\t' || src[start-1] == ' ') {
					start--
				}
				if end < len(src) && src[end] == '\n' {
					end++
				}
				dels = append(dels, [2]int{start, end})
			}
		}
		return true
	})
	if len(dels) == 0 {
		return src
	}
	sort.Slice(dels, func(i, j int) bool { return dels[i][0] > dels[j][0] })
	b := []byte(src)
	for _, d := range dels {
		b = append(b[:d[0]:d[0]], b[d[1]:]...)
	}
	return string(bytes.TrimSpace(b)) + "\n"
}
