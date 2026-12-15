package js

import (
	"panda/js/parser"
)

type varKind uint8

const (
	vkVar varKind = iota
	vkLet
	vkConst
	vkClass
	vkFunc      // function declaration
	vkParam     // formal parameter
	vkCatch     // catch parameter
	vkFuncName  // named function expression self binding
	vkClassName // class inner name binding
	vkImport    // module import binding
	vkHidden    // internal: this, new.target, <home>, <func>, private names, with objects...
	vkArguments // the arguments object binding
	vkUsing
)

type scopeKind uint8

const (
	scFunc scopeKind = iota // function / program variable scope
	scBlock
	scCatch
	scWith
	scClass
	scEvalOuter // synthetic: variables of the caller of a direct eval
)

// variable is a binding in a scope.
type variable struct {
	name     string
	kind     varKind
	sc       *scope
	captured bool
	used     bool
	isCell   bool
	idx      int // register index (or cell index when isCell)
	// closure index for variables that live in the function's closure
	// (eval outer variables, module imports); -1 otherwise.
	cloIdx int
	tdz    bool
	// isConst: assignment throws TypeError (vkFuncName in sloppy mode is
	// silently ignored instead).
	isConst bool
	// for eval-outer variables: the variable belongs to the caller's
	// variable environment (eval var declarations may reuse it).
	inVarScope bool
	// allocated reports whether storage has been assigned.
	allocated bool
	// module export cell index for module top-level variables (-1)
	modCell int
}

// scope is a lexical environment known at compile time.
type scope struct {
	kind   scopeKind
	parent *scope
	fn     *funcState
	vars   map[string]*variable
	order  []*variable
	// withVar holds the with-object (scWith).
	withVar *variable
	// varObj is the eval variable object of a function scope whose function
	// contains a sloppy direct eval.
	varObj *variable
	// funcDecls are function declarations hoisted to this scope.
	funcDecls []*parser.FuncDecl
	// for eval-outer scopes
	evalWith   bool // entry is a with scope
	evalVarObj bool // entry is a var object scope
	// isSwitch: lexical scope of a switch statement (TDZ checks required)
	isSwitch bool
	// annexB lists block-level function names that also get var bindings
	annexB map[string]bool
	// entered: codegen bookkeeping
	cellsInit bool
	// using declarations
	hasUsing   bool
	awaitUsing bool
	dispose    *disposeScope
}

func newScope(kind scopeKind, parent *scope, fn *funcState) *scope {
	return &scope{kind: kind, parent: parent, fn: fn, vars: map[string]*variable{}}
}

func (s *scope) declare(name string, kind varKind) *variable {
	if v, ok := s.vars[name]; ok {
		// redeclaration (var/function/param duplicates) keeps the first
		// binding but upgrades function declarations
		if kind == vkFunc && (v.kind == vkVar || v.kind == vkFunc) {
			v.kind = vkFunc
		}
		return v
	}
	v := &variable{name: name, kind: kind, sc: s, cloIdx: -1, modCell: -1}
	switch kind {
	case vkLet, vkConst, vkClass, vkUsing:
		v.tdz = true
	case vkClassName:
		v.tdz = true
		v.isConst = true
	}
	if kind == vkConst || kind == vkUsing || kind == vkImport {
		v.isConst = true
	}
	s.vars[name] = v
	s.order = append(s.order, v)
	return v
}

func (s *scope) lookupLocal(name string) *variable {
	return s.vars[name]
}

// ---------------------------------------------------------------------------
// resolver (analysis pre-pass)

type evalSite struct {
	sc *scope
	fn *funcState
}

type ref struct {
	name string
	sc   *scope
}

type resolver struct {
	c         *compiler
	refs      []ref
	evalSites []evalSite
}

// scopeOf returns the scope created for an AST node.
func (c *compiler) scopeOf(n any) *scope { return c.scopes[n] }

func (rs *resolver) addRef(name string, sc *scope) {
	rs.refs = append(rs.refs, ref{name, sc})
}

// declarePseudoVars declares the implicit bindings of a non-arrow function.
func (rs *resolver) declarePseudoVars(fs *funcState, sc *scope) {
	sc.declare("this", vkHidden)
	sc.declare("new.target", vkHidden)
	sc.declare("<home>", vkHidden)
	sc.declare("<func>", vkHidden)
}

