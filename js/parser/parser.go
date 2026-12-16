package parser

import (
	"strings"
	"unicode/utf8"
)

// Options controls parsing.
type Options struct {
	File   string
	Module bool
	// Strict starts parsing in strict mode.
	Strict bool
	// The following apply to direct eval code, which inherits the context
	// of the calling function.
	AllowNewTarget     bool
	AllowSuperProperty bool
	AllowSuperCall     bool
	InClassFieldInit   bool
	// AllowReturn permits a top-level return (used for function bodies).
	AllowReturn bool
	// AllowAwait parses the program as the body of an async function.
	AllowAwait bool
	// AllowYield parses the program as the body of a generator.
	AllowYield bool
}

type labelInfo struct {
	name      string
	iteration bool
}

type fnCtx struct {
	parent         *fnCtx
	strict         bool
	isAsync        bool
	isGenerator    bool
	isArrow        bool
	kind           FuncKind
	allowSuperCall bool
	allowSuperProp bool
	allowNewTarget bool
	allowReturn    bool
	inClassField   bool
	labels         []labelInfo
	breakDepth     int // enclosing breakable statements
	iterDepth      int // enclosing loops
	// inParams is set while parsing formal parameters
	inParams bool
}

// Parser is a recursive-descent JavaScript parser.
type Parser struct {
	// moduleTop is set while a module's top-level statement list item is
	// parsed (import / export declarations are only allowed there)
	moduleTop bool
	lex       *Lexer
	tok       Token
	ahead     []Token
	prevEnd   int
	prev      Token // the token before tok
	fni       fniState
	fniPIFE   bool // the function about to be parsed is compiled eagerly
	// likelyCalled is the position of a function V8 guesses is called right
	// away, and so compiles eagerly: one right after a grouping '(' or '!'.
	likelyCalled int
	// fniSpecAt is the position of a function that the language names
	// fniSpecName (var X = function () {}).
	fniSpecAt   int
	fniSpecName string
	fniClass    string // the class whose constructor is about to be parsed
	// fniClassName is the name of the class being parsed
	fniClassName string
	ctx          *fnCtx
	opts         Options
	parens       map[Expr]bool
	depth        int
	module       bool
	tla          bool

	labelSetStart      int
	noInArrow          bool
	allowAnonClassDecl bool
	dupProto           []int
}

const maxDepth = 2000

// Parse parses a script or module.
func Parse(src string, opts Options) (prog *Program, err error) {
	p := &Parser{lex: NewLexer(src, opts.File), opts: opts, parens: map[Expr]bool{}, module: opts.Module, labelSetStart: -1, likelyCalled: -1, fniSpecAt: -1}
	if opts.Module {
		p.lex.allowHTMLComments = false
	}
	defer func() {
		if r := recover(); r != nil {
			if lp, ok := r.(lexPanic); ok {
				prog = nil
				err = lp.err
				return
			}
			panic(r)
		}
	}()
	p.ctx = &fnCtx{
		strict:         opts.Strict || opts.Module,
		allowNewTarget: opts.AllowNewTarget,
		allowSuperProp: opts.AllowSuperProperty,
		allowSuperCall: opts.AllowSuperCall,
		inClassField:   opts.InClassFieldInit,
		allowReturn:    opts.AllowReturn,
		isAsync:        opts.AllowAwait,
		isGenerator:    opts.AllowYield,
	}
	p.next()
	prog = &Program{Source: src, File: opts.File, IsModule: opts.Module, lexer: p.lex}
	prog.Body = p.parseDirectivesAndBody(EOF, nil)
	prog.Strict = p.ctx.strict
	prog.HasTopLevelAwait = p.tla
	prog.SourceURL = p.lex.sourceURL
	return prog, nil
}

// ParseFunctionParts parses the parameter list and body given to the
// Function constructor, returning the parsed function. kind selects the
// function flavor ("function", "generator", "async", "asyncGenerator").
func ParseFunctionParts(params, body, kind, file string) (*Func, string, error) {
	prefix := "function"
	switch kind {
	case "generator":
		prefix = "function*"
	case "async":
		prefix = "async function"
	case "asyncGenerator":
		prefix = "async function*"
	}
	src := "(" + prefix + " anonymous(" + params + "\n) {\n" + body + "\n})"
	// Validate the parameter and body separately to reject injection like
	// params = "){" ... by checking that the parsed function spans the text.
	prog, err := Parse(src, Options{File: file})
	if err != nil {
		return nil, src, err
	}
	if len(prog.Body) != 1 {
		return nil, src, &SyntaxError{Msg: "invalid function source", File: file, Line: 1, Column: 1}
	}
	es, ok := prog.Body[0].(*ExprStmt)
	if !ok {
		return nil, src, &SyntaxError{Msg: "invalid function source", File: file, Line: 1, Column: 1}
	}
	fl, ok := es.X.(*FuncLit)
	if !ok || fl.F.End != len(src)-1 {
		return nil, src, &SyntaxError{Msg: "invalid function source", File: file, Line: 1, Column: 1}
	}
	// the body must parse on its own (no "}{" tricks)
	if _, err := Parse(body, Options{File: file, AllowReturn: true, AllowAwait: kind == "async" || kind == "asyncGenerator",
		AllowYield: kind == "generator" || kind == "asyncGenerator"}); err != nil {
		if strings.Contains(err.Error(), "SyntaxError") {
			return nil, src, err
		}
	}
	return fl.F, src, nil
}

func (p *Parser) errorAt(off int, msg string) {
	p.lex.errorAt(off, msg)
}

func (p *Parser) unexpected() {
	if p.tok.Type == EOF {
		p.errorAt(p.tok.Pos, "unexpected end of input")
	}
	p.errorAt(p.tok.Pos, "unexpected token '"+p.tokText(p.tok)+"'")
}

func (p *Parser) tokText(t Token) string {
	if t.End > t.Pos && t.End <= len(p.lex.src) {
		return p.lex.src[t.Pos:t.End]
	}
	return t.Type.String()
}

func (p *Parser) next() {
	p.prevEnd = p.tok.End
	p.prev = p.tok
	if len(p.ahead) > 0 {
		p.tok = p.ahead[0]
		p.ahead = p.ahead[1:]
		return
	}
	p.tok = p.lex.Next()
}

func (p *Parser) peek() Token {
	if len(p.ahead) == 0 {
		p.ahead = append(p.ahead, p.lex.Next())
	}
	return p.ahead[0]
}

func (p *Parser) peek2() Token {
	for len(p.ahead) < 2 {
		p.ahead = append(p.ahead, p.lex.Next())
	}
	return p.ahead[1]
}

func (p *Parser) expect(t Tok) Token {
	if p.tok.Type != t {
		if p.tok.Type == EOF {
			p.errorAt(p.tok.Pos, "unexpected end of input")
		}
		p.errorAt(p.tok.Pos, "expecting '"+t.String()+"'")
	}
	p.checkEscapedKeyword()
	tok := p.tok
	p.next()
	return tok
}

func (p *Parser) eat(t Tok) bool {
	if p.tok.Type == t {
		p.checkEscapedKeyword()
		p.next()
		return true
	}
	return false
}

// checkEscapedKeyword rejects a reserved word spelled with escapes where it
// is used as a keyword (await and yield are contextual: checked by callers).
func (p *Parser) checkEscapedKeyword() {
	if t := p.tok; t.Escaped && t.Type.IsKeyword() && t.Type != Await && t.Type != Yield {
		p.errorAt(t.Pos, "keyword must not contain escaped characters")
	}
}

func (p *Parser) isIdentName(name string) bool {
	return p.tok.Type == Ident && p.tok.Value == name && !p.tok.Escaped
}

func (p *Parser) semicolon() {
	if p.tok.Type == Semicolon {
		p.next()
		return
	}
	if p.tok.Type == RBrace || p.tok.Type == EOF || p.tok.NewlineBefore {
		return
	}
	p.unexpected()
}

func (p *Parser) enter() {
	p.depth++
	if p.depth > maxDepth {
		p.errorAt(p.tok.Pos, "too many nested expressions or statements")
	}
}

func (p *Parser) leave() { p.depth-- }

var strictReserved = map[string]bool{
	"implements": true, "interface": true, "let": true, "package": true,
	"private": true, "protected": true, "public": true, "static": true, "yield": true,
}

// identifier token usable as an IdentifierReference / BindingIdentifier in
// the current context?
func (p *Parser) isIdentTok(t Token) bool {
	switch t.Type {
	case Ident:
		if p.ctx.strict && strictReserved[t.Value] {
			return false
		}
		return true
	case Yield:
		return !p.ctx.isGenerator && !p.ctx.strict
	case Await:
		return !p.ctx.isAsync && !p.module && !(p.ctx.inClassField && p.ctx.kind == FuncStaticBlock)
	case Let:
		return false
	}
	return false
}

// Let is not a token type; declared for clarity.
const Let Tok = -1

func (p *Parser) checkBindingName(name string, off int, lexical bool) {
	if p.ctx.strict {
		if name == "eval" || name == "arguments" {
			p.errorAt(off, "invalid binding name '"+name+"' in strict mode")
		}
		if strictReserved[name] {
			p.errorAt(off, "'"+name+"' is a reserved identifier")
		}
	}
	if lexical && name == "let" {
		p.errorAt(off, "'let' is not a valid lexically bound name")
	}
	if name == "await" && (p.ctx.isAsync || p.module) {
		p.errorAt(off, "'await' is a reserved identifier")
	}
	if name == "yield" && (p.ctx.isGenerator || p.ctx.strict) {
		p.errorAt(off, "'yield' is a reserved identifier")
	}
}

func (p *Parser) parseIdentName() (string, int) {
	// any IdentifierName including reserved words
	t := p.tok
	if t.Type == Ident || t.Type.IsKeyword() {
		p.next()
		return p.tokIdentName(t), t.Pos
	}
	p.unexpected()
	return "", 0
}

func (p *Parser) tokIdentName(t Token) string {
	if t.Type == Ident || t.Value != "" {
		return t.Value // decoded (escapes)
	}
	return p.lex.src[t.Pos:t.End]
}

// parseBindingIdent parses a BindingIdentifier.
func (p *Parser) parseBindingIdent(lexical bool) *Identifier {
	t := p.tok
	if !p.isIdentTok(t) {
		if t.Type == Ident && p.ctx.strict && strictReserved[t.Value] {
			p.errorAt(t.Pos, "'"+t.Value+"' is a reserved identifier")
		}
		if t.Type == Yield || t.Type == Await {
			p.errorAt(t.Pos, "'"+p.tokText(t)+"' is a reserved identifier")
		}
		p.unexpected()
	}
	name := p.tokIdentName(t)
	if t.Escaped && t.Type == Ident {
		if _, kw := keywords[name]; kw {
			p.errorAt(t.Pos, "keyword must not contain escaped characters")
		}
	}
	p.checkBindingName(name, t.Pos, lexical)
	p.next()
	return &Identifier{pos{t.Pos}, name}
}

// ---------------------------------------------------------------------------
// Statements

func (p *Parser) parseDirectivesAndBody(end Tok, onStrict func(off int)) []Stmt {
	var body []Stmt
	directives := true
	octalBefore := -1
	for p.tok.Type != end {
		if directives {
			if p.tok.Type == String {
				t := p.tok
				raw := p.lex.src[t.Pos:t.End]
				pk := p.peek()
				isDirective := pk.Type == Semicolon || pk.Type == RBrace || pk.Type == EOF || pk.NewlineBefore
				if isDirective {
					switch pk.Type {
					case Dot, LBracket, LParen, Plus, Minus, Comma, Question, Assign:
						if !pk.NewlineBefore || pk.Type != LParen {
							isDirective = false
						}
					}
				}
				if isDirective && pk.NewlineBefore && pk.Type != Semicolon && pk.Type != RBrace && pk.Type != EOF {
					// a following token on a new line might continue the expression
					switch pk.Type {
					case Dot, LBracket, LParen, Plus, Minus, Comma, Question, Assign, Star, Slash, Percent,
						Lt, Gt, Le, Ge, Eq, Ne, StrictEq, StrictNe, And, Or, Nullish, BitAnd, BitOr, BitXor,
						Template, In, Instanceof:
						isDirective = false
					}
				}
				if isDirective {
					if t.OctalEscape && octalBefore < 0 {
						octalBefore = t.Pos
					}
					if raw == `"use strict"` || raw == `'use strict'` {
						p.ctx.strict = true
						if onStrict != nil {
							onStrict(t.Pos) // also in strict code (non-simple parameters)
						}
						if octalBefore >= 0 {
							p.errorAt(octalBefore, "octal escape sequences are not allowed in strict mode")
						}
					}
					p.moduleTop = p.module && end == EOF && p.ctx.parent == nil
					stmt := p.parseStatementListItem()
					body = append(body, stmt)
					continue
				}
			}
			directives = false
		}
		p.moduleTop = p.module && end == EOF && p.ctx.parent == nil
		body = append(body, p.parseStatementListItem())
	}
	return body
}