// collectVarNames walks statements (not entering functions) and reports
// var-declared names.
func collectVarNames(stmts []parser.Stmt, fn func(id *parser.Identifier), annexB func(fd *parser.FuncDecl)) {
	var walk func(s parser.Stmt, top bool)
	declPattern := func(d *parser.VarDecl) {
		if d.Kind != parser.DeclVar {
			return
		}
		for _, dc := range d.List {
			parser.WalkPatternNames(dc.Target, fn)
		}
	}
	walk = func(s parser.Stmt, top bool) {
		switch n := s.(type) {
		case *parser.VarDecl:
			declPattern(n)
		case *parser.IfStmt:
			walk(n.Cons, false)
			if n.Alt != nil {
				walk(n.Alt, false)
			}
		case *parser.ForStmt:
			if d, ok := n.Init.(*parser.VarDecl); ok {
				declPattern(d)
			}
			walk(n.Body, false)
		case *parser.ForInStmt:
			if d, ok := n.Left.(*parser.VarDecl); ok {
				declPattern(d)
			}
			walk(n.Body, false)
		case *parser.ForOfStmt:
			if d, ok := n.Left.(*parser.VarDecl); ok {
				declPattern(d)
			}
			walk(n.Body, false)
		case *parser.WhileStmt:
			walk(n.Body, false)
		case *parser.DoWhileStmt:
			walk(n.Body, false)
		case *parser.BlockStmt:
			for _, st := range n.Body {
				walk(st, false)
			}
		case *parser.TryStmt:
			walk(n.Block, false)
			if n.Handler != nil {
				walk(n.Handler, false)
			}
			if n.Finalizer != nil {
				walk(n.Finalizer, false)
			}
		case *parser.SwitchStmt:
			for _, cs := range n.Cases {
				for _, st := range cs.Body {
					walk(st, false)
				}
			}
		case *parser.LabeledStmt:
			walk(n.Body, top)
		case *parser.WithStmt:
			walk(n.Body, false)
		case *parser.FuncDecl:
			if !top && annexB != nil {
				annexB(n)
			}
		case *parser.ExportDecl:
			walk(n.Decl, top)
		}
	}
	for _, s := range stmts {
		walk(s, true)
	}
}

// declareLexical declares the lexically scoped declarations of a statement
// list in sc. topLevel indicates a function/program body (where function
// declarations are var-scoped).
func (rs *resolver) declareLexical(stmts []parser.Stmt, sc *scope, topLevel bool) {
	for _, s := range stmts {
		rs.declareLexicalStmt(s, sc, topLevel)
	}
}

func (rs *resolver) declareLexicalStmt(s parser.Stmt, sc *scope, topLevel bool) {
	switch n := s.(type) {
	case *parser.VarDecl:
		var kind varKind
		switch n.Kind {
		case parser.DeclVar:
			return
		case parser.DeclLet:
			kind = vkLet
		case parser.DeclConst:
			kind = vkConst
		default:
			kind = vkUsing
			sc.hasUsing = true
			if n.Kind == parser.DeclAwaitUsing {
				sc.awaitUsing = true
			}
		}
		for _, d := range n.List {
			parser.WalkPatternNames(d.Target, func(id *parser.Identifier) {
				if old, ok := sc.vars[id.Name]; ok && old.kind != vkHidden {
					rs.c.syntaxErrorAt(id.Pos(), "redeclaration of '"+id.Name+"'")
				}
				sc.declare(id.Name, kind)
			})
		}
	case *parser.ClassDecl:
		if n.C.Name != nil {
			if old, ok := sc.vars[n.C.Name.Name]; ok && old.kind != vkHidden {
				rs.c.syntaxErrorAt(n.Pos(), "redeclaration of '"+n.C.Name.Name+"'")
			}
			sc.declare(n.C.Name.Name, vkClass)
		}
	case *parser.FuncDecl:
		if !topLevel {
			if old, ok := sc.vars[n.F.Name.Name]; ok && old.kind != vkFunc {
				rs.c.syntaxErrorAt(n.Pos(), "redeclaration of '"+n.F.Name.Name+"'")
			} else if ok && (sc.fn.strict || n.F.IsAsync || n.F.IsGenerator) {
				rs.c.syntaxErrorAt(n.Pos(), "redeclaration of '"+n.F.Name.Name+"'")
			}
			v := sc.declare(n.F.Name.Name, vkFunc)
			v.kind = vkFunc
			v.tdz = false
			sc.funcDecls = append(sc.funcDecls, n)
		}
	case *parser.LabeledStmt:
		rs.declareLexicalStmt(n.Body, sc, topLevel)
	case *parser.ExportDecl:
		rs.declareLexicalStmt(n.Decl, sc, topLevel)
	case *parser.ExportDefault:
		if n.Decl != nil {
			rs.declareLexicalStmt(n.Decl, sc, topLevel)
		}
	}
}

// ---------------------------------------------------------------------------
// walking

func (rs *resolver) walkStmts(stmts []parser.Stmt, sc *scope) {
	for _, s := range stmts {
		rs.walkStmt(s, sc)
	}
}

func (rs *resolver) blockScope(node any, stmts []parser.Stmt, parent *scope) *scope {
	needs := false
	for _, s := range stmts {
		switch n := s.(type) {
		case *parser.VarDecl:
			if n.Kind != parser.DeclVar {
				needs = true
			}
		case *parser.ClassDecl, *parser.FuncDecl:
			needs = true
		case *parser.LabeledStmt:
			if _, ok := n.Body.(*parser.FuncDecl); ok {
				needs = true
			}
		}
	}
	if !needs {
		return parent
	}
	sc := newScope(scBlock, parent, parent.fn)
	rs.c.scopes[node] = sc
	rs.declareLexical(stmts, sc, false)
	return sc
}

func (rs *resolver) walkStmt(s parser.Stmt, sc *scope) {
	switch n := s.(type) {
	case *parser.VarDecl:
		for _, d := range n.List {
			rs.walkPattern(d.Target, sc)
			if d.Init != nil {
				rs.walkExpr(d.Init, sc)
			}
		}
	case *parser.FuncDecl:
		rs.walkFunc(n.F, sc)
	case *parser.ClassDecl:
		rs.walkClass(n.C, sc)
		if n.C.Name != nil {
			rs.addRef(n.C.Name.Name, sc)
		}
	case *parser.ExprStmt:
		rs.walkExpr(n.X, sc)
	case *parser.BlockStmt:
		inner := rs.blockScope(n, n.Body, sc)
		rs.walkStmts(n.Body, inner)
	case *parser.IfStmt:
		rs.walkExpr(n.Test, sc)
		rs.walkStmt(n.Cons, sc)
		if n.Alt != nil {
			rs.walkStmt(n.Alt, sc)
		}
	case *parser.ForStmt:
		inner := sc
		if d, ok := n.Init.(*parser.VarDecl); ok && d.Kind != parser.DeclVar {
			inner = newScope(scBlock, sc, sc.fn)
			rs.c.scopes[n] = inner
			rs.declareLexicalStmt(d, inner, false)
		}
		switch init := n.Init.(type) {
		case *parser.VarDecl:
			rs.walkStmt(init, inner)
		case parser.Expr:
			rs.walkExpr(init, inner)
		}
		if n.Test != nil {
			rs.walkExpr(n.Test, inner)
		}
		if n.Update != nil {
			rs.walkExpr(n.Update, inner)
		}
		rs.walkStmt(n.Body, inner)
	case *parser.ForInStmt:
		rs.walkForInOf(n, n.Left, n.Right, n.Body, sc)
	case *parser.ForOfStmt:
		rs.walkForInOf(n, n.Left, n.Right, n.Body, sc)
	case *parser.WhileStmt:
		rs.walkExpr(n.Test, sc)
		rs.walkStmt(n.Body, sc)
	case *parser.DoWhileStmt:
		rs.walkStmt(n.Body, sc)
		rs.walkExpr(n.Test, sc)
	case *parser.ReturnStmt:
		if n.X != nil {
			rs.walkExpr(n.X, sc)
		}
		if sc.fn.isDerivedCtor() {
			rs.addRef("this", sc)
		}
	case *parser.ThrowStmt:
		rs.walkExpr(n.X, sc)
	case *parser.TryStmt:
		rs.walkStmt(n.Block, sc)
		if n.Handler != nil {
			csc := sc
			if n.Param != nil {
				csc = newScope(scCatch, sc, sc.fn)
				rs.c.scopes[n] = csc
				parser.WalkPatternNames(n.Param, func(id *parser.Identifier) {
					csc.declare(id.Name, vkCatch)
				})
				rs.walkPattern(n.Param, csc)
			}
			inner := rs.blockScope(n.Handler, n.Handler.Body, csc)
			rs.walkStmts(n.Handler.Body, inner)
		}
		if n.Finalizer != nil {
			rs.walkStmt(n.Finalizer, sc)
		}
	case *parser.SwitchStmt:
		rs.walkExpr(n.Disc, sc)
		var all []parser.Stmt
		for _, cs := range n.Cases {
			all = append(all, cs.Body...)
		}
		inner := rs.blockScope(n, all, sc)
		if inner != sc {
			inner.isSwitch = true
		}
		for _, cs := range n.Cases {
			if cs.Test != nil {
				rs.walkExpr(cs.Test, inner)
			}
			rs.walkStmts(cs.Body, inner)
		}
	case *parser.LabeledStmt:
		rs.walkStmt(n.Body, sc)
	case *parser.WithStmt:
		rs.walkExpr(n.Obj, sc)
		wsc := newScope(scWith, sc, sc.fn)
		wsc.withVar = &variable{name: "<with>", kind: vkHidden, sc: wsc, cloIdx: -1, modCell: -1}
		rs.c.scopes[n] = wsc
		rs.walkStmt(n.Body, wsc)
	case *parser.ImportDecl:
	case *parser.ExportNamed:
		if !n.HasSrc {
			for _, sp := range n.Specs {
				rs.addRef(sp.Local, sc)
			}
		}
	case *parser.ExportAll:
	case *parser.ExportDefault:
		if n.Decl != nil {
			rs.walkStmt(n.Decl, sc)
		} else {
			rs.walkExpr(n.X, sc)
		}
	case *parser.ExportDecl:
		rs.walkStmt(n.Decl, sc)
	case *parser.EmptyStmt, *parser.BreakStmt, *parser.ContinueStmt, *parser.DebuggerStmt:
	}
}