func (p *Parser) parseStatementListItem() Stmt {
	top := p.moduleTop
	p.moduleTop = false
	p.checkEscapedKeyword()
	switch p.tok.Type {
	case Function:
		return p.parseFunctionDecl(false, p.tok.Pos)
	case Class:
		return p.parseClassDecl()
	case Const:
		d := p.parseVarDecl(DeclConst, false)
		p.semicolon()
		return d
	case Import:
		pk := p.peek()
		if pk.Type != LParen && pk.Type != Dot {
			if !p.module {
				p.errorAt(p.tok.Pos, "import statement only allowed in modules")
			}
			if !top {
				p.errorAt(p.tok.Pos, "import declarations may only appear at the top level of a module")
			}
			return p.parseImportDecl()
		}
	case Export:
		if !p.module {
			p.errorAt(p.tok.Pos, "export statement only allowed in modules")
		}
		if !top {
			p.errorAt(p.tok.Pos, "export declarations may only appear at the top level of a module")
		}
		return p.parseExportDecl()
	case Ident:
		if p.tok.Escaped {
			break
		}
		switch p.tok.Value {
		case "let":
			if p.isLetDecl() {
				d := p.parseVarDecl(DeclLet, false)
				p.semicolon()
				return d
			}
		case "async":
			pk := p.peek()
			if pk.Type == Function && !pk.NewlineBefore {
				start := p.tok.Pos
				p.next()
				return p.parseFunctionDecl(true, start)
			}
		case "using":
			if p.isUsingDecl() {
				d := p.parseVarDecl(DeclUsing, false)
				p.semicolon()
				return d
			}
		}
	case Await:
		if p.isAwaitUsingDecl() {
			d := p.parseVarDecl(DeclAwaitUsing, false)
			p.semicolon()
			return d
		}
	}
	return p.parseStatement()
}

func (p *Parser) isLetDecl() bool {
	pk := p.peek()
	switch pk.Type {
	case LBracket, LBrace:
		return true
	case Ident, Yield, Await:
		if pk.Type == Ident && (pk.Value == "in" || pk.Value == "instanceof") {
			return false
		}
		if pk.NewlineBefore && pk.Type == Ident && pk.Value == "of" {
			return false
		}
		return true
	}
	if pk.Type.IsKeyword() && !pk.NewlineBefore {
		if pk.Type == In || pk.Type == Instanceof {
			return false
		}
		return true // let if → error later
	}
	return false
}

func (p *Parser) isUsingDecl() bool {
	pk := p.peek()
	if pk.NewlineBefore {
		return false
	}
	if pk.Type == Ident && !(pk.Value == "in" && !pk.Escaped) {
		if pk.Value == "of" {
			// `using of` ... only a declaration if followed by = (rare)
			pk2 := p.peek2()
			return pk2.Type == Assign
		}
		return true
	}
	return pk.Type == Yield || pk.Type == Await
}

func (p *Parser) isAwaitUsingDecl() bool {
	if !(p.ctx.isAsync || p.module) {
		return false
	}
	pk := p.peek()
	if pk.Type != Ident || pk.Value != "using" || pk.NewlineBefore || pk.Escaped {
		return false
	}
	pk2 := p.peek2()
	return !pk2.NewlineBefore && (pk2.Type == Ident || pk2.Type == Yield || pk2.Type == Await)
}

func (p *Parser) parseStatement() Stmt {
	p.enter()
	defer p.leave()
	p.checkEscapedKeyword()
	t := p.tok
	switch t.Type {
	case LBrace:
		return p.parseBlock()
	case Semicolon:
		p.next()
		return &EmptyStmt{pos{t.Pos}}
	case Var:
		d := p.parseVarDecl(DeclVar, false)
		p.semicolon()
		return d
	case If:
		return p.parseIf()
	case For:
		return p.parseFor()
	case While:
		p.next()
		p.expect(LParen)
		test := p.parseExpression(false)
		p.expect(RParen)
		body := p.parseLoopBody()
		return &WhileStmt{pos{t.Pos}, test, body}
	case Do:
		p.next()
		body := p.parseLoopBody()
		if p.tok.Type != While {
			p.unexpected()
		}
		p.next()
		p.expect(LParen)
		test := p.parseExpression(false)
		p.expect(RParen)
		p.eat(Semicolon)
		return &DoWhileStmt{pos{t.Pos}, body, test}
	case Continue:
		p.next()
		s := &ContinueStmt{pos: pos{t.Pos}}
		if p.isLabelTok() && !p.tok.NewlineBefore {
			s.Label = p.tokIdentName(p.tok)
			found := false
			for i := len(p.ctx.labels) - 1; i >= 0; i-- {
				if p.ctx.labels[i].name == s.Label {
					if !p.ctx.labels[i].iteration {
						p.errorAt(p.tok.Pos, "continue target is not a loop")
					}
					found = true
					break
				}
			}
			if !found {
				p.errorAt(p.tok.Pos, "undefined label '"+s.Label+"'")
			}
			p.next()
		} else if p.ctx.iterDepth == 0 {
			p.errorAt(t.Pos, "continue must be inside a loop")
		}
		p.semicolon()
		return s
	case Break:
		p.next()
		s := &BreakStmt{pos: pos{t.Pos}}
		if p.isLabelTok() && !p.tok.NewlineBefore {
			s.Label = p.tokIdentName(p.tok)
			found := false
			for _, l := range p.ctx.labels {
				if l.name == s.Label {
					found = true
				}
			}
			if !found {
				p.errorAt(p.tok.Pos, "undefined label '"+s.Label+"'")
			}
			p.next()
		} else if p.ctx.breakDepth == 0 {
			p.errorAt(t.Pos, "break must be inside a loop or switch")
		}
		p.semicolon()
		return s
	case Return:
		if !p.ctx.allowReturn {
			p.errorAt(t.Pos, "return not in a function")
		}
		p.next()
		s := &ReturnStmt{pos: pos{t.Pos}}
		if p.tok.Type != Semicolon && p.tok.Type != RBrace && p.tok.Type != EOF && !p.tok.NewlineBefore {
			s.X = p.parseExpression(false)
		}
		p.semicolon()
		return s
	case Throw:
		p.next()
		if p.tok.NewlineBefore {
			p.errorAt(p.tok.Pos, "line terminator not allowed after throw")
		}
		x := p.parseExpression(false)
		p.semicolon()
		return &ThrowStmt{pos{t.Pos}, x}
	case Try:
		return p.parseTry()
	case Switch:
		return p.parseSwitch()
	case With:
		if p.ctx.strict {
			p.errorAt(t.Pos, "with statement not allowed in strict mode")
		}
		p.next()
		p.expect(LParen)
		obj := p.parseExpression(false)
		p.expect(RParen)
		body := p.parseStatement()
		p.checkLabelledFunction(body)
		return &WithStmt{pos{t.Pos}, obj, body}
	case Debugger:
		p.next()
		p.semicolon()
		return &DebuggerStmt{pos{t.Pos}}
	case Function:
		// function declarations are only allowed in statement lists, if
		// bodies and labelled statements (Annex B), handled by the callers
		if p.ctx.strict {
			p.errorAt(t.Pos, "function declarations are not allowed in this context in strict mode")
		}
		p.errorAt(t.Pos, "function declaration not allowed in statement position")
	case Class:
		p.errorAt(t.Pos, "class declaration not allowed in statement position")
	case Const:
		p.errorAt(t.Pos, "lexical declaration not allowed in statement position")
	case Import:
		pk := p.peek()
		if pk.Type != LParen && pk.Type != Dot {
			p.errorAt(t.Pos, "import declaration not allowed here")
		}
	case Ident:
		if t.Value == "let" && !t.Escaped {
			pk := p.peek()
			if pk.Type == LBracket {
				p.errorAt(t.Pos, "lexical declaration not allowed in statement position")
			}
		}
		if t.Value == "async" && !t.Escaped {
			pk := p.peek()
			if pk.Type == Function && !pk.NewlineBefore {
				p.errorAt(t.Pos, "async function declaration not allowed in statement position")
			}
		}
	}
	// labeled statement?
	if p.isLabelTok() {
		pk := p.peek()
		if pk.Type == Colon {
			name := p.tokIdentName(p.tok)
			if p.tok.Type == Ident && p.tok.Escaped {
				if _, kw := keywords[name]; kw {
					p.errorAt(p.tok.Pos, "keyword must not contain escaped characters")
				}
			}
			for _, l := range p.ctx.labels {
				if l.name == name {
					p.errorAt(p.tok.Pos, "duplicate label '"+name+"'")
				}
			}
			p.next()
			p.next()
			p.ctx.labels = append(p.ctx.labels, labelInfo{name, false})
			if p.labelSetStart < 0 {
				p.labelSetStart = len(p.ctx.labels) - 1
			}
			if p.tok.Type == For || p.tok.Type == While || p.tok.Type == Do {
				for i := p.labelSetStart; i < len(p.ctx.labels); i++ {
					p.ctx.labels[i].iteration = true
				}
			}
			bodyIsLabel := p.isLabelTok() && p.peek().Type == Colon
			if !bodyIsLabel {
				p.labelSetStart = -1
			}
			var body Stmt
			if p.tok.Type == Function {
				if p.ctx.strict {
					p.errorAt(p.tok.Pos, "function declarations are not allowed in labeled statements in strict mode")
				}
				body = p.parseFunctionDecl(false, p.tok.Pos)
			} else {
				body = p.parseStatement()
			}
			p.ctx.labels = p.ctx.labels[:len(p.ctx.labels)-1]
			return &LabeledStmt{pos{t.Pos}, name, body}
		}
	}
	x := p.parseExpression(false)
	p.semicolon()
	return &ExprStmt{pos{t.Pos}, x}
}

func (p *Parser) isLabelTok() bool {
	t := p.tok
	if t.Type == Ident {
		return !(p.ctx.strict && strictReserved[t.Value])
	}
	if t.Type == Yield {
		return !p.ctx.isGenerator && !p.ctx.strict
	}
	if t.Type == Await {
		return !p.ctx.isAsync && !p.module
	}
	return false
}

func (p *Parser) parseLoopBody() Stmt {
	p.ctx.breakDepth++
	p.ctx.iterDepth++
	s := p.parseStatement()
	p.ctx.breakDepth--
	p.ctx.iterDepth--
	if fd, ok := s.(*FuncDecl); ok {
		p.errorAt(fd.Pos(), "function declaration not allowed as loop body")
	}
	p.checkLabelledFunction(s)
	return s
}

// checkLabelledFunction rejects a labelled function declaration as the body
// of an if, with or iteration statement (IsLabelledFunction).
func (p *Parser) checkLabelledFunction(s Stmt) {
	ls, ok := s.(*LabeledStmt)
	for ok {
		if fd, isFn := ls.Body.(*FuncDecl); isFn {
			p.errorAt(fd.Pos(), "labelled function declaration not allowed here")
		}
		ls, ok = ls.Body.(*LabeledStmt)
	}
}