func (rs *resolver) walkForInOf(node parser.Stmt, left parser.Node, right parser.Expr, body parser.Stmt, sc *scope) {
	inner := sc
	if d, ok := left.(*parser.VarDecl); ok && d.Kind != parser.DeclVar {
		inner = newScope(scBlock, sc, sc.fn)
		rs.c.scopes[node] = inner
		rs.declareLexicalStmt(d, inner, false)
		// TDZ scope for the right-hand side
		rs.walkExpr(right, inner)
	} else {
		rs.walkExpr(right, sc)
	}
	switch l := left.(type) {
	case *parser.VarDecl:
		for _, dc := range l.List {
			rs.walkPattern(dc.Target, inner)
			if dc.Init != nil {
				rs.walkExpr(dc.Init, inner)
			}
		}
	case parser.Expr:
		rs.walkPattern(l, inner)
	}
	rs.walkStmt(body, inner)
}

func (rs *resolver) walkPattern(e parser.Expr, sc *scope) {
	switch n := e.(type) {
	case *parser.Identifier:
		rs.addRef(n.Name, sc)
	case *parser.AssignPattern:
		rs.walkPattern(n.Target, sc)
		rs.walkExpr(n.Default, sc)
	case *parser.RestElement:
		rs.walkPattern(n.Target, sc)
	case *parser.ArrayPattern:
		for _, el := range n.Elems {
			if el != nil {
				rs.walkPattern(el, sc)
			}
		}
		if n.Rest != nil {
			rs.walkPattern(n.Rest, sc)
		}
	case *parser.ObjectPattern:
		for _, p := range n.Props {
			if p.Computed {
				rs.walkExpr(p.KeyExpr, sc)
			}
			rs.walkPattern(p.Value, sc)
		}
		if n.Rest != nil {
			rs.walkPattern(n.Rest, sc)
		}
	default:
		rs.walkExpr(e, sc)
	}
}