func (p *Parser) parseBlock() *BlockStmt {
	t := p.expect(LBrace)
	b := &BlockStmt{pos: pos{t.Pos}}
	for p.tok.Type != RBrace {
		if p.tok.Type == EOF {
			p.unexpected()
		}
		b.Body = append(b.Body, p.parseStatementListItem())
	}
	p.next()
	return b
}

func (p *Parser) parseIf() Stmt {
	t := p.tok
	p.next()
	p.expect(LParen)
	test := p.parseExpression(false)
	p.expect(RParen)
	cons := p.parseIfBody()
	var alt Stmt
	if p.eat(Else) {
		alt = p.parseIfBody()
	}
	return &IfStmt{pos{t.Pos}, test, cons, alt}
}

func (p *Parser) parseIfBody() Stmt {
	if p.tok.Type == Function && !p.ctx.strict {
		// Annex B.3.4: FunctionDeclarations in IfStatement clauses
		f := p.parseFunctionDecl(false, p.tok.Pos)
		return &BlockStmt{pos{f.Pos()}, []Stmt{f}}
	}
	s := p.parseStatement()
	p.checkLabelledFunction(s)
	return s
}

func (p *Parser) parseVarDecl(kind DeclKind, noIn bool) *VarDecl {
	t := p.tok
	p.next()
	if kind == DeclAwaitUsing {
		p.next() // using
	}
	d := &VarDecl{pos: pos{t.Pos}, Kind: kind}
	for {
		dp := p.tok.Pos
		var target Expr
		if kind == DeclUsing || kind == DeclAwaitUsing {
			target = p.parseBindingIdent(true)
		} else {
			target = p.parseBindingTarget(kind != DeclVar)
		}
		decl := &Declarator{pos: pos{dp}, Target: target}
		if p.eat(Assign) {
			top := p.fniEnter()
			if id, ok := target.(*Identifier); ok {
				p.fniPush(id.Name, fniVar)
				p.fniSpecAt, p.fniSpecName = p.tok.Pos, id.Name
			}
			decl.Init = p.parseAssign(noIn)
			if _, ok := target.(*Identifier); ok {
				p.fniInferUnlessCall(decl.Init)
			}
			p.fniExit(top)
		} else if !noIn || !(p.tok.Type == In || p.isIdentName("of")) {
			if kind == DeclConst || kind == DeclUsing || kind == DeclAwaitUsing {
				p.errorAt(p.tok.Pos, "missing initializer in const declaration")
			}
			if _, ok := target.(*Identifier); !ok {
				p.errorAt(p.tok.Pos, "missing initializer in destructuring declaration")
			}
		}
		d.List = append(d.List, decl)
		if !p.eat(Comma) {
			break
		}
	}
	return d
}

// parseBindingTarget parses a BindingIdentifier or BindingPattern.
func (p *Parser) parseBindingTarget(lexical bool) Expr {
	switch p.tok.Type {
	case LBracket:
		return p.parseArrayBindingPattern(lexical)
	case LBrace:
		return p.parseObjectBindingPattern(lexical)
	}
	return p.parseBindingIdent(lexical)
}

func (p *Parser) parseBindingElement(lexical bool) Expr {
	start := p.tok.Pos
	target := p.parseBindingTarget(lexical)
	if p.eat(Assign) {
		def := p.parseAssign(false)
		return &AssignPattern{pos{start}, target, def}
	}
	return target
}

func (p *Parser) parseArrayBindingPattern(lexical bool) Expr {
	t := p.expect(LBracket)
	ap := &ArrayPattern{pos: pos{t.Pos}}
	for p.tok.Type != RBracket {
		if p.tok.Type == Comma {
			p.next()
			ap.Elems = append(ap.Elems, nil)
			continue
		}
		if p.tok.Type == Ellipsis {
			rp := p.tok.Pos
			p.next()
			ap.Rest = &RestElement{pos{rp}, p.parseBindingTarget(lexical)}
			if p.tok.Type == Comma {
				p.errorAt(p.tok.Pos, "rest element must be last element")
			}
			break
		}
		ap.Elems = append(ap.Elems, p.parseBindingElement(lexical))
		if p.tok.Type != RBracket {
			p.expect(Comma)
		}
	}
	p.expect(RBracket)
	return ap
}

func (p *Parser) parseObjectBindingPattern(lexical bool) Expr {
	t := p.expect(LBrace)
	op := &ObjectPattern{pos: pos{t.Pos}}
	for p.tok.Type != RBrace {
		if p.tok.Type == Ellipsis {
			rp := p.tok.Pos
			p.next()
			op.Rest = &RestElement{pos{rp}, p.parseBindingIdent(lexical)}
			break
		}
		pp := &PatternProp{pos: pos{p.tok.Pos}}
		keyTok := p.tok
		key, keyExpr, computed := p.parsePropertyKey()
		pp.Key, pp.KeyExpr, pp.Computed = key, keyExpr, computed
		if p.eat(Colon) {
			pp.Value = p.parseBindingElement(lexical)
		} else {
			// shorthand: key must be an identifier
			if computed || !(keyTok.Type == Ident || keyTok.Type == Yield || keyTok.Type == Await) {
				p.errorAt(keyTok.Pos, "invalid destructuring target")
			}
			if !p.isIdentTok(keyTok) {
				p.errorAt(keyTok.Pos, "'"+key+"' is a reserved identifier")
			}
			if keyTok.Escaped {
				if _, kw := keywords[key]; kw {
					p.errorAt(keyTok.Pos, "keyword must not contain escaped characters")
				}
			}
			p.checkBindingName(key, keyTok.Pos, lexical)
			var target Expr = &Identifier{pos{keyTok.Pos}, key}
			if p.eat(Assign) {
				target = &AssignPattern{pos{keyTok.Pos}, target, p.parseAssign(false)}
			}
			pp.Value = target
		}
		op.Props = append(op.Props, pp)
		if p.tok.Type != RBrace {
			p.expect(Comma)
		}
	}
	p.expect(RBrace)
	return op
}

func (p *Parser) parseFor() Stmt {
	t := p.tok
	p.next()
	isAwait := false
	if p.tok.Type == Await {
		if !p.ctx.isAsync && !(p.module && p.ctx.parent == nil) {
			p.errorAt(p.tok.Pos, "for await is only valid in async functions")
		}
		if p.ctx.parent == nil && p.module {
			p.tla = true
		}
		isAwait = true
		p.next()
	}
	p.expect(LParen)
	var init Node
	if p.tok.Type == Semicolon {
		// no init
	} else {
		var decl *VarDecl
		switch {
		case p.tok.Type == Var:
			decl = p.parseVarDecl(DeclVar, true)
		case p.tok.Type == Const:
			decl = p.parseVarDecl(DeclConst, true)
		case p.isIdentName("let") && p.isLetDeclInFor():
			decl = p.parseVarDecl(DeclLet, true)
		case p.isIdentName("using") && p.isUsingDecl():
			decl = p.parseVarDecl(DeclUsing, true)
		case p.tok.Type == Await && p.isAwaitUsingDecl():
			decl = p.parseVarDecl(DeclAwaitUsing, true)
		}
		if decl != nil {
			if (p.tok.Type == In || p.isIdentName("of")) && len(decl.List) == 1 {
				isOf := p.tok.Type != In
				d0 := decl.List[0]
				if d0.Init != nil {
					// Annex B: for (var x = 1 in obj) allowed in sloppy mode
					_, isId := d0.Target.(*Identifier)
					if isOf || p.ctx.strict || decl.Kind != DeclVar || !isId {
						p.errorAt(d0.Pos(), "for-in/of loop variable declaration may not have an initializer")
					}
				}
				if !isOf && (decl.Kind == DeclUsing || decl.Kind == DeclAwaitUsing) {
					p.errorAt(decl.Pos(), "using declarations are not allowed in for-in")
				}
				return p.parseForInOf(t.Pos, decl, isOf, isAwait)
			}
			for _, d := range decl.List {
				if d.Init == nil {
					if decl.Kind == DeclConst || decl.Kind == DeclUsing || decl.Kind == DeclAwaitUsing {
						p.errorAt(d.Pos(), "missing initializer in const declaration")
					}
					if _, ok := d.Target.(*Identifier); !ok {
						p.errorAt(d.Pos(), "missing initializer in destructuring declaration")
					}
				}
			}
			init = decl
		} else {
			startTok := p.tok
			x := p.parseExpressionNoIn()
			if p.tok.Type == In || p.isIdentName("of") {
				isOf := p.tok.Type != In
				if isOf && startTok.Type == Ident && startTok.Value == "async" && !startTok.Escaped {
					if id, ok := x.(*Identifier); ok && id.Name == "async" && !isAwait {
						p.errorAt(startTok.Pos, "invalid for-of left-hand side")
					}
				}
				if isOf && startTok.Type == Ident && startTok.Value == "let" {
					p.errorAt(startTok.Pos, "invalid for-of left-hand side")
				}
				target := p.toAssignTarget(x, false)
				return p.parseForInOf(t.Pos, target, isOf, isAwait)
			}
			init = x
		}
	}
	if isAwait {
		p.errorAt(t.Pos, "for await requires of")
	}
	p.expect(Semicolon)
	var test, update Expr
	if p.tok.Type != Semicolon {
		test = p.parseExpression(false)
	}
	p.expect(Semicolon)
	if p.tok.Type != RParen {
		update = p.parseExpression(false)
	}
	p.expect(RParen)
	body := p.parseLoopBody()
	return &ForStmt{pos{t.Pos}, init, test, update, body}
}

func (p *Parser) isLetDeclInFor() bool {
	pk := p.peek()
	switch pk.Type {
	case LBracket, LBrace, Yield, Await:
		return true
	case Ident:
		if pk.Value == "in" {
			return false
		}
		if pk.Value == "of" {
			// for (let of ...) is not allowed; for (let of = ...) hmm
			return false
		}
		return true
	}
	return false
}

func (p *Parser) parseExpressionNoIn() Expr {
	return p.parseExpression(true)
}

func (p *Parser) parseForInOf(start int, left Node, isOf, isAwait bool) Stmt {
	p.next() // in / of
	var right Expr
	if isOf {
		right = p.parseAssign(false)
	} else {
		if isAwait {
			p.errorAt(start, "for await requires of")
		}
		right = p.parseExpression(false)
	}
	p.expect(RParen)
	body := p.parseLoopBody()
	if isOf {
		return &ForOfStmt{pos{start}, left, right, body, isAwait}
	}
	return &ForInStmt{pos{start}, left, right, body}
}

func (p *Parser) parseTry() Stmt {
	t := p.tok
	p.next()
	s := &TryStmt{pos: pos{t.Pos}}
	s.Block = p.parseBlock()
	if p.tok.Type == Catch {
		p.next()
		if p.eat(LParen) {
			s.Param = p.parseBindingTarget(true)
			p.expect(RParen)
		}
		s.Handler = p.parseBlock()
	}
	if p.tok.Type == Finally {
		p.next()
		s.Finalizer = p.parseBlock()
	}
	if s.Handler == nil && s.Finalizer == nil {
		p.errorAt(p.tok.Pos, "missing catch or finally after try")
	}
	return s
}

func (p *Parser) parseSwitch() Stmt {
	t := p.tok
	p.next()
	p.expect(LParen)
	disc := p.parseExpression(false)
	p.expect(RParen)
	p.expect(LBrace)
	s := &SwitchStmt{pos: pos{t.Pos}, Disc: disc}
	p.ctx.breakDepth++
	hasDefault := false
	for p.tok.Type != RBrace {
		c := &SwitchCase{pos: pos{p.tok.Pos}}
		if p.eat(Default) {
			if hasDefault {
				p.errorAt(c.Pos(), "duplicate default clause")
			}
			hasDefault = true
		} else {
			p.expect(Case)
			c.Test = p.parseExpression(false)
		}
		p.expect(Colon)
		for p.tok.Type != Case && p.tok.Type != Default && p.tok.Type != RBrace {
			if p.tok.Type == EOF {
				p.unexpected()
			}
			c.Body = append(c.Body, p.parseStatementListItem())
		}
		s.Cases = append(s.Cases, c)
	}
	p.ctx.breakDepth--
	p.next()
	return s
}