func (rs *resolver) walkExprs(list []parser.Expr, sc *scope) {
	for _, e := range list {
		if e != nil {
			rs.walkExpr(e, sc)
		}
	}
}

func (rs *resolver) walkExpr(e parser.Expr, sc *scope) {
	switch n := e.(type) {
	case nil:
	case *parser.Identifier:
		rs.addRef(n.Name, sc)
	case *parser.ThisExpr:
		rs.addRef("this", sc)
	case *parser.NewTargetExpr:
		rs.addRef("new.target", sc)
	case *parser.SuperExpr:
		rs.addRef("<home>", sc)
		rs.addRef("this", sc)
	case *parser.TemplateLit:
		rs.walkExprs(n.Exprs, sc)
	case *parser.TaggedTemplate:
		rs.walkExpr(n.Tag, sc)
		rs.walkExprs(n.Quasi.Exprs, sc)
	case *parser.ArrayLit:
		rs.walkExprs(n.Elems, sc)
	case *parser.ObjectLit:
		if n.CoverInit {
			for _, p := range n.Props {
				if p.CoverInit != nil {
					rs.c.syntaxErrorAt(p.Pos(), "invalid shorthand property initializer")
				}
			}
		}
		for _, p := range n.Props {
			if p.Computed {
				rs.walkExpr(p.KeyExpr, sc)
			}
			rs.walkExpr(p.Value, sc)
		}
	case *parser.FuncLit:
		rs.walkFunc(n.F, sc)
	case *parser.ClassLit:
		rs.walkClass(n.C, sc)
	case *parser.UnaryExpr:
		rs.walkExpr(n.X, sc)
	case *parser.UpdateExpr:
		rs.walkExpr(n.X, sc)
	case *parser.BinaryExpr:
		if pi, ok := n.L.(*parser.PrivateIdent); ok {
			rs.addRef("#"+pi.Name, sc)
		} else {
			rs.walkExpr(n.L, sc)
		}
		rs.walkExpr(n.R, sc)
	case *parser.AssignExpr:
		rs.walkPattern(n.Target, sc)
		rs.walkExpr(n.Value, sc)
	case *parser.CondExpr:
		rs.walkExpr(n.Test, sc)
		rs.walkExpr(n.Cons, sc)
		rs.walkExpr(n.Alt, sc)
	case *parser.CallExpr:
		if _, ok := n.Callee.(*parser.SuperExpr); ok {
			rs.addRef("this", sc)
			rs.addRef("new.target", sc)
			rs.addRef("<func>", sc)
		} else {
			rs.walkExpr(n.Callee, sc)
		}
		rs.walkExprs(n.Args, sc)
		if id, ok := n.Callee.(*parser.Identifier); ok && id.Name == "eval" {
			rs.evalSites = append(rs.evalSites, evalSite{sc, sc.fn})
			sc.fn.hasEval = true
		}
	case *parser.NewExpr:
		rs.walkExpr(n.Callee, sc)
		rs.walkExprs(n.Args, sc)
	case *parser.MemberExpr:
		rs.walkExpr(n.Obj, sc)
		if n.Computed {
			rs.walkExpr(n.Prop, sc)
		}
		if n.Private {
			rs.addRef("#"+n.Name, sc)
		}
	case *parser.OptionalChain:
		rs.walkExpr(n.X, sc)
	case *parser.SeqExpr:
		rs.walkExprs(n.List, sc)
	case *parser.SpreadElement:
		rs.walkExpr(n.X, sc)
	case *parser.YieldExpr:
		rs.walkExpr(n.X, sc)
	case *parser.AwaitExpr:
		rs.walkExpr(n.X, sc)
	case *parser.ImportCall:
		rs.walkExpr(n.X, sc)
		rs.walkExpr(n.Options, sc)
	case *parser.ObjectPattern, *parser.ArrayPattern, *parser.AssignPattern, *parser.RestElement:
		rs.walkPattern(e, sc)
	}
}

// walkFunc analyzes a nested function.
func (rs *resolver) walkFunc(f *parser.Func, outer *scope) *funcState {
	fs := rs.c.newFuncState(f, outer.fn)
	rs.c.funcStates[f] = fs
	sc := newScope(scFunc, outer, fs)
	fs.scope = sc
	rs.c.scopes[f] = sc
	isArrow := f.Kind == parser.FuncArrow
	if !isArrow {
		rs.declarePseudoVars(fs, sc)
	}
	// parameters
	for i, p := range f.Params {
		_ = i
		parser.WalkPatternNames(p, func(id *parser.Identifier) {
			v := sc.declare(id.Name, vkParam)
			v.kind = vkParam
		})
	}
	// arguments object
	if !isArrow && f.Kind != parser.FuncClassFieldInit && f.Kind != parser.FuncStaticBlock {
		if _, isParam := sc.vars["arguments"]; !isParam {
			hasFuncDecl := false
			for _, st := range f.Body {
				if fd, ok := st.(*parser.FuncDecl); ok && fd.F.Name.Name == "arguments" {
					hasFuncDecl = true
				}
			}
			if !hasFuncDecl {
				sc.declare("arguments", vkArguments)
			}
		}
	}
	// var declarations
	collectVarNames(f.Body, func(id *parser.Identifier) {
		if v, ok := sc.vars[id.Name]; ok {
			if v.kind == vkArguments {
				v.kind = vkArguments
			}
			return
		}
		sc.declare(id.Name, vkVar)
	}, func(fd *parser.FuncDecl) {
		if !fs.strict && !fd.F.IsAsync && !fd.F.IsGenerator {
			if _, ok := sc.vars[fd.F.Name.Name]; !ok {
				sc.declare(fd.F.Name.Name, vkVar)
			}
			if sc.annexB == nil {
				sc.annexB = map[string]bool{}
			}
			sc.annexB[fd.F.Name.Name] = true
		}
	})
	// top-level function declarations
	for _, st := range f.Body {
		st2 := st
		for {
			if ls, ok := st2.(*parser.LabeledStmt); ok {
				st2 = ls.Body
				continue
			}
			break
		}
		if fd, ok := st2.(*parser.FuncDecl); ok {
			v := sc.declare(fd.F.Name.Name, vkFunc)
			if v.kind == vkParam || v.kind == vkArguments {
				v.kind = vkFunc
			}
			sc.funcDecls = append(sc.funcDecls, fd)
		}
	}
	// lexical declarations of the body
	for _, st := range f.Body {
		switch n := st.(type) {
		case *parser.VarDecl:
			if n.Kind != parser.DeclVar {
				for _, d := range n.List {
					parser.WalkPatternNames(d.Target, func(id *parser.Identifier) {
						if old, ok := sc.vars[id.Name]; ok && old.kind != vkHidden && old.kind != vkArguments {
							rs.c.syntaxErrorAt(id.Pos(), "redeclaration of '"+id.Name+"'")
						}
					})
				}
			}
		case *parser.ClassDecl:
			if n.C.Name != nil {
				if old, ok := sc.vars[n.C.Name.Name]; ok && old.kind != vkHidden && old.kind != vkArguments {
					rs.c.syntaxErrorAt(n.Pos(), "redeclaration of '"+n.C.Name.Name+"'")
				}
			}
		}
		rs.declareLexicalStmt(st, sc, true)
	}
	// named function expression binding
	if f.Name != nil && !f.IsDecl && f.Kind != parser.FuncArrow {
		if _, ok := sc.vars[f.Name.Name]; !ok {
			v := sc.declare(f.Name.Name, vkFuncName)
			v.isConst = true
		}
	}
	// walk params & body
	for _, p := range f.Params {
		rs.walkPattern(p, sc)
	}
	switch f.Kind {
	case parser.FuncClassConstructor:
		rs.addRef("this", sc)
		rs.addRef("<func>", sc)
	case parser.FuncDerivedConstructor:
		rs.addRef("this", sc)
		if f.Class != nil && f.Class.Constructor == nil {
			rs.addRef("<func>", sc)
			rs.addRef("new.target", sc)
		}
	case parser.FuncClassFieldInit:
		rs.addRef("this", sc)
		rs.addRef("<home>", sc)
	}
	if f.ExprBody != nil {
		rs.walkExpr(f.ExprBody, sc)
	} else {
		rs.walkStmts(f.Body, sc)
	}
	if fs.hasEval && !fs.strict {
		sc.varObj = &variable{name: "<varobj>", kind: vkHidden, sc: sc, cloIdx: -1, modCell: -1}
	}
	return fs
}