// ---------------------------------------------------------------------------
// Functions

func (p *Parser) parseFunctionDecl(isAsync bool, start int) Stmt {
	p.expect(Function)
	isGen := p.eat(Star)
	var name *Identifier
	// the name of a declaration is bound in the enclosing scope, so it is
	// validated in the enclosing context
	if p.tok.Type != LParen {
		name = p.parseBindingIdent(false)
	} else {
		p.errorAt(p.tok.Pos, "function name expected")
	}
	f := p.parseFunctionRest(start, name, FuncNormal, isAsync, isGen)
	f.IsDecl = true
	return &FuncDecl{pos{start}, f}
}

func (p *Parser) parseFunctionExpr(isAsync bool, start int) Expr {
	pife := p.likelyCalled == start // (function () {...}) is compiled eagerly
	p.expect(Function)
	isGen := p.eat(Star)
	var name *Identifier
	if p.tok.Type != LParen {
		// the name of a function expression is in the function's own scope
		save := p.ctx
		tmp := *p.ctx
		tmp.isAsync, tmp.isGenerator = isAsync, isGen
		p.ctx = &tmp
		name = p.parseBindingIdent(false)
		p.ctx = save
	}
	p.fniPIFE = pife
	f := p.parseFunctionRest(start, name, FuncNormal, isAsync, isGen)
	if name == nil {
		p.fniAddFunc(&f.InferredName)
	}
	return &FuncLit{pos{start}, f}
}

// parseFunctionRest parses "(params) { body }".
func (p *Parser) parseFunctionRest(start int, name *Identifier, kind FuncKind, isAsync, isGen bool) *Func {
	f := &Func{pos: pos{start}, Name: name, Kind: kind, IsAsync: isAsync, IsGenerator: isGen, Start: start}
	own := p.fniClass
	if name != nil {
		own = name.Name
	} else if p.fniSpecAt == start {
		own = p.fniSpecName
	}
	pife := p.fniPIFE
	p.fniPIFE, p.fniClass = false, ""
	if !pife {
		defer p.fniBody(own, false)()
	}
	ctx := &fnCtx{
		parent:      p.ctx,
		strict:      p.ctx.strict,
		isAsync:     isAsync,
		isGenerator: isGen,
		kind:        kind,
		allowReturn: true,
	}
	switch kind {
	case FuncMethod, FuncGetter, FuncSetter:
		ctx.allowSuperProp = true
		ctx.allowNewTarget = true
	case FuncClassConstructor:
		ctx.allowSuperProp = true
		ctx.allowNewTarget = true
	case FuncDerivedConstructor:
		ctx.allowSuperProp = true
		ctx.allowSuperCall = true
		ctx.allowNewTarget = true
	default:
		ctx.allowNewTarget = true
	}
	saved := p.ctx
	p.ctx = ctx
	defer func() { p.ctx = saved }()
	p.expect(LParen)
	ctx.inParams = true
	f.Params, f.SimpleParams = p.parseFormalParams()
	ctx.inParams = false
	switch kind {
	case FuncGetter:
		if len(f.Params) != 0 {
			p.errorAt(start, "getter must have no parameters")
		}
	case FuncSetter:
		if len(f.Params) != 1 {
			p.errorAt(start, "setter must have exactly one parameter")
		}
		if _, ok := f.Params[0].(*RestElement); ok {
			p.errorAt(start, "setter parameter cannot be a rest parameter")
		}
	}
	p.expect(LBrace)
	wasStrict := ctx.strict
	f.Body = p.parseDirectivesAndBody(RBrace, func(off int) {
		if !f.SimpleParams {
			p.errorAt(off, "\"use strict\" not allowed in function with non-simple parameters")
		}
	})
	f.Strict = ctx.strict
	if f.Strict && !wasStrict {
		// retroactively validate name and params
		if name != nil {
			p.checkStrictBinding(name.Name, name.Pos())
		}
		for _, prm := range f.Params {
			p.walkPatternNames(prm, func(id *Identifier) { p.checkStrictBinding(id.Name, id.Pos()) })
		}
	}
	p.checkParamDuplicates(f, f.Strict || !f.SimpleParams || kind == FuncArrow || kind == FuncMethod || kind == FuncGetter || kind == FuncSetter || kind == FuncClassConstructor || kind == FuncDerivedConstructor)
	end := p.tok.End
	p.expect(RBrace)
	f.End = end
	return f
}

func (p *Parser) checkStrictBinding(name string, off int) {
	if name == "eval" || name == "arguments" {
		p.errorAt(off, "invalid binding name '"+name+"' in strict mode")
	}
	if strictReserved[name] {
		p.errorAt(off, "'"+name+"' is a reserved identifier")
	}
}

func (p *Parser) checkParamDuplicates(f *Func, strictCheck bool) {
	if !strictCheck {
		return
	}
	seen := map[string]bool{}
	for _, prm := range f.Params {
		p.walkPatternNames(prm, func(id *Identifier) {
			if seen[id.Name] {
				p.errorAt(id.Pos(), "duplicate parameter name '"+id.Name+"'")
			}
			seen[id.Name] = true
		})
	}
}

// walkPatternNames calls fn for every bound identifier in a binding pattern.
func (p *Parser) walkPatternNames(e Expr, fn func(*Identifier)) {
	WalkPatternNames(e, fn)
}

// WalkPatternNames calls fn for every identifier bound by pattern e.
func WalkPatternNames(e Expr, fn func(*Identifier)) {
	switch n := e.(type) {
	case *Identifier:
		fn(n)
	case *AssignPattern:
		WalkPatternNames(n.Target, fn)
	case *RestElement:
		WalkPatternNames(n.Target, fn)
	case *ArrayPattern:
		for _, el := range n.Elems {
			if el != nil {
				WalkPatternNames(el, fn)
			}
		}
		if n.Rest != nil {
			WalkPatternNames(n.Rest, fn)
		}
	case *ObjectPattern:
		for _, pp := range n.Props {
			WalkPatternNames(pp.Value, fn)
		}
		if n.Rest != nil {
			WalkPatternNames(n.Rest, fn)
		}
	}
}

func (p *Parser) parseFormalParams() ([]Expr, bool) {
	var params []Expr
	simple := true
	for p.tok.Type != RParen {
		if p.tok.Type == Ellipsis {
			rp := p.tok.Pos
			p.next()
			params = append(params, &RestElement{pos{rp}, p.parseBindingTarget(false)})
			simple = false
			if p.tok.Type != RParen {
				p.errorAt(p.tok.Pos, "rest parameter must be last formal parameter")
			}
			break
		}
		el := p.parseBindingElement(false)
		if _, ok := el.(*Identifier); !ok {
			simple = false
		}
		params = append(params, el)
		if p.tok.Type != RParen {
			p.expect(Comma)
		}
	}
	p.expect(RParen)
	return params, simple
}

// parseArrowBody parses the body of an arrow function whose params have been
// parsed (and converted) already.
func (p *Parser) parseArrowBody(start int, params []Expr, isAsync bool) Expr {
	if p.tok.NewlineBefore {
		p.errorAt(p.tok.Pos, "line terminator not allowed before =>")
	}
	p.expect(Arrow)
	f := &Func{pos: pos{start}, Params: params, Kind: FuncArrow, IsAsync: isAsync, Start: start}
	f.SimpleParams = true
	for _, prm := range params {
		if _, ok := prm.(*Identifier); !ok {
			f.SimpleParams = false
		}
	}
	ctx := &fnCtx{
		parent:         p.ctx,
		strict:         p.ctx.strict,
		isAsync:        isAsync,
		isArrow:        true,
		kind:           FuncArrow,
		allowSuperCall: p.ctx.allowSuperCall,
		allowSuperProp: p.ctx.allowSuperProp,
		allowNewTarget: p.ctx.allowNewTarget,
		inClassField:   p.ctx.inClassField,
		allowReturn:    true,
	}
	saved := p.ctx
	p.ctx = ctx
	defer func() { p.ctx = saved }()
	restore := func() {}
	if !p.fniPIFE {
		own := ""
		if p.fniSpecAt == start {
			own = p.fniSpecName
		}
		restore = p.fniBody(own, p.tok.Type != LBrace)
	}
	p.fniPIFE = false
	defer func() {
		restore()
		p.fniAddFunc(&f.InferredName)
	}()
	for _, prm := range params {
		WalkPatternNames(prm, func(id *Identifier) {
			if id.Name == "await" && isAsync {
				p.errorAt(id.Pos(), "'await' is a reserved identifier")
			}
			p.checkBindingName(id.Name, id.Pos(), false)
		})
	}
	if p.tok.Type == LBrace {
		p.next()
		wasStrict := ctx.strict
		f.Body = p.parseDirectivesAndBody(RBrace, func(off int) {
			if !f.SimpleParams {
				p.errorAt(off, "\"use strict\" not allowed in function with non-simple parameters")
			}
		})
		if ctx.strict && !wasStrict {
			for _, prm := range params {
				WalkPatternNames(prm, func(id *Identifier) { p.checkStrictBinding(id.Name, id.Pos()) })
			}
		}
		f.End = p.tok.End
		p.expect(RBrace)
	} else {
		f.ExprBody = p.parseAssign(p.noInArrow)
		f.End = p.prevEnd
	}
	f.Strict = ctx.strict
	p.checkParamDuplicates(f, true)
	return &FuncLit{pos{start}, f}
}

// ---------------------------------------------------------------------------
// Classes

func (p *Parser) parseClassDecl() Stmt {
	t := p.tok
	c := p.parseClass(true)
	return &ClassDecl{pos{t.Pos}, c}
}

func (p *Parser) parseClass(isDecl bool) *ClassDef {
	t := p.expect(Class)
	c := &ClassDef{pos: pos{t.Pos}, Start: t.Pos}
	savedStrict := p.ctx.strict
	p.ctx.strict = true
	defer func() { p.ctx.strict = savedStrict }()
	savedClass := p.fniClassName
	p.fniClassName = ""
	defer func() { p.fniClassName = savedClass }()
	if p.tok.Type != LBrace && p.tok.Type != Extends {
		c.Name = p.parseBindingIdent(true)
		p.fniClassName = c.Name.Name
	} else if isDecl && !p.allowAnonClassDecl {
		p.errorAt(p.tok.Pos, "class name expected")
	}
	p.allowAnonClassDecl = false
	if p.eat(Extends) {
		c.Super = p.parseLHSExpression()
		if fl, ok := c.Super.(*FuncLit); ok && fl.F.Kind == FuncArrow && !p.parens[c.Super] {
			p.errorAt(fl.Pos(), "invalid class heritage")
		}
	}
	p.expect(LBrace)
	privNames := map[string]string{}
	for p.tok.Type != RBrace {
		if p.eat(Semicolon) {
			continue
		}
		m := p.parseClassMember(c.Super != nil)
		if m.Private {
			kind := "field"
			switch m.Kind {
			case ClassGetter:
				kind = "get"
			case ClassSetter:
				kind = "set"
			case ClassMethod:
				kind = "method"
			}
			if m.Static {
				kind = "static " + kind
			}
			if prev, ok := privNames[m.Key]; ok {
				okPair := (prev == "get" && kind == "set") || (prev == "set" && kind == "get") ||
					(prev == "static get" && kind == "static set") || (prev == "static set" && kind == "static get")
				if !okPair {
					p.errorAt(m.Pos(), "duplicate private name #"+m.Key)
				}
				privNames[m.Key] = "done"
			} else {
				privNames[m.Key] = kind
			}
		}
		if m.Kind == ClassConstructor {
			if c.Constructor != nil {
				p.errorAt(m.Pos(), "duplicate constructor")
			}
			c.Constructor = m.Func
		}
		c.Members = append(c.Members, m)
	}
	c.End = p.tok.End
	p.next()
	for _, m := range c.Members {
		if m.Func != nil {
			m.Func.Class = c
		}
	}
	return c
}

func (p *Parser) parseClassMember(derived bool) *ClassMember {
	start := p.tok.Pos
	m := &ClassMember{pos: pos{start}}
	// static
	if p.isIdentName("static") {
		pk := p.peek()
		if pk.Type != LParen && pk.Type != Assign && pk.Type != Semicolon && pk.Type != RBrace && !(pk.NewlineBefore && pk.Type != LBrace && pk.Type != LBracket && pk.Type != Star && pk.Type != PrivateName && pk.Type != Ident && pk.Type != String && pk.Type != Number && !pk.Type.IsKeyword()) {
			p.next()
			m.Static = true
			start = p.tok.Pos // the method's source text excludes "static"
			if p.tok.Type == LBrace {
				// static block
				m.Kind = ClassStaticBlock
				m.Func = p.parseStaticBlock()
				return m
			}
		}
	}
	isAsync, isGen := false, false
	kind := ClassMethod
	if p.isIdentName("async") {
		pk := p.peek()
		if pk.Type != LParen && pk.Type != Assign && pk.Type != Semicolon && pk.Type != RBrace && !pk.NewlineBefore {
			p.next()
			isAsync = true
		}
	}
	if p.tok.Type == Star {
		p.next()
		isGen = true
	}
	if !isAsync && !isGen && (p.isIdentName("get") || p.isIdentName("set")) {
		pk := p.peek()
		if pk.Type != LParen && pk.Type != Assign && pk.Type != Semicolon && pk.Type != RBrace && !(pk.NewlineBefore && false) {
			if p.tok.Value == "get" {
				kind = ClassGetter
			} else {
				kind = ClassSetter
			}
			p.next()
		}
	}
	isAccessorKw := false
	if !isAsync && !isGen && kind == ClassMethod && p.isIdentName("accessor") {
		pk := p.peek()
		if pk.Type != LParen && pk.Type != Assign && pk.Type != Semicolon && pk.Type != RBrace && !pk.NewlineBefore {
			p.next()
			isAccessorKw = true
		}
	}
	// key
	if p.tok.Type == PrivateName {
		m.Private = true
		m.Key = p.tok.Value
		if m.Key == "constructor" {
			p.errorAt(p.tok.Pos, "invalid private name #constructor")
		}
		p.next()
	} else {
		m.Key, m.KeyExpr, m.Computed = p.parsePropertyKey()
	}
	if p.tok.Type == LParen {
		fkind := FuncMethod
		switch kind {
		case ClassGetter:
			fkind = FuncGetter
		case ClassSetter:
			fkind = FuncSetter
		}
		isCtor := !m.Static && !m.Computed && !m.Private && m.Key == "constructor"
		if isCtor {
			if kind != ClassMethod || isAsync || isGen {
				p.errorAt(start, "invalid constructor")
			}
			fkind = FuncClassConstructor
			if derived {
				fkind = FuncDerivedConstructor
			}
			kind = ClassConstructor
		}
		if m.Static && !m.Computed && !m.Private && m.Key == "prototype" {
			p.errorAt(start, "invalid static method name 'prototype'")
		}
		m.Kind = kind
		if isCtor && p.fniClassName != "" {
			p.fniClass = p.fniClassName
		} else if !m.Computed && !m.Private {
			p.fniSpecAt, p.fniSpecName = start, m.Key
		}
		m.Func = p.parseFunctionRest(start, nil, fkind, isAsync, isGen)
		return m
	}
	if isAsync || isGen || kind != ClassMethod {
		p.unexpected()
	}
	// field
	if !m.Computed && !m.Private && (m.Key == "constructor" || (m.Static && m.Key == "prototype")) {
		p.errorAt(start, "invalid field name '"+m.Key+"'")
	}
	m.Kind = ClassField
	if isAccessorKw {
		m.Kind = ClassAccessor
	}
	if p.eat(Assign) {
		ctx := &fnCtx{
			parent:         p.ctx,
			strict:         true,
			kind:           FuncClassFieldInit,
			allowSuperProp: true,
			allowNewTarget: true,
			inClassField:   true,
		}
		saved := p.ctx
		p.ctx = ctx
		top := p.fniEnter()
		if !m.Computed {
			key := m.Key
			if m.Private {
				key = "#" + key
			}
			p.fniPush(key, fniLiteral)
		}
		m.Value = p.parseAssign(false)
		p.fniInfer()
		p.fniExit(top)
		p.ctx = saved
	}
	p.semicolon()
	return m
}

func (p *Parser) parseStaticBlock() *Func {
	start := p.tok.Pos
	f := &Func{pos: pos{start}, Kind: FuncStaticBlock, Start: start, Strict: true, SimpleParams: true}
	ctx := &fnCtx{
		parent:         p.ctx,
		strict:         true,
		kind:           FuncStaticBlock,
		allowSuperProp: true,
		allowNewTarget: true,
		inClassField:   true,
	}
	saved := p.ctx
	p.ctx = ctx
	p.expect(LBrace)
	for p.tok.Type != RBrace {
		if p.tok.Type == EOF {
			p.unexpected()
		}
		f.Body = append(f.Body, p.parseStatementListItem())
	}
	f.End = p.tok.End
	p.next()
	p.ctx = saved
	return f
}

// parsePropertyKey parses a property name: identifier name, string, number,
// bigint or [computed].
func (p *Parser) parsePropertyKey() (string, Expr, bool) {
	t := p.tok
	switch t.Type {
	case String:
		if p.ctx.strict && t.OctalEscape {
			p.errorAt(t.Pos, "octal escape sequences are not allowed in strict mode")
		}
		p.next()
		return t.Value, nil, false
	case Number:
		if p.ctx.strict && t.OctalEscape {
			p.errorAt(t.Pos, "octal literals are not allowed in strict mode")
		}
		p.next()
		return NumberToString(t.Num), nil, false
	case BigInt:
		p.next()
		return t.Value, nil, false
	case LBracket:
		p.next()
		x := p.parseAssign(false)
		p.expect(RBracket)
		return "", x, true
	case PrivateName:
		p.errorAt(t.Pos, "unexpected private name")
	}
	if t.Type == Ident || t.Type.IsKeyword() {
		p.next()
		return p.tokIdentName(t), nil, false
	}
	p.unexpected()
	return "", nil, false
}

// ---------------------------------------------------------------------------
// Expressions

func (p *Parser) parseExpression(noIn bool) Expr {
	start := p.tok.Pos
	x := p.parseAssign(noIn)
	if p.tok.Type == Comma {
		list := []Expr{x}
		for p.eat(Comma) {
			list = append(list, p.parseAssign(noIn))
		}
		return &SeqExpr{pos{start}, list}
	}
	return x
}

func isAssignOp(t Tok) bool {
	switch t {
	case Assign, AddAssign, SubAssign, MulAssign, DivAssign, ModAssign, PowAssign,
		ShlAssign, SarAssign, ShrAssign, AndAssign, OrAssign, XorAssign,
		LAndAssign, LOrAssign, NullishAssign:
		return true
	}
	return false
}

func (p *Parser) parseAssign(noIn bool) Expr {
	p.enter()
	defer p.leave()
	defer p.fniExit(p.fniEnter())
	start := p.tok.Pos
	// yield
	if p.tok.Type == Yield && p.ctx.isGenerator {
		if p.ctx.inParams {
			p.errorAt(start, "yield expression not allowed in formal parameters")
		}
		return p.parseYield(noIn)
	}
	// arrow function shortcuts: ident => / async ident =>
	if p.isIdentTok(p.tok) || (p.tok.Type == Ident) {
		pk := p.peek()
		if pk.Type == Arrow && p.isIdentTok(p.tok) {
			id := p.parseBindingIdent(false)
			saved := p.noInArrow
			p.noInArrow = noIn
			p.fniPIFE = p.likelyCalled == start
			r := p.parseArrowBody(start, []Expr{id}, false)
			p.noInArrow = saved
			return r
		}
		if p.isIdentName("async") && !pk.NewlineBefore && (pk.Type == Ident || pk.Type == Yield || pk.Type == Await) {
			pk2 := p.peek2()
			if pk2.Type == Arrow {
				p.next()
				saved := p.ctx
				tmp := *p.ctx
				tmp.isAsync = true
				p.ctx = &tmp
				id := p.parseBindingIdent(false)
				p.ctx = saved
				savedNoIn := p.noInArrow
				p.noInArrow = noIn
				p.fniPIFE = p.likelyCalled == start
				r := p.parseArrowBody(start, []Expr{id}, true)
				p.noInArrow = savedNoIn
				return r
			}
		}
	}
	savedNoIn := p.noInArrow
	p.noInArrow = noIn
	left := p.parseConditional(noIn)
	p.noInArrow = savedNoIn
	if fl, ok := left.(*FuncLit); ok && fl.F.Kind == FuncArrow && !p.parens[left] {
		// arrow function: nothing may follow except , ) ] } ; etc.
		return left
	}
	if isAssignOp(p.tok.Type) {
		op := p.tok.Type
		opPos := p.tok.Pos
		var target Expr
		if op == Assign {
			target = p.toAssignTarget(left, false)
		} else {
			target = p.checkSimpleTarget(left, opPos, op == LAndAssign || op == LOrAssign || op == NullishAssign)
		}
		p.next()
		if id, ok := target.(*Identifier); ok && (op == Assign || op == LAndAssign || op == LOrAssign || op == NullishAssign) {
			p.fniSpecAt, p.fniSpecName = p.tok.Pos, id.Name
		}
		value := p.parseAssign(noIn)
		if op == Assign {
			p.fniInferUnlessCall(value)
		} else {
			p.fniRemoveLast()
		}
		return &AssignExpr{pos: pos{start}, Op: op, Target: target, Value: value, At: opPos}
	}
	return left
}

func (p *Parser) checkSimpleTarget(e Expr, off int, logical bool) Expr {
	switch n := e.(type) {
	case *Identifier:
		if p.ctx.strict && (n.Name == "eval" || n.Name == "arguments") {
			p.errorAt(n.Pos(), "invalid assignment to '"+n.Name+"' in strict mode")
		}
		return e
	case *MemberExpr:
		return e
	case *CallExpr:
		if !p.ctx.strict && !logical && !p.parens[e] {
			// Annex B: f() = 1 is a runtime ReferenceError in sloppy mode
			return e
		}
	}
	p.errorAt(off, "invalid assignment target")
	return nil
}

func (p *Parser) parseYield(noIn bool) Expr {
	t := p.tok
	p.next()
	y := &YieldExpr{pos: pos{t.Pos}}
	if p.tok.NewlineBefore {
		return y
	}
	if p.eat(Star) {
		y.Delegate = true
		y.X = p.parseAssign(noIn)
		return y
	}
	switch p.tok.Type {
	case RParen, RBracket, RBrace, Comma, Semicolon, Colon, EOF, In:
		return y
	case Question:
		return y
	}
	if p.tok.Type == Ident && p.tok.Value == "of" {
		// `yield of` hmm: in for (x of yield) ... treat 'of' as identifier start
	}
	y.X = p.parseAssign(noIn)
	return y
}

func (p *Parser) parseConditional(noIn bool) Expr {
	start := p.tok.Pos
	test := p.parseBinary(0, noIn)
	if p.tok.Type != Question {
		return test
	}
	p.next()
	cons := p.parseAssign(false)
	p.expect(Colon)
	alt := p.parseAssign(noIn)
	return &CondExpr{pos{start}, test, cons, alt}
}

func binaryPrec(t Tok, noIn bool) int {
	switch t {
	case Nullish:
		return 1
	case Or:
		return 2
	case And:
		return 3
	case BitOr:
		return 4
	case BitXor:
		return 5
	case BitAnd:
		return 6
	case Eq, Ne, StrictEq, StrictNe:
		return 7
	case Lt, Gt, Le, Ge, Instanceof:
		return 8
	case In:
		if noIn {
			return 0
		}
		return 8
	case Shl, Sar, Shr:
		return 9
	case Plus, Minus:
		return 10
	case Star, Slash, Percent:
		return 11
	case StarStar:
		return 12
	}
	return 0
}