// walkClass analyzes a class definition.
func (rs *resolver) walkClass(cd *parser.ClassDef, outer *scope) {
	if cd.Super != nil {
		// the heritage is evaluated in the class scope (name in TDZ)
	}
	csc := newScope(scClass, outer, outer.fn)
	rs.c.scopes[cd] = csc
	if cd.Name != nil {
		csc.declare(cd.Name.Name, vkClassName)
	}
	fieldKey := 0
	for _, m := range cd.Members {
		if m.Private {
			v := csc.declare("#"+m.Key, vkHidden)
			v.used = true
		}
		if m.Computed && (m.Kind == parser.ClassField || m.Kind == parser.ClassAccessor) {
			v := csc.declare(fieldKeyName(fieldKey), vkHidden)
			v.used = true
			v.captured = true
			fieldKey++
		}
	}
	if cd.Super != nil {
		rs.walkExpr(cd.Super, csc)
	}
	// constructor
	ctor := cd.Constructor
	if ctor == nil {
		ctor = rs.c.defaultConstructor(cd)
	}
	rs.walkFunc(ctor, csc)
	for _, m := range cd.Members {
		if m.Computed {
			rs.walkExpr(m.KeyExpr, csc)
		}
		switch m.Kind {
		case parser.ClassMethod, parser.ClassGetter, parser.ClassSetter:
			rs.walkFunc(m.Func, csc)
		case parser.ClassStaticBlock:
		}
	}
	// synthetic initializer functions
	inst, stat := rs.c.classInitFuncs(cd)
	if inst != nil {
		fs := rs.walkFunc(inst, csc)
		_ = fs
		for _, m := range cd.Members {
			if !m.Static && (m.Kind == parser.ClassField || m.Kind == parser.ClassAccessor) && m.Value != nil {
				rs.walkExpr(m.Value, rs.c.scopes[inst])
			}
		}
		rs.addRef("this", rs.c.scopes[inst])
	}
	if stat != nil {
		ssc := rs.c.scopes[rs.walkFuncNode(stat, csc)]
		for _, m := range cd.Members {
			if m.Static {
				switch m.Kind {
				case parser.ClassField, parser.ClassAccessor:
					if m.Value != nil {
						rs.walkExpr(m.Value, ssc)
					}
				case parser.ClassStaticBlock:
					rs.walkFunc(m.Func, ssc)
				}
			}
		}
		rs.addRef("this", ssc)
	}
}

func (rs *resolver) walkFuncNode(f *parser.Func, outer *scope) *parser.Func {
	rs.walkFunc(f, outer)
	return f
}

// resolve resolves all recorded references, marking captured variables.
func (rs *resolver) resolve() {
	for _, r := range rs.refs {
		rs.resolveRef(r.name, r.sc)
	}
	for _, es := range rs.evalSites {
		for s := es.sc; s != nil; s = s.parent {
			for _, v := range s.order {
				v.used = true
				v.captured = true
			}
			if s.withVar != nil {
				s.withVar.used = true
				s.withVar.captured = true
			}
			if s.varObj != nil {
				s.varObj.used = true
				s.varObj.captured = true
			}
		}
	}
}

func (rs *resolver) resolveRef(name string, sc *scope) *variable {
	fn := sc.fn
	for s := sc; s != nil; s = s.parent {
		if s.withVar != nil {
			s.withVar.used = true
			if s.fn != fn {
				s.withVar.captured = true
			}
		}
		if s.varObj != nil {
			s.varObj.used = true
			if s.fn != fn {
				s.varObj.captured = true
			}
		}
		if v, ok := s.vars[name]; ok {
			v.used = true
			if v.sc.fn != fn {
				v.captured = true
			}
			return v
		}
	}
	return nil
}