func (p *Parser) parseBinary(minPrec int, noIn bool) Expr {
	start := p.tok.Pos
	var left Expr
	if p.tok.Type == PrivateName {
		// #x in obj
		t := p.tok
		p.next()
		if p.tok.Type != In {
			p.errorAt(t.Pos, "unexpected private name")
		}
		left = &PrivateIdent{pos{t.Pos}, t.Value}
	} else {
		left = p.parseUnary()
	}
	for {
		op := p.tok.Type
		prec := binaryPrec(op, noIn)
		if prec == 0 || prec <= minPrec && !(op == StarStar && prec == minPrec && false) {
			break
		}
		if op == StarStar {
			// right associative; unary operand on the left is an error
			if u, ok := left.(*UnaryExpr); ok && !p.parens[left] {
				p.errorAt(u.Pos(), "unparenthesized unary expression can't appear on the left-hand side of '**'")
			}
			if aw, ok := left.(*AwaitExpr); ok && !p.parens[left] {
				_ = aw
			}
			p.next()
			right := p.parseBinary(prec-1, noIn)
			left = &BinaryExpr{pos{start}, op, left, right}
			continue
		}
		p.next()
		right := p.parseBinary(prec, noIn)
		// ?? cannot be mixed with || or && without parentheses
		if op == Nullish {
			if b, ok := right.(*BinaryExpr); ok && (b.Op == Or || b.Op == And) && !p.parens[right] {
				p.errorAt(b.Pos(), "cannot mix ?? with || or &&")
			}
			if b, ok := left.(*BinaryExpr); ok && (b.Op == Or || b.Op == And) && !p.parens[left] {
				p.errorAt(b.Pos(), "cannot mix ?? with || or &&")
			}
		} else if op == Or || op == And {
			if b, ok := left.(*BinaryExpr); ok && b.Op == Nullish && !p.parens[left] {
				p.errorAt(b.Pos(), "cannot mix ?? with || or &&")
			}
			if b, ok := right.(*BinaryExpr); ok && b.Op == Nullish && !p.parens[right] {
				p.errorAt(b.Pos(), "cannot mix ?? with || or &&")
			}
		}
		if _, ok := left.(*PrivateIdent); ok && op != In {
			p.errorAt(start, "unexpected private name")
		}
		left = &BinaryExpr{pos{start}, op, left, right}
	}
	if _, ok := left.(*PrivateIdent); ok {
		p.errorAt(start, "unexpected private name")
	}
	return left
}

func (p *Parser) parseUnary() Expr {
	p.enter()
	defer p.leave()
	t := p.tok
	switch t.Type {
	case Not, BitNot, Plus, Minus, Typeof, Void, Delete:
		p.next()
		if t.Type == Not && p.tok.Type == Function {
			p.likelyCalled = p.tok.Pos // !function () {}()
		}
		x := p.parseUnary()
		if t.Type == Delete {
			if id, ok := x.(*Identifier); ok && p.ctx.strict {
				_ = id
				p.errorAt(t.Pos, "cannot delete an unqualified identifier in strict mode")
			}
			if m, ok := x.(*MemberExpr); ok && m.Private {
				p.errorAt(t.Pos, "private fields cannot be deleted")
			}
			if oc, ok := x.(*OptionalChain); ok {
				if m, ok := oc.X.(*MemberExpr); ok && m.Private {
					p.errorAt(t.Pos, "private fields cannot be deleted")
				}
			}
		}
		return &UnaryExpr{pos{t.Pos}, t.Type, x}
	case Inc, Dec:
		p.next()
		x := p.parseUnary()
		x = p.checkSimpleTarget(x, t.Pos, false)
		return &UpdateExpr{pos{t.Pos}, t.Type, true, x}
	case Await:
		if p.ctx.isAsync || (p.module && p.ctx.parent == nil) {
			if t.Escaped {
				p.errorAt(t.Pos, "keyword must not contain escaped characters")
			}
			if p.ctx.inParams {
				p.errorAt(t.Pos, "await expression not allowed in formal parameters")
			}
			if p.module && p.ctx.parent == nil {
				p.tla = true
			}
			p.next()
			x := p.parseUnary()
			return &AwaitExpr{pos{t.Pos}, x}
		}
		if p.module || (p.ctx.inClassField && p.ctx.kind == FuncStaticBlock) {
			p.errorAt(t.Pos, "'await' is only valid in async functions")
		}
	}
	x := p.parseLHSExpressionAllowCall()
	// postfix
	if (p.tok.Type == Inc || p.tok.Type == Dec) && !p.tok.NewlineBefore {
		op := p.tok
		x = p.checkSimpleTarget(x, op.Pos, false)
		p.next()
		return &UpdateExpr{pos{x.Pos()}, op.Type, false, x}
	}
	return x
}

// parseLHSExpression parses a LeftHandSideExpression without allowing a
// trailing call (used after `extends`). Calls are allowed inside.
func (p *Parser) parseLHSExpression() Expr {
	return p.parseLHSExpressionAllowCall()
}

func (p *Parser) parseLHSExpressionAllowCall() Expr {
	start := p.tok.Pos
	p.checkEscapedKeyword()
	var x Expr
	switch p.tok.Type {
	case New:
		x = p.parseNew()
	case Super:
		x = p.parseSuper()
	case Import:
		x = p.parseImportExpr()
	default:
		x = p.parsePrimary()
	}
	return p.parseCallTail(start, x, true)
}

func (p *Parser) parseSuper() Expr {
	t := p.tok
	p.next()
	switch p.tok.Type {
	case LParen:
		if !p.ctx.allowSuperCall {
			p.errorAt(t.Pos, "super() is only valid in derived class constructors")
		}
		args := p.parseArguments()
		return &CallExpr{pos: pos{t.Pos}, Callee: &SuperExpr{pos{t.Pos}}, Args: args, At: t.Pos}
	case Dot, LBracket:
		if !p.ctx.allowSuperProp {
			p.errorAt(t.Pos, "'super' keyword unexpected here")
		}
		if p.tok.Type == Dot {
			p.next()
			if p.tok.Type == PrivateName {
				p.errorAt(p.tok.Pos, "unexpected private name")
			}
			at := p.tok.Pos
			name, _ := p.parseIdentName()
			return &MemberExpr{pos: pos{t.Pos}, Obj: &SuperExpr{pos{t.Pos}}, Name: name, At: at}
		}
		at := p.tok.Pos
		p.next()
		prop := p.parseExpression(false)
		p.expect(RBracket)
		return &MemberExpr{pos: pos{t.Pos}, Obj: &SuperExpr{pos{t.Pos}}, Prop: prop, Computed: true, At: at}
	}
	p.errorAt(t.Pos, "'super' keyword unexpected here")
	return nil
}

func (p *Parser) parseImportExpr() Expr {
	t := p.tok
	p.next()
	if p.tok.Type == Dot {
		p.next()
		if !p.isIdentName("meta") {
			p.unexpected()
		}
		if !p.module {
			p.errorAt(t.Pos, "import.meta is only valid in modules")
		}
		p.next()
		return &ImportMeta{pos{t.Pos}}
	}
	p.expect(LParen)
	ic := &ImportCall{pos: pos{t.Pos}}
	ic.X = p.parseAssign(false)
	if p.eat(Comma) {
		if p.tok.Type != RParen {
			ic.Options = p.parseAssign(false)
			p.eat(Comma)
		}
	}
	p.expect(RParen)
	return ic
}

func (p *Parser) parseNew() Expr {
	t := p.tok
	p.next()
	if p.tok.Type == Dot {
		p.next()
		if !p.isIdentName("target") {
			p.unexpected()
		}
		if !p.ctx.allowNewTarget && !p.newTargetAllowed() {
			p.errorAt(t.Pos, "new.target only allowed within functions")
		}
		p.next()
		return &NewTargetExpr{pos{t.Pos}}
	}
	var callee Expr
	cstart := p.tok.Pos
	switch p.tok.Type {
	case New:
		callee = p.parseNew()
	case Super:
		// new super(...) is not valid: SuperCall cannot be a new target
		if pk := p.peek(); pk.Type == LParen {
			p.errorAt(p.tok.Pos, "'super' keyword unexpected here")
		}
		callee = p.parseSuper()
	case Import:
		if pk := p.peek(); pk.Type == LParen {
			p.errorAt(p.tok.Pos, "cannot use new with import()")
		}
		callee = p.parseImportExpr()
	default:
		callee = p.parsePrimary()
	}
	callee = p.parseCallTail(cstart, callee, false)
	if _, ok := callee.(*OptionalChain); ok {
		p.errorAt(t.Pos, "invalid optional chain from new expression")
	}

	var args []Expr
	if p.tok.Type == LParen {
		args = p.parseArguments()
	}
	return &NewExpr{pos{t.Pos}, callee, args}
}

func (p *Parser) newTargetAllowed() bool {
	for c := p.ctx; c != nil; c = c.parent {
		if !c.isArrow {
			return c.parent != nil || c.allowNewTarget
		}
	}
	return false
}

func (p *Parser) parseArguments() []Expr {
	p.expect(LParen)
	var args []Expr
	for p.tok.Type != RParen {
		if p.tok.Type == Ellipsis {
			sp := p.tok.Pos
			p.next()
			args = append(args, &SpreadElement{pos{sp}, p.parseAssign(false)})
		} else {
			args = append(args, p.parseAssign(false))
		}
		if p.tok.Type != RParen {
			p.expect(Comma)
		}
	}
	p.next()
	return args
}

// parseCallTail parses member accesses, calls, tagged templates and optional
// chains following x.
func (p *Parser) parseCallTail(start int, x Expr, allowCall bool) Expr {
	inChain := false
	for {
		switch p.tok.Type {
		case Dot:
			p.next()
			at := p.tok.Pos
			if p.tok.Type == PrivateName {
				x = &MemberExpr{pos: pos{start}, Obj: x, Name: p.tok.Value, Private: true, At: at}
				p.next()
				continue
			}
			name, _ := p.parseIdentName()
			p.fniPush(name, fniLiteral)
			x = &MemberExpr{pos: pos{start}, Obj: x, Name: name, At: at}
		case QDot:
			if !allowCall {
				p.errorAt(p.tok.Pos, "invalid optional chain from new expression")
			}
			inChain = true
			p.next()
			at := p.tok.Pos
			switch p.tok.Type {
			case LParen:
				args := p.parseArguments()
				x = &CallExpr{pos: pos{start}, Callee: x, Args: args, Optional: true, At: at}
			case LBracket:
				p.next()
				prop := p.parseExpression(false)
				p.expect(RBracket)
				x = &MemberExpr{pos: pos{start}, Obj: x, Prop: prop, Computed: true, Optional: true, At: at}
			case PrivateName:
				x = &MemberExpr{pos: pos{start}, Obj: x, Name: p.tok.Value, Private: true, Optional: true, At: at}
				p.next()
			case Template:
				p.errorAt(p.tok.Pos, "invalid tagged template on optional chain")
			default:
				name, _ := p.parseIdentName()
				x = &MemberExpr{pos: pos{start}, Obj: x, Name: name, Optional: true, At: at}
			}
		case LBracket:
			at := p.tok.Pos
			p.next()
			prop := p.parseExpression(false)
			p.expect(RBracket)
			p.fniKey(prop)
			x = &MemberExpr{pos: pos{start}, Obj: x, Prop: prop, Computed: true, At: at}
		case LParen:
			if !allowCall {
				goto done
			}
			at := p.tok.Pos
			if p.prev.Type == Ident || p.prev.Type == Super || p.prev.Type == Await || p.prev.Type == Yield {
				at = p.prev.Pos
			}
			args := p.parseArguments()
			p.fniRemoveLast()
			x = &CallExpr{pos: pos{start}, Callee: x, Args: args, At: at}
		case Template:
			if inChain {
				p.errorAt(p.tok.Pos, "invalid tagged template on optional chain")
			}
			tpl := p.parseTemplate(true)
			x = &TaggedTemplate{pos{start}, x, tpl}
		default:
			goto done
		}
	}
done:
	if inChain {
		return &OptionalChain{pos{start}, x}
	}
	return x
}

func (p *Parser) parseTemplate(tagged bool) *TemplateLit {
	t := p.tok
	tl := &TemplateLit{pos: pos{t.Pos}}
	for {
		tok := p.tok
		if tok.Type != Template {
			p.unexpected()
		}
		if !tok.CookedOK && !tagged {
			p.errorAt(tok.Pos, "invalid escape sequence in template")
		}
		tl.Quasis = append(tl.Quasis, TemplateElement{Cooked: tok.Value, CookedOK: tok.CookedOK, Raw: tok.Raw})
		if tok.TplTail {
			p.next()
			return tl
		}
		p.next()
		tl.Exprs = append(tl.Exprs, p.parseExpression(false))
		if p.tok.Type != RBrace {
			p.errorAt(p.tok.Pos, "expecting '}' in template")
		}
		// continue the template after '}'
		p.ahead = nil
		p.tok = p.lex.ContinueTemplate(p.tok.Pos)
	}
}

func (p *Parser) parsePrimary() Expr {
	p.checkEscapedKeyword()
	t := p.tok
	switch t.Type {
	case This:
		p.next()
		return &ThisExpr{pos{t.Pos}}
	case Null:
		p.next()
		return &NullLit{pos{t.Pos}}
	case True:
		p.next()
		return &BoolLit{pos{t.Pos}, true}
	case False:
		p.next()
		return &BoolLit{pos{t.Pos}, false}
	case Number:
		if t.OctalEscape && p.ctx.strict {
			p.errorAt(t.Pos, "octal literals are not allowed in strict mode")
		}
		p.next()
		return &NumberLit{pos{t.Pos}, t.Num}
	case BigInt:
		p.next()
		return &BigIntLit{pos{t.Pos}, t.Value}
	case String:
		if t.OctalEscape && p.ctx.strict {
			p.errorAt(t.Pos, "octal escape sequences are not allowed in strict mode")
		}
		p.next()
		return &StringLit{pos{t.Pos}, t.Value}
	case Template:
		return p.parseTemplate(false)
	case Slash, DivAssign:
		p.ahead = nil
		rt := p.lex.RescanRegExp(t.Pos)
		p.tok = rt
		p.next()
		return &RegExpLit{pos{t.Pos}, rt.Value, rt.Raw}
	case LParen:
		return p.parseParenOrArrow()
	case LBracket:
		return p.parseArrayLiteral()
	case LBrace:
		return p.parseObjectLiteral()
	case Function:
		return p.parseFunctionExpr(false, t.Pos)
	case Class:
		c := p.parseClass(false)
		if c.Name == nil {
			p.fniAddFunc(&c.InferredName)
		}
		return &ClassLit{pos{t.Pos}, c}
	case Ident:
		if t.Value == "async" && !t.Escaped {
			pk := p.peek()
			if pk.Type == Function && !pk.NewlineBefore {
				p.next()
				return p.parseFunctionExpr(true, t.Pos)
			}
			if pk.Type == LParen && !pk.NewlineBefore {
				return p.parseAsyncCallOrArrow()
			}
		}
		if t.Value == "let" && p.ctx.strict {
			p.errorAt(t.Pos, "'let' is a reserved identifier")
		}
	}
	if p.isIdentTok(t) {
		name := p.tokIdentName(t)
		if t.Escaped && t.Type == Ident {
			if _, kw := keywords[name]; kw {
				p.errorAt(t.Pos, "keyword must not contain escaped characters")
			}
			if p.ctx.strict && strictReserved[name] {
				p.errorAt(t.Pos, "'"+name+"' is a reserved identifier")
			}
		}
		if name == "arguments" && p.inClassFieldNoFunc() {
			p.errorAt(t.Pos, "'arguments' is not allowed in class field initializer or static initialization block")
		}
		p.next()
		p.fniPush(name, fniVar)
		return &Identifier{pos{t.Pos}, name}
	}
	if t.Type == Ident && p.ctx.strict && strictReserved[t.Value] {
		p.errorAt(t.Pos, "'"+t.Value+"' is a reserved identifier")
	}
	p.unexpected()
	return nil
}

func (p *Parser) inClassFieldNoFunc() bool {
	for c := p.ctx; c != nil; c = c.parent {
		if c.kind == FuncClassFieldInit || c.kind == FuncStaticBlock {
			return true
		}
		if !c.isArrow {
			return c.inClassField && c.parent == nil
		}
	}
	return false
}

// parseParenOrArrow parses a parenthesized expression or arrow parameters.
func (p *Parser) parseParenOrArrow() Expr {
	start := p.tok.Pos
	eager := p.likelyCalled == start
	p.next()
	p.likelyCalled = p.tok.Pos
	var items []Expr
	trailingComma := false
	var restPos = -1
	for p.tok.Type != RParen {
		if p.tok.Type == Ellipsis {
			rp := p.tok.Pos
			restPos = rp
			p.next()
			target := p.parseBindingTarget(false)
			items = append(items, &RestElement{pos{rp}, target})
			if p.tok.Type != RParen {
				p.errorAt(p.tok.Pos, "rest parameter must be last formal parameter")
			}
			break
		}
		items = append(items, p.parseAssign(false))
		if p.tok.Type != RParen {
			p.expect(Comma)
			if p.tok.Type == RParen {
				trailingComma = true
			}
		}
	}
	p.next()
	if p.tok.Type == Arrow {
		params := make([]Expr, len(items))
		for i, it := range items {
			if r, ok := it.(*RestElement); ok {
				params[i] = r
				continue
			}
			params[i] = p.toAssignElement(it, true)
		}
		p.fniPIFE = eager
		return p.parseArrowBody(start, params, false)
	}
	if len(items) == 0 || trailingComma || restPos >= 0 {
		p.errorAt(start, "unexpected token in parenthesized expression")
	}
	var x Expr
	if len(items) == 1 {
		x = items[0]
	} else {
		x = &SeqExpr{pos{items[0].Pos()}, items}
	}
	p.parens[x] = true
	return x
}

func (p *Parser) parseAsyncCallOrArrow() Expr {
	start := p.tok.Pos
	eager := p.likelyCalled == start
	asyncTok := p.tok
	p.next() // async
	p.expect(LParen)
	var items []Expr
	hasRest := false
	for p.tok.Type != RParen {
		if p.tok.Type == Ellipsis {
			sp := p.tok.Pos
			p.next()
			items = append(items, &SpreadElement{pos{sp}, p.parseAssign(false)})
			hasRest = true
		} else {
			items = append(items, p.parseAssign(false))
		}
		if p.tok.Type != RParen {
			p.expect(Comma)
		}
	}
	p.next()
	if p.tok.Type == Arrow && !p.tok.NewlineBefore {
		params := make([]Expr, len(items))
		for i, it := range items {
			if s, ok := it.(*SpreadElement); ok {
				if i != len(items)-1 {
					p.errorAt(s.Pos(), "rest parameter must be last formal parameter")
				}
				params[i] = &RestElement{pos{s.Pos()}, p.toAssignTarget(s.X, true)}
				continue
			}
			params[i] = p.toAssignElement(it, true)
		}
		for _, prm := range params {
			WalkPatternNames(prm, func(id *Identifier) {
				if id.Name == "await" {
					p.errorAt(id.Pos(), "'await' is a reserved identifier")
				}
			})
		}
		p.fniPIFE = eager
		return p.parseArrowBody(start, params, true)
	}
	_ = hasRest
	return &CallExpr{pos: pos{start}, Callee: &Identifier{pos{asyncTok.Pos}, "async"}, Args: items, At: asyncTok.Pos}
}

func (p *Parser) parseArrayLiteral() Expr {
	t := p.expect(LBracket)
	a := &ArrayLit{pos: pos{t.Pos}}
	for p.tok.Type != RBracket {
		if p.tok.Type == Comma {
			p.next()
			a.Elems = append(a.Elems, nil)
			continue
		}
		var el Expr
		if p.tok.Type == Ellipsis {
			sp := p.tok.Pos
			p.next()
			el = &SpreadElement{pos{sp}, p.parseAssign(false)}
		} else {
			el = p.parseAssign(false)
		}
		a.Elems = append(a.Elems, el)
		if p.tok.Type != RBracket {
			p.expect(Comma)
		}
	}
	p.next()
	return a
}

func (p *Parser) parseObjectLiteral() Expr {
	t := p.expect(LBrace)
	o := &ObjectLit{pos: pos{t.Pos}}
	hasProto := false
	for p.tok.Type != RBrace {
		prop := p.parseObjectProperty(o)
		if prop.Kind == PropProto {
			if hasProto {
				// duplicate __proto__ is an error unless this is a pattern;
				// record and let pattern conversion clear it
				p.dupProto = append(p.dupProto, prop.Pos())
			}
			hasProto = true
		}
		o.Props = append(o.Props, prop)
		if p.tok.Type != RBrace {
			p.expect(Comma)
		}
	}
	p.next()
	return o
}

func (p *Parser) parseObjectProperty(o *ObjectLit) *Property {
	start := p.tok.Pos
	prop := &Property{pos: pos{start}}
	if p.tok.Type == Ellipsis {
		p.next()
		prop.Kind = PropSpread
		prop.Value = p.parseAssign(false)
		return prop
	}
	isAsync, isGen := false, false
	kind := PropInit
	if p.isIdentName("async") {
		pk := p.peek()
		if pk.Type != LParen && pk.Type != Colon && pk.Type != Comma && pk.Type != RBrace && pk.Type != Assign && !pk.NewlineBefore {
			p.next()
			isAsync = true
		}
	}
	if p.tok.Type == Star {
		p.next()
		isGen = true
	}
	if !isAsync && !isGen && (p.isIdentName("get") || p.isIdentName("set")) {
		pk := p.peek()
		if pk.Type != LParen && pk.Type != Colon && pk.Type != Comma && pk.Type != RBrace && pk.Type != Assign {
			if p.tok.Value == "get" {
				kind = PropGet
			} else {
				kind = PropSet
			}
			p.next()
		}
	}
	keyTok := p.tok
	prop.Key, prop.KeyExpr, prop.Computed = p.parsePropertyKey()
	if p.tok.Type == LParen {
		fkind := FuncMethod
		switch kind {
		case PropGet:
			fkind = FuncGetter
		case PropSet:
			fkind = FuncSetter
		default:
			kind = PropMethod
		}
		prop.Kind = kind
		if !prop.Computed {
			p.fniSpecAt, p.fniSpecName = start, prop.Key
		}
		f := p.parseFunctionRest(start, nil, fkind, isAsync, isGen)
		prop.Value = &FuncLit{pos{start}, f}
		return prop
	}
	if isAsync || isGen || kind != PropInit {
		p.unexpected()
	}
	if p.eat(Colon) {
		top := p.fniEnter()
		if !prop.Computed {
			p.fniPush(prop.Key, fniLiteral)
			p.fniSpecAt, p.fniSpecName = p.tok.Pos, prop.Key
		}
		prop.Value = p.parseAssign(false)
		p.fniInfer()
		p.fniExit(top)
		if !prop.Computed && prop.Key == "__proto__" {
			prop.Kind = PropProto
		}
		return prop
	}
	// shorthand
	if prop.Computed || !(keyTok.Type == Ident || keyTok.Type == Yield || keyTok.Type == Await) {
		p.errorAt(keyTok.Pos, "unexpected token in object literal")
	}
	if !p.isIdentTok(keyTok) {
		p.errorAt(keyTok.Pos, "'"+prop.Key+"' is a reserved identifier")
	}
	if keyTok.Escaped {
		if _, kw := keywords[prop.Key]; kw {
			p.errorAt(keyTok.Pos, "keyword must not contain escaped characters")
		}
	}
	if prop.Key == "arguments" && p.inClassFieldNoFunc() {
		p.errorAt(keyTok.Pos, "'arguments' is not allowed in class field initializer or static initialization block")
	}
	prop.Kind = PropShorthand
	prop.Value = &Identifier{pos{keyTok.Pos}, prop.Key}
	if p.tok.Type == Assign {
		p.next()
		prop.CoverInit = p.parseAssign(false)
		o.CoverInit = true
	}
	return prop
}

// toAssignTarget converts an expression parsed with the cover grammar into
// an assignment or binding pattern.
func (p *Parser) toAssignTarget(e Expr, binding bool) Expr {
	paren := p.parens[e]
	switch n := e.(type) {
	case *Identifier:
		if binding {
			p.checkBindingName(n.Name, n.Pos(), false)
		} else if p.ctx.strict && (n.Name == "eval" || n.Name == "arguments") {
			p.errorAt(n.Pos(), "invalid assignment to '"+n.Name+"' in strict mode")
		}
		if binding && paren {
			p.errorAt(n.Pos(), "invalid destructuring target")
		}
		return n
	case *MemberExpr:
		if binding {
			p.errorAt(n.Pos(), "invalid destructuring target")
		}
		return n
	case *CallExpr:
		if !binding && !p.ctx.strict && !paren {
			return n
		}
	case *ArrayLit:
		if paren {
			break
		}
		ap := &ArrayPattern{pos: n.pos}
		for i, el := range n.Elems {
			if el == nil {
				ap.Elems = append(ap.Elems, nil)
				continue
			}
			if s, ok := el.(*SpreadElement); ok {
				if i != len(n.Elems)-1 {
					p.errorAt(s.Pos(), "rest element must be last element")
				}
				if _, isAssign := s.X.(*AssignExpr); isAssign {
					p.errorAt(s.Pos(), "rest element may not have a default initializer")
				}
				ap.Rest = &RestElement{pos{s.Pos()}, p.nestedTarget(p.toAssignTarget(s.X, binding))}
				continue
			}
			ap.Elems = append(ap.Elems, p.toAssignElement(el, binding))
		}
		return ap
	case *ObjectLit:
		if paren {
			break
		}
		op := &ObjectPattern{pos: n.pos}
		for i, prop := range n.Props {
			switch prop.Kind {
			case PropSpread:
				if i != len(n.Props)-1 {
					p.errorAt(prop.Pos(), "rest element must be last element")
				}
				t := p.nestedTarget(p.toAssignTarget(prop.Value, binding))
				switch t.(type) {
				case *Identifier, *MemberExpr:
				default:
					p.errorAt(prop.Pos(), "invalid rest element")
				}
				op.Rest = &RestElement{pos{prop.Pos()}, t}
			case PropInit, PropProto:
				op.Props = append(op.Props, &PatternProp{pos: prop.pos, Key: prop.Key, KeyExpr: prop.KeyExpr, Computed: prop.Computed, Value: p.toAssignElement(prop.Value, binding)})
			case PropShorthand:
				id := prop.Value.(*Identifier)
				if binding {
					p.checkBindingName(id.Name, id.Pos(), false)
				} else if p.ctx.strict && (id.Name == "eval" || id.Name == "arguments") {
					p.errorAt(id.Pos(), "invalid assignment to '"+id.Name+"' in strict mode")
				}
				var v Expr = id
				if prop.CoverInit != nil {
					v = &AssignPattern{pos{id.Pos()}, id, prop.CoverInit}
				}
				op.Props = append(op.Props, &PatternProp{pos: prop.pos, Key: prop.Key, Value: v})
			default:
				p.errorAt(prop.Pos(), "invalid destructuring target")
			}
		}
		p.dupProto = nil
		return op
	case *AssignExpr:
		// only valid as element; handled in toAssignElement
	}
	p.errorAt(e.Pos(), "invalid assignment target")
	return nil
}

func (p *Parser) toAssignElement(e Expr, binding bool) Expr {
	if a, ok := e.(*AssignExpr); ok && a.Op == Assign && !p.parens[e] {
		var target Expr
		switch a.Target.(type) {
		case *ArrayPattern, *ObjectPattern:
			target = a.Target
			if binding {
				target = p.revalidateBinding(target)
			}
		default:
			target = p.nestedTarget(p.toAssignTarget(a.Target, binding))
		}
		return &AssignPattern{pos{a.Pos()}, target, a.Value}
	}
	return p.nestedTarget(p.toAssignTarget(e, binding))
}

// nestedTarget rejects a call expression inside a destructuring pattern
// (the Annex B runtime error applies only to a whole assignment target).
func (p *Parser) nestedTarget(e Expr) Expr {
	if _, ok := e.(*CallExpr); ok {
		p.errorAt(e.Pos(), "invalid destructuring target")
	}
	return e
}

// revalidateBinding checks that an assignment pattern is a valid binding
// pattern (no member expressions).
func (p *Parser) revalidateBinding(e Expr) Expr {
	var check func(e Expr)
	check = func(e Expr) {
		switch n := e.(type) {
		case *Identifier:
			p.checkBindingName(n.Name, n.Pos(), false)
		case *MemberExpr:
			p.errorAt(n.Pos(), "invalid destructuring target")
		case *AssignPattern:
			check(n.Target)
		case *RestElement:
			check(n.Target)
		case *ArrayPattern:
			for _, el := range n.Elems {
				if el != nil {
					check(el)
				}
			}
			if n.Rest != nil {
				check(n.Rest)
			}
		case *ObjectPattern:
			for _, pp := range n.Props {
				check(pp.Value)
			}
			if n.Rest != nil {
				check(n.Rest)
			}
		}
	}
	check(e)
	return e
}

// ---------------------------------------------------------------------------
// Modules

func (p *Parser) parseModuleSpecifierString() string {
	if p.tok.Type != String {
		p.unexpected()
	}
	s := p.tok.Value
	p.next()
	return s
}

func (p *Parser) parseImportAttributes() map[string]string {
	if (p.tok.Type == With || p.isIdentName("assert")) && !p.tok.NewlineBefore {
		p.next()
		p.expect(LBrace)
		attrs := map[string]string{}
		for p.tok.Type != RBrace {
			var key string
			if p.tok.Type == String {
				key = p.tok.Value
				p.next()
			} else {
				key, _ = p.parseIdentName()
			}
			p.expect(Colon)
			if p.tok.Type != String {
				p.unexpected()
			}
			if _, dup := attrs[key]; dup {
				p.errorAt(p.tok.Pos, "duplicate import attribute")
			}
			attrs[key] = p.tok.Value
			p.next()
			if p.tok.Type != RBrace {
				p.expect(Comma)
			}
		}
		p.next()
		return attrs
	}
	return nil
}

func (p *Parser) parseModuleExportName() string {
	if p.tok.Type == String {
		s := p.tok.Value
		if !utf8.ValidString(s) { // WTF-8: a lone surrogate
			p.errorAt(p.tok.Pos, "module export name must be well-formed Unicode")
		}
		p.next()
		return s
	}
	n, _ := p.parseIdentName()
	return n
}

func (p *Parser) parseImportDecl() Stmt {
	t := p.tok
	p.next()
	d := &ImportDecl{pos: pos{t.Pos}}
	if p.tok.Type == String {
		d.Source = p.parseModuleSpecifierString()
		d.Attrs = p.parseImportAttributes()
		p.semicolon()
		return d
	}
	if p.tok.Type != Star && p.tok.Type != LBrace {
		id := p.parseBindingIdent(true)
		d.Default = id.Name
		if !p.eat(Comma) {
			goto from
		}
	}
	if p.tok.Type == Star {
		p.next()
		if !p.isIdentName("as") {
			p.unexpected()
		}
		p.next()
		d.Namespace = p.parseBindingIdent(true).Name
	} else if p.tok.Type == LBrace {
		p.next()
		for p.tok.Type != RBrace {
			isStr := p.tok.Type == String
			nameTok := p.tok
			imported := p.parseModuleExportName()
			local := imported
			if p.isIdentName("as") {
				p.next()
				local = p.parseBindingIdent(true).Name
			} else {
				if isStr || nameTok.Type != Ident {
					p.errorAt(nameTok.Pos, "invalid import binding")
				}
				p.checkBindingName(local, nameTok.Pos, true)
			}
			d.Specs = append(d.Specs, &ImportSpec{imported, local})
			if p.tok.Type != RBrace {
				p.expect(Comma)
			}
		}
		p.next()
	} else {
		p.unexpected()
	}
from:
	if !p.isIdentName("from") {
		p.unexpected()
	}
	p.next()
	d.Source = p.parseModuleSpecifierString()
	d.Attrs = p.parseImportAttributes()
	p.semicolon()
	return d
}

func (p *Parser) parseExportDecl() Stmt {
	t := p.tok
	p.next()
	p.checkEscapedKeyword()
	switch p.tok.Type {
	case Star:
		p.next()
		e := &ExportAll{pos: pos{t.Pos}}
		if p.isIdentName("as") {
			p.next()
			e.Exported = p.parseModuleExportName()
			if e.Exported == "" {
				e.Exported = ""
			}
		} else {
			e.Exported = ""
		}
		if !p.isIdentName("from") {
			p.unexpected()
		}
		p.next()
		e.Source = p.parseModuleSpecifierString()
		e.Attrs = p.parseImportAttributes()
		p.semicolon()
		return e
	case Default:
		p.next()
		d := &ExportDefault{pos: pos{t.Pos}}
		switch {
		case p.tok.Type == Function:
			fstart := p.tok.Pos
			p.next()
			isGen := p.eat(Star)
			var name *Identifier
			if p.tok.Type != LParen {
				name = p.parseBindingIdent(false)
			}
			f := p.parseFunctionRest(fstart, name, FuncNormal, false, isGen)
			f.IsDecl = true
			d.Decl = &FuncDecl{pos{fstart}, f}
		case p.isIdentName("async") && p.peek().Type == Function && !p.peek().NewlineBefore:
			fstart := p.tok.Pos
			p.next()
			p.next()
			isGen := p.eat(Star)
			var name *Identifier
			if p.tok.Type != LParen {
				name = p.parseBindingIdent(false)
			}
			f := p.parseFunctionRest(fstart, name, FuncNormal, true, isGen)
			f.IsDecl = true
			d.Decl = &FuncDecl{pos{fstart}, f}
		case p.tok.Type == Class:
			p.allowAnonClassDecl = true
			cs := p.tok.Pos
			c := p.parseClass(true)
			d.Decl = &ClassDecl{pos{cs}, c}
		default:
			d.X = p.parseAssign(false)
			p.semicolon()
		}
		return d
	case LBrace:
		p.next()
		e := &ExportNamed{pos: pos{t.Pos}}
		var localToks []Token
		for p.tok.Type != RBrace {
			lt := p.tok
			local := p.parseModuleExportName()
			exported := local
			if p.isIdentName("as") {
				p.next()
				exported = p.parseModuleExportName()
			}
			localToks = append(localToks, lt)
			e.Specs = append(e.Specs, &ExportSpec{local, exported})
			if p.tok.Type != RBrace {
				p.expect(Comma)
			}
		}
		p.next()
		if p.isIdentName("from") {
			p.next()
			e.Source = p.parseModuleSpecifierString()
			e.HasSrc = true
			e.Attrs = p.parseImportAttributes()
		} else {
			for _, lt := range localToks {
				if lt.Type == String || (lt.Type != Ident && lt.Type.IsKeyword()) {
					p.errorAt(lt.Pos, "invalid export binding")
				}
			}
		}
		p.semicolon()
		return e
	case Var:
		d := p.parseVarDecl(DeclVar, false)
		p.semicolon()
		return &ExportDecl{pos{t.Pos}, d}
	case Const:
		d := p.parseVarDecl(DeclConst, false)
		p.semicolon()
		return &ExportDecl{pos{t.Pos}, d}
	case Function:
		return &ExportDecl{pos{t.Pos}, p.parseFunctionDecl(false, p.tok.Pos)}
	case Class:
		return &ExportDecl{pos{t.Pos}, p.parseClassDecl()}
	case Ident:
		if p.isIdentName("let") {
			d := p.parseVarDecl(DeclLet, false)
			p.semicolon()
			return &ExportDecl{pos{t.Pos}, d}
		}
		if p.isIdentName("async") {
			start := p.tok.Pos
			p.next()
			return &ExportDecl{pos{t.Pos}, p.parseFunctionDecl(true, start)}
		}
	}
	p.unexpected()
	return nil
}
