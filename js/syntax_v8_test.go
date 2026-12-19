package js

import (
	"strings"
	"testing"
)

// The messages and positions of syntax errors, and the messages of
// JSON.parse and RegExp errors, are V8's: the expectations are Chrome's
// for the same sources (an eval for the message, an inserted script for
// the position).

func TestV8SyntaxErrors(t *testing.T) {
	for _, c := range []struct {
		src, want string
		line, col int // of a SyntaxError in the script; 0 for other errors
	}{
		{"a b", "SyntaxError: Unexpected identifier 'b'", 1, 3},
		{"a 1", "SyntaxError: Unexpected number", 1, 3},
		{"a 'x'", "SyntaxError: Unexpected string", 1, 3},
		{"a `x`", "ReferenceError: a is not defined", 0, 0},
		{"a /x/", "SyntaxError: Unexpected end of input", 1, 6},
		{"a if", "SyntaxError: Unexpected token 'if'", 1, 3},
		{"a }", "SyntaxError: Unexpected token '}'", 1, 3},
		{"a )", "SyntaxError: Unexpected token ')'", 1, 3},
		{"a ]", "SyntaxError: Unexpected token ']'", 1, 3},
		{"a =>", "SyntaxError: Unexpected end of input", 1, 5},
		{"1 = 2", "SyntaxError: Invalid left-hand side in assignment", 1, 1},
		{"a + = 2", "SyntaxError: Unexpected token '='", 1, 5},
		{"a++ ++", "SyntaxError: Unexpected token '++'", 1, 5},
		{"++a++", "SyntaxError: Invalid left-hand side expression in prefix operation", 1, 3},
		{"(a, b) = 1", "SyntaxError: Invalid left-hand side in assignment", 1, 1},
		{"[a + 1] = []", "SyntaxError: Invalid destructuring assignment target", 1, 2},
		{"({a: 1 + 1} = {})", "SyntaxError: Invalid destructuring assignment target", 1, 6},
		{"for (a + 1 in b);", "SyntaxError: Invalid left-hand side in for-loop", 1, 6},
		{"for (let a = 1 in b);", "SyntaxError: for-in loop variable declaration may not have an initializer.", 1, 10},
		{"for (let of x);", "SyntaxError: Unexpected identifier 'x'", 1, 13},
		{"for (async of x);", "SyntaxError: The left-hand side of a for-of loop may not be 'async'.", 1, 6},
		{"if (", "SyntaxError: Unexpected end of input", 1, 5},
		{"var", "SyntaxError: Unexpected end of input", 1, 4},
		{"var 1", "SyntaxError: Unexpected number", 1, 5},
		{"var a = ;", "SyntaxError: Unexpected token ';'", 1, 9},
		{"let let = 1", "SyntaxError: let is disallowed as a lexically bound name", 1, 5},
		{"const a;", "SyntaxError: Missing initializer in const declaration", 1, 7},
		{"const [a];", "SyntaxError: Missing initializer in destructuring declaration", 1, 7},
		{"let [a];", "SyntaxError: Missing initializer in destructuring declaration", 1, 5},
		{"function () {}", "SyntaxError: Function statements require a function name", 1, 1},
		{"function f( {}", "SyntaxError: Unexpected end of input", 1, 15},
		{"function f(a,) {}", "no error", 0, 0},
		{"function f(...a, b) {}", "SyntaxError: Rest parameter must be last formal parameter", 1, 16},
		{"function f(...a = 1) {}", "SyntaxError: Rest parameter may not have a default initializer", 1, 17},
		{"function f(a, a) { 'use strict' }", "SyntaxError: Duplicate parameter name not allowed in this context", 1, 15},
		{"function f(a = 1) { 'use strict' }", "SyntaxError: Illegal 'use strict' directive in function with non-simple parameter list", 1, 21},
		{"(a, a) => 1", "SyntaxError: Duplicate parameter name not allowed in this context", 1, 5},
		{"(...a, b) => 1", "SyntaxError: Rest parameter must be last formal parameter", 1, 5},
		{"(a b) => 1", "SyntaxError: Unexpected identifier 'b'", 1, 4},
		{"x => { } ()", "SyntaxError: Unexpected token '('", 1, 10},
		{"return", "SyntaxError: Illegal return statement", 1, 1},
		{"break", "SyntaxError: Illegal break statement", 1, 1},
		{"continue", "SyntaxError: Illegal continue statement: no surrounding iteration statement", 1, 1},
		{"foo: foo: 1", "SyntaxError: Label 'foo' has already been declared", 1, 6},
		{"break foo", "SyntaxError: Undefined label 'foo'", 1, 7},
		{"while (1) continue foo", "SyntaxError: Undefined label 'foo'", 1, 20},
		{"switch (a) { default: default: }", "SyntaxError: More than one default clause in switch statement", 1, 23},
		{"try {}", "SyntaxError: Missing catch or finally after try", 1, 6},
		{"throw", "SyntaxError: Unexpected end of input", 1, 6},
		{"throw\n1", "SyntaxError: Illegal newline after throw", 1, 1},
		{"'use strict'; with (a) {}", "SyntaxError: Strict mode code may not include a with statement", 1, 15},
		{"'use strict'; delete a", "SyntaxError: Delete of an unqualified identifier in strict mode.", 1, 22},
		{"'use strict'; var eval", "SyntaxError: Unexpected eval or arguments in strict mode", 1, 19},
		{"'use strict'; arguments = 1", "SyntaxError: Unexpected eval or arguments in strict mode", 1, 15},
		{"'use strict'; 010", "SyntaxError: Octal literals are not allowed in strict mode.", 1, 15},
		{"'use strict'; '\\010'", "SyntaxError: Octal escape sequences are not allowed in strict mode.", 1, 17},
		{"'use strict'; '\\8'", "SyntaxError: \\8 and \\9 are not allowed in strict mode.", 1, 16},
		{"'use strict'; var yield", "SyntaxError: Unexpected strict mode reserved word", 1, 19},
		{"'use strict'; var let", "SyntaxError: Unexpected strict mode reserved word", 1, 19},
		{"'use strict'; implements", "SyntaxError: Unexpected strict mode reserved word", 1, 15},
		{"'use strict'; if (1) function f() {}", "SyntaxError: In strict mode code, functions can only be declared at top level or inside a block.", 1, 22},
		{"while (1) function f() {}", "SyntaxError: In non-strict mode code, functions can only be declared at top level, inside a block, or as the body of an if statement.", 1, 11},
		{"if (1) let x = 1", "SyntaxError: Lexical declaration cannot appear in a single-statement context", 1, 8},
		{"while (1) async function f() {}", "SyntaxError: Async functions can only be declared at the top level or inside a block.", 1, 11},
		{"while (1) function* g() {}", "SyntaxError: In non-strict mode code, functions can only be declared at top level, inside a block, or as the body of an if statement.", 1, 11},
		{"label: function* g() {}", "SyntaxError: Generators can only be declared at the top level or inside a block.", 1, 16},
		{"let a; let a;", "SyntaxError: Identifier 'a' has already been declared", 1, 12},
		{"let a; var a;", "SyntaxError: Identifier 'a' has already been declared", 1, 12},
		{"const a = 1; let a;", "SyntaxError: Identifier 'a' has already been declared", 1, 18},
		{"class A { constructor() {} constructor() {} }", "SyntaxError: A class may only have one constructor", 1, 28},
		{"class A { get constructor() {} }", "SyntaxError: Class constructor may not be an accessor", 1, 15},
		{"class A { *constructor() {} }", "SyntaxError: Class constructor may not be a generator", 1, 12},
		{"class A { async constructor() {} }", "SyntaxError: Class constructor may not be an async method", 1, 17},
		{"class A { #constructor() {} }", "SyntaxError: Class constructor may not be a private method", 1, 11},
		{"class A { constructor = 1 }", "SyntaxError: Classes may not have a field named 'constructor'", 1, 11},
		{"class A { static prototype() {} }", "SyntaxError: Classes may not have a static property named 'prototype'", 1, 18},
		{"class A { static prototype = 1 }", "SyntaxError: Classes may not have a static property named 'prototype'", 1, 18},
		{"class A { #a; #a; }", "SyntaxError: Identifier '#a' has already been declared", 1, 17},
		{"class A { m() { this.#b } }", "SyntaxError: Private field '#b' must be declared in an enclosing class", 1, 21},
		{"this.#a", "SyntaxError: Private field '#a' must be declared in an enclosing class", 1, 5},
		{"class A extends B { constructor() { super(); } m() { super(); } }", "SyntaxError: 'super' keyword unexpected here", 1, 54},
		{"function f() { super.x }", "SyntaxError: 'super' keyword unexpected here", 1, 16},
		{"super()", "SyntaxError: 'super' keyword unexpected here", 1, 1},
		{"new.target", "SyntaxError: new.target expression is not allowed here", 1, 5},
		{"({ get a(x) {} })", "SyntaxError: Getter must not have any formal parameters.", 1, 9},
		{"({ set a() {} })", "SyntaxError: Setter must have exactly one formal parameter.", 1, 9},
		{"({ set a(...x) {} })", "SyntaxError: Setter function argument must not be a rest parameter", 1, 9},
		{"({ a = 1 })", "SyntaxError: Invalid shorthand property initializer", 1, 4},
		{"({ __proto__: 1, __proto__: 2 })", "SyntaxError: Duplicate __proto__ fields are not allowed in object literals", 1, 18},
		{"await 1", "SyntaxError: await is only valid in async functions and the top level bodies of modules", 1, 1},
		{"function f() { await 1 }", "SyntaxError: await is only valid in async functions and the top level bodies of modules", 1, 16},
		{"async function f() { var await }", "SyntaxError: Unexpected reserved word", 1, 26},
		{"function* g() { var yield }", "SyntaxError: Unexpected identifier 'yield'", 1, 21},
		{"function* g(a = yield) {}", "SyntaxError: Yield expression not allowed in formal parameter", 1, 17},
		{"async function f(a = await 1) {}", "SyntaxError: Illegal await-expression in formal parameters of async function", 1, 22},
		{"async () => await", "SyntaxError: Unexpected end of input", 1, 18},
		{"yield = 1", "no error", 0, 0},
		{"import x from 'y'", "SyntaxError: Cannot use import statement outside a module", 1, 1},
		{"export default 1", "SyntaxError: Unexpected token 'export'", 1, 1},
		{"import.meta", "SyntaxError: Cannot use 'import.meta' outside a module", 1, 8},
		{"a?.b = 1", "SyntaxError: Invalid left-hand side in assignment", 1, 1},
		{"new a?.b()", "SyntaxError: Invalid optional chain from new expression", 1, 6},
		{"a?.`x`", "SyntaxError: Invalid tagged template on optional chain", 1, 4},
		{"-1 ** 2", "SyntaxError: Unary operator used immediately before exponentiation expression. Parenthesis must be used to disambiguate operator precedence", 1, 1},
		{"typeof a ** 2", "SyntaxError: Unary operator used immediately before exponentiation expression. Parenthesis must be used to disambiguate operator precedence", 1, 1},
		{"1_", "SyntaxError: Numeric separators are not allowed at the end of numeric literals", 1, 3},
		{"1__0", "SyntaxError: Only one underscore is allowed as numeric separator", 1, 3},
		{"0_1", "SyntaxError: Numeric separator can not be used after leading 0.", 1, 2},
		{"1.e", "SyntaxError: Invalid or unexpected token", 1, 1},
		{"1e", "SyntaxError: Invalid or unexpected token", 1, 1},
		{"0x", "SyntaxError: Invalid or unexpected token", 1, 1},
		{"0b2", "SyntaxError: Invalid or unexpected token", 1, 1},
		{"0o8", "SyntaxError: Invalid or unexpected token", 1, 1},
		{"08_1", "SyntaxError: Invalid or unexpected token", 1, 3},
		{"1n.5", "SyntaxError: Unexpected number", 1, 3},
		{".5n", "SyntaxError: Invalid or unexpected token", 1, 1},
		{"01n", "SyntaxError: Invalid or unexpected token", 1, 1},
		{"'abc", "SyntaxError: Invalid or unexpected token", 1, 1},
		{"\"abc", "SyntaxError: Invalid or unexpected token", 1, 1},
		{"`abc", "SyntaxError: Unexpected end of input", 1, 5},
		{"/abc", "SyntaxError: Invalid regular expression: missing /", 1, 1},
		{"/abc/gg", "SyntaxError: Invalid regular expression flags", 1, 1},
		{"/abc/x", "SyntaxError: Invalid regular expression flags", 1, 1},
		{"/(/", "SyntaxError: Invalid regular expression: /(/: Unterminated group", 1, 1},
		{"/a{2,1}/", "SyntaxError: Invalid regular expression: /a{2,1}/: numbers out of order in {} quantifier", 1, 1},
		{"'\\x0g'", "SyntaxError: Invalid hexadecimal escape sequence", 1, 2},
		{"'\\u{110000}'", "SyntaxError: Undefined Unicode code-point", 1, 2},
		{"'\\u00g0'", "SyntaxError: Invalid Unicode escape sequence", 1, 2},
		{"`\\u{g}`", "SyntaxError: Invalid Unicode escape sequence", 1, 5},
		{"`${a`", "SyntaxError: Unexpected end of input", 1, 6},
		{"/* abc", "SyntaxError: Invalid or unexpected token", 1, 1},
		{"a = 1 /* x", "SyntaxError: Invalid or unexpected token", 1, 7},
		{"<!-- x", "no error", 0, 0},
		{"#", "SyntaxError: Invalid or unexpected token", 1, 1},
		{"@", "SyntaxError: Invalid or unexpected token", 1, 1},
		{"\\u0030", "SyntaxError: Invalid or unexpected token", 1, 1},
		{"\\u0061wait: 1", "no error", 0, 0},
		{"v\\u0061r a", "SyntaxError: Keyword must not contain escaped characters", 1, 1},
		{"x = { a b }", "SyntaxError: Unexpected identifier 'b'", 1, 9},
		{"x = [1 2]", "SyntaxError: Unexpected number", 1, 8},
		{"f(1 2)", "SyntaxError: missing ) after argument list", 1, 3},
		{"f(1, 2", "SyntaxError: missing ) after argument list", 1, 6},
		{"f(a, ...", "SyntaxError: Unexpected end of input", 1, 9},
		{"f(...)", "SyntaxError: Unexpected token ')'", 1, 6},
		{"x = {a: 1,, b: 2}", "SyntaxError: Unexpected token ','", 1, 11},
		{"x = (1, 2,)", "SyntaxError: Unexpected token ')'", 1, 11},
		{"x = ()", "SyntaxError: Unexpected token ')'", 1, 6},
		{"() => {}()", "SyntaxError: Unexpected token '('", 1, 9},
		{"async () => {}()", "SyntaxError: Unexpected token '('", 1, 15},
		{"a ? b", "SyntaxError: Unexpected end of input", 1, 6},
		{"a ? b :", "SyntaxError: Unexpected end of input", 1, 8},
		{"switch (a) { case 1 }", "SyntaxError: Unexpected token '}'", 1, 21},
		{"do x while (1)", "SyntaxError: Unexpected token 'while'", 1, 6},
		{"for (;;", "SyntaxError: Unexpected end of input", 1, 8},
		{"for (let [a] = 1, b of c);", "SyntaxError: Invalid left-hand side in for-of loop: Must have a single binding.", 1, 10},
		{"for (var i, j of x);", "SyntaxError: Invalid left-hand side in for-of loop: Must have a single binding.", 1, 10},
		{"for await (x of y);", "SyntaxError: Unexpected reserved word", 1, 5},
		{"try {} catch {} catch {}", "SyntaxError: Unexpected token 'catch'", 1, 17},
		{"try {} catch (a, b) {}", "SyntaxError: Unexpected token ','", 1, 16},
		{"try {} catch ([a] = 1) {}", "SyntaxError: Unexpected token '='", 1, 19},
		{"class { }", "SyntaxError: Unexpected token '{'", 1, 7},
		{"class A extends { }", "SyntaxError: Unexpected end of input", 1, 20},
		{"class A { a b }", "SyntaxError: Unexpected identifier 'b'", 1, 13},
		{"class A { static { await } }", "SyntaxError: Unexpected reserved word", 1, 20},
		{"class A { static { return } }", "SyntaxError: Illegal return statement", 1, 20},
		{"class A { static { arguments } }", "SyntaxError: 'arguments' is not allowed in class field initializer or static initialization block", 1, 20},
		{"class A { x = arguments }", "SyntaxError: 'arguments' is not allowed in class field initializer or static initialization block", 1, 15},
		{"function f() { 'use strict'; 08 }", "SyntaxError: Decimals with leading zeros are not allowed in strict mode.", 1, 30},
		{"function f(a) { 'use strict'; var a; let a; }", "SyntaxError: Identifier 'a' has already been declared", 1, 42},
		{"function f() { let a; { var a; } }", "SyntaxError: Identifier 'a' has already been declared", 1, 29},
		{"label: label2: label: 1", "SyntaxError: Label 'label' has already been declared", 1, 16},
		{"a => a => {", "SyntaxError: Unexpected end of input", 1, 12},
		{"{", "SyntaxError: Unexpected end of input", 1, 2},
		{"}", "SyntaxError: Unexpected token '}'", 1, 1},
		{")", "SyntaxError: Unexpected token ')'", 1, 1},
		{"(", "SyntaxError: Unexpected end of input", 1, 2},
		{"[", "SyntaxError: Unexpected end of input", 1, 2},
		{"]", "SyntaxError: Unexpected token ']'", 1, 1},
		{"a\n++\nb", "ReferenceError: a is not defined", 0, 0},
		{"var a = 1\nvar b = a\n(1)\nlet x = y +", "SyntaxError: Unexpected end of input", 4, 12},
		{"x = 1;\n\n  a b", "SyntaxError: Unexpected identifier 'b'", 3, 5},
		{"/*\n*/ a b", "SyntaxError: Unexpected identifier 'b'", 2, 6},
		{"function f() {\n  return 1 +\n}", "SyntaxError: Unexpected token '}'", 3, 1},
		{"if (a) {\n  b(\n}\n", "SyntaxError: Unexpected token '}'", 3, 1},
	} {
		re := New().Realm()
		got := "no error"
		var line, col int
		if _, err := re.RunScript("", c.src); err != nil {
			ex, ok := err.(*Exception)
			if !ok {
				t.Errorf("%q: %v", c.src, err)
				continue
			}
			got = firstLine(ex.Error())
			_, line, col, _ = ex.SyntaxLocation()
		}
		if got != c.want {
			t.Errorf("%q:\n got  %s\n want %s", c.src, got, c.want)
		} else if c.line > 0 && (line != c.line || col != c.col) {
			t.Errorf("%q: at %d:%d, want %d:%d", c.src, line, col, c.line, c.col)
		}
	}
}

func TestV8JSONErrors(t *testing.T) {
	re := New().Realm()
	run := func(fn, src string) string {
		if err := re.Global().Set("src", Str(src)); err != nil {
			t.Fatal(err)
		}
		v, err := re.RunScript("", "try { JSON."+fn+"(src); 'no error' } catch (e) { e.name + ': ' + e.message }")
		if err != nil {
			t.Fatal(err)
		}
		return v.String()
	}
	for _, c := range []struct{ src, want string }{
		{"{a:1}", "SyntaxError: Expected property name or '}' in JSON at position 1 (line 1 column 2)"},
		{"{\"a\":1,}", "SyntaxError: Expected double-quoted property name in JSON at position 7 (line 1 column 8)"},
		{"[1,]", "SyntaxError: Unexpected token ']', \"[1,]\" is not valid JSON"},
		{"[1 2]", "SyntaxError: Expected ',' or ']' after array element in JSON at position 3 (line 1 column 4)"},
		{"{\"a\" 1}", "SyntaxError: Expected ':' after property name in JSON at position 5 (line 1 column 6)"},
		{"{\"a\":1 \"b\":2}", "SyntaxError: Expected ',' or '}' after property value in JSON at position 7 (line 1 column 8)"},
		{"", "SyntaxError: Unexpected end of JSON input"},
		{" ", "SyntaxError: Unexpected end of JSON input"},
		{"\"abc", "SyntaxError: Unterminated string in JSON at position 4 (line 1 column 5)"},
		{"\"a\\x\"", "SyntaxError: Bad escaped character in JSON at position 3 (line 1 column 4)"},
		{"\"a\\u12g4\"", "SyntaxError: Bad Unicode escape in JSON at position 6 (line 1 column 7)"},
		{"\"a\tb\"", "SyntaxError: Bad control character in string literal in JSON at position 2 (line 1 column 3)"},
		{"-", "SyntaxError: No number after minus sign in JSON at position 1 (line 1 column 2)"},
		{"-a", "SyntaxError: No number after minus sign in JSON at position 1 (line 1 column 2)"},
		{"1.", "SyntaxError: Unterminated fractional number in JSON at position 2 (line 1 column 3)"},
		{"1e", "SyntaxError: Exponent part is missing a number in JSON at position 2 (line 1 column 3)"},
		{"1e+", "SyntaxError: Exponent part is missing a number in JSON at position 3 (line 1 column 4)"},
		{"01", "SyntaxError: Unexpected number in JSON at position 1 (line 1 column 2)"},
		{"1 2", "SyntaxError: Unexpected non-whitespace character after JSON at position 2 (line 1 column 3)"},
		{"tru", "SyntaxError: Unexpected end of JSON input"},
		{"nul", "SyntaxError: Unexpected end of JSON input"},
		{"undefined", "SyntaxError: \"undefined\" is not valid JSON"},
		{"'a'", "SyntaxError: Unexpected token ''', \"'a'\" is not valid JSON"},
		{"{\"a\":}", "SyntaxError: Unexpected token '}', \"{\"a\":}\" is not valid JSON"},
		{"[", "SyntaxError: Unexpected end of JSON input"},
		{"{", "SyntaxError: Expected property name or '}' in JSON at position 1 (line 1 column 2)"},
		{"{\"a\"", "SyntaxError: Expected ':' after property name in JSON at position 4 (line 1 column 5)"},
		{"{\"a\":", "SyntaxError: Unexpected end of JSON input"},
		{"[1", "SyntaxError: Expected ',' or ']' after array element in JSON at position 2 (line 1 column 3)"},
		{"NaN", "SyntaxError: \"NaN\" is not valid JSON"},
		{"Infinity", "SyntaxError: \"Infinity\" is not valid JSON"},
		{"{\"a\":1}x", "SyntaxError: Unexpected non-whitespace character after JSON at position 7 (line 1 column 8)"},
		{"\"abc\"def", "SyntaxError: Unexpected non-whitespace character after JSON at position 5 (line 1 column 6)"},
		{"{\"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\": x}", "SyntaxError: Unexpected token 'x', ...\"aaaaaaa\": x}\" is not valid JSON"},
		{"xxxxxxxxxxxxxxxxxxxxxxxxxxxxxx", "SyntaxError: Unexpected token 'x', \"xxxxxxxxxx\"... is not valid JSON"},
		{"[1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20, x]", "SyntaxError: Unexpected token 'x', ...\"18,19,20, x]\" is not valid JSON"},
		{"{\n\"a\": 1,\n\"b\": x\n}", "SyntaxError: Unexpected token 'x', \"{\n\"a\": 1,\n\"b\": x\n}\" is not valid JSON"},
		{".5", "SyntaxError: Unexpected token '.', \".5\" is not valid JSON"},
		{"+1", "SyntaxError: Unexpected token '+', \"+1\" is not valid JSON"},
		{"0x10", "SyntaxError: Unexpected non-whitespace character after JSON at position 1 (line 1 column 2)"},
		{"[,1]", "SyntaxError: Unexpected token ',', \"[,1]\" is not valid JSON"},
		{"{,}", "SyntaxError: Expected property name or '}' in JSON at position 1 (line 1 column 2)"},
		{"\"\\u00\"", "SyntaxError: Bad Unicode escape in JSON at position 5 (line 1 column 6)"},
		{"{\"a\":1,\"b\"}", "SyntaxError: Expected ':' after property name in JSON at position 10 (line 1 column 11)"},
		{"\u00a0 1", "SyntaxError: Unexpected token '\u00a0', \"\u00a0 1\" is not valid JSON"},
	} {
		if got := run("parse", c.src); got != c.want {
			t.Errorf("JSON.parse(%q):\n got  %s\n want %s", c.src, got, c.want)
		}
	}
	for _, c := range []struct{ src, parse, raw string }{
		{"", "SyntaxError: Unexpected end of JSON input", "SyntaxError: Invalid value for JSON.rawJSON"},
		{" 1", "no error", "SyntaxError: Unexpected token ' ', \" 1\" is not valid JSON"},
		{"{}", "no error", "SyntaxError: Unexpected token '{', \"{}\" is not valid JSON"},
		{"[1]", "no error", "SyntaxError: Unexpected token '[', \"[1]\" is not valid JSON"},
		{"1 x", "SyntaxError: Unexpected non-whitespace character after JSON at position 2 (line 1 column 3)", "SyntaxError: Invalid value for JSON.rawJSON"},
		{"tru", "SyntaxError: Unexpected end of JSON input", "SyntaxError: Unexpected end of JSON input"},
		{"\"a", "SyntaxError: Unterminated string in JSON at position 2 (line 1 column 3)", "SyntaxError: Unterminated string in JSON at position 2 (line 1 column 3)"},
		{"trux", "SyntaxError: Unexpected token 'x', \"trux\" is not valid JSON", "SyntaxError: Unexpected token 'x', \"trux\" is not valid JSON"},
		{"[01]", "SyntaxError: Unexpected number in JSON at position 2 (line 1 column 3)", "SyntaxError: Unexpected token '[', \"[01]\" is not valid JSON"},
		{"\"\\u00", "SyntaxError: Bad Unicode escape in JSON at position 5 (line 1 column 6)", "SyntaxError: Bad Unicode escape in JSON at position 5 (line 1 column 6)"},
		{"\"\\", "SyntaxError: Unexpected end of JSON input", "SyntaxError: Unexpected end of JSON input"},
		{"\"\\中\"", "SyntaxError: Unexpected token '中', \"\"\\中\"\" is not valid JSON", "SyntaxError: Unexpected token '中', \"\"\\中\"\" is not valid JSON"},
		{"-", "SyntaxError: No number after minus sign in JSON at position 1 (line 1 column 2)", "SyntaxError: No number after minus sign in JSON at position 1 (line 1 column 2)"},
		{"[1,2", "SyntaxError: Expected ',' or ']' after array element in JSON at position 4 (line 1 column 5)", "SyntaxError: Unexpected token '[', \"[1,2\" is not valid JSON"},
		{"{\"a\":1", "SyntaxError: Expected ',' or '}' after property value in JSON at position 6 (line 1 column 7)", "SyntaxError: Unexpected token '{', \"{\"a\":1\" is not valid JSON"},
		{"nulL", "SyntaxError: Unexpected token 'L', \"nulL\" is not valid JSON", "SyntaxError: Unexpected token 'L', \"nulL\" is not valid JSON"},
		{"tr\"", "SyntaxError: Unexpected string in JSON at position 2 (line 1 column 3)", "SyntaxError: Unexpected string in JSON at position 2 (line 1 column 3)"},
		{"t1", "SyntaxError: Unexpected number in JSON at position 1 (line 1 column 2)", "SyntaxError: Unexpected number in JSON at position 1 (line 1 column 2)"},
		{"[object Object]", "SyntaxError: \"[object Object]\" is not valid JSON", "SyntaxError: \"[object Object]\" is not valid JSON"},
		{"x\r\ny", "SyntaxError: Unexpected token 'x', \"x\r\ny\" is not valid JSON", "SyntaxError: Unexpected token 'x', \"x\r\ny\" is not valid JSON"},
		{"\r\n\r\nx", "SyntaxError: Unexpected token 'x', \"\r\n\r\nx\" is not valid JSON", "SyntaxError: Unexpected token '\r', \"\r\n\r\nx\" is not valid JSON"},
		{"\n\r x", "SyntaxError: Unexpected token 'x', \"\n\r x\" is not valid JSON", "SyntaxError: Unexpected token '\n', \"\n\r x\" is not valid JSON"},
		{"\"\u2028\"", "no error", "no error"},
		{"{\"a\" : 1, \"b\" : [1, 2, x, 4, 5, 6, 7, 8]}", "SyntaxError: Unexpected token 'x', ...\" : [1, 2, x, 4, 5, 6\"... is not valid JSON", "SyntaxError: Unexpected token '{', \"{\"a\" : 1, \"... is not valid JSON"},
		{"1.5e", "SyntaxError: Exponent part is missing a number in JSON at position 4 (line 1 column 5)", "SyntaxError: Exponent part is missing a number in JSON at position 4 (line 1 column 5)"},
		{"-0", "no error", "no error"},
		{"[-]", "SyntaxError: No number after minus sign in JSON at position 2 (line 1 column 3)", "SyntaxError: Unexpected token '[', \"[-]\" is not valid JSON"},
		{"1E+x", "SyntaxError: Exponent part is missing a number in JSON at position 3 (line 1 column 4)", "SyntaxError: Exponent part is missing a number in JSON at position 3 (line 1 column 4)"},
		{"0.e1", "SyntaxError: Unterminated fractional number in JSON at position 2 (line 1 column 3)", "SyntaxError: Unterminated fractional number in JSON at position 2 (line 1 column 3)"},
	} {
		if got := run("parse", c.src); got != c.parse {
			t.Errorf("JSON.parse(%q):\n got  %s\n want %s", c.src, got, c.parse)
		}
		if got := run("rawJSON", c.src); got != c.raw {
			t.Errorf("JSON.rawJSON(%q):\n got  %s\n want %s", c.src, got, c.raw)
		}
	}
}

func TestV8RegExpErrors(t *testing.T) {
	re := New().Realm()
	for _, c := range []struct{ pattern, flags, ctor, literal string }{
		{"(", "", "SyntaxError: Invalid regular expression: /(/: Unterminated group", "SyntaxError: Invalid regular expression: /(/: Unterminated group"},
		{"a)", "", "SyntaxError: Invalid regular expression: /a)/: Unmatched ')'", "SyntaxError: Invalid regular expression: /a)/: Unmatched ')'"},
		{"a)", "u", "SyntaxError: Invalid regular expression: /a)/u: Unmatched ')'", "SyntaxError: Invalid regular expression: /a)/u: Unmatched ')'"},
		{"(?", "", "SyntaxError: Invalid regular expression: /(?/: Invalid group", "SyntaxError: Invalid regular expression: /(?/: Invalid group"},
		{"(?<", "", "SyntaxError: Invalid regular expression: /(?</: Invalid capture group name", "SyntaxError: Invalid regular expression: /(?</: Invalid capture group name"},
		{"(?<a", "", "SyntaxError: Invalid regular expression: /(?<a/: Invalid capture group name", "SyntaxError: Invalid regular expression: /(?<a/: Invalid capture group name"},
		{"(?<a>", "", "SyntaxError: Invalid regular expression: /(?<a>/: Unterminated group", "SyntaxError: Invalid regular expression: /(?<a>/: Unterminated group"},
		{"(?<1>x)", "", "SyntaxError: Invalid regular expression: /(?<1>x)/: Invalid capture group name", "SyntaxError: Invalid regular expression: /(?<1>x)/: Invalid capture group name"},
		{"(?<a>x)(?<a>y)", "", "SyntaxError: Invalid regular expression: /(?<a>x)(?<a>y)/: Duplicate capture group name", "SyntaxError: Invalid regular expression: /(?<a>x)(?<a>y)/: Duplicate capture group name"},
		{"(?<a>x)|(?<a>y)", "", "no error", "no error"},
		{"\\k<b>(?<a>x)", "", "SyntaxError: Invalid regular expression: /\\k<b>(?<a>x)/: Invalid named capture referenced", "SyntaxError: Invalid regular expression: /\\k<b>(?<a>x)/: Invalid named capture referenced"},
		{"\\k<a", "", "no error", "no error"},
		{"\\k", "u", "SyntaxError: Invalid regular expression: /\\k/u: Invalid named reference", "SyntaxError: Invalid regular expression: /\\k/u: Invalid named reference"},
		{"\\k<b>", "u", "SyntaxError: Invalid regular expression: /\\k<b>/u: Invalid named capture referenced", "SyntaxError: Invalid regular expression: /\\k<b>/u: Invalid named capture referenced"},
		{"(?<a>.)\\k", "", "SyntaxError: Invalid regular expression: /(?<a>.)\\k/: Invalid named reference", "SyntaxError: Invalid regular expression: /(?<a>.)\\k/: Invalid named reference"},
		{"(?<a>.)\\k<b>", "", "SyntaxError: Invalid regular expression: /(?<a>.)\\k<b>/: Invalid named capture referenced", "SyntaxError: Invalid regular expression: /(?<a>.)\\k<b>/: Invalid named capture referenced"},
		{"*", "", "SyntaxError: Invalid regular expression: /*/: Nothing to repeat", "SyntaxError: Invalid or unexpected token"},
		{"+", "", "SyntaxError: Invalid regular expression: /+/: Nothing to repeat", "SyntaxError: Invalid regular expression: /+/: Nothing to repeat"},
		{"?", "", "SyntaxError: Invalid regular expression: /?/: Nothing to repeat", "SyntaxError: Invalid regular expression: /?/: Nothing to repeat"},
		{"a**", "", "SyntaxError: Invalid regular expression: /a**/: Nothing to repeat", "SyntaxError: Invalid regular expression: /a**/: Nothing to repeat"},
		{"a{2,1}", "", "SyntaxError: Invalid regular expression: /a{2,1}/: numbers out of order in {} quantifier", "SyntaxError: Invalid regular expression: /a{2,1}/: numbers out of order in {} quantifier"},
		{"{", "", "no error", "no error"},
		{"{", "u", "SyntaxError: Invalid regular expression: /{/u: Lone quantifier brackets", "SyntaxError: Invalid regular expression: /{/u: Lone quantifier brackets"},
		{"}", "u", "SyntaxError: Invalid regular expression: /}/u: Lone quantifier brackets", "SyntaxError: Invalid regular expression: /}/u: Lone quantifier brackets"},
		{"]", "u", "SyntaxError: Invalid regular expression: /]/u: Lone quantifier brackets", "SyntaxError: Invalid regular expression: /]/u: Lone quantifier brackets"},
		{"a{1", "", "no error", "no error"},
		{"a{1", "u", "SyntaxError: Invalid regular expression: /a{1/u: Incomplete quantifier", "SyntaxError: Invalid regular expression: /a{1/u: Incomplete quantifier"},
		{"a{1,", "", "no error", "no error"},
		{"x{2}{3}", "", "SyntaxError: Invalid regular expression: /x{2}{3}/: Nothing to repeat", "SyntaxError: Invalid regular expression: /x{2}{3}/: Nothing to repeat"},
		{"^*", "u", "SyntaxError: Invalid regular expression: /^*/u: Nothing to repeat", "SyntaxError: Invalid regular expression: /^*/u: Nothing to repeat"},
		{"$*", "u", "SyntaxError: Invalid regular expression: /$*/u: Nothing to repeat", "SyntaxError: Invalid regular expression: /$*/u: Nothing to repeat"},
		{"\\b*", "u", "SyntaxError: Invalid regular expression: /\\b*/u: Nothing to repeat", "SyntaxError: Invalid regular expression: /\\b*/u: Nothing to repeat"},
		{"(?=a)*", "u", "SyntaxError: Invalid regular expression: /(?=a)*/u: Invalid quantifier", "SyntaxError: Invalid regular expression: /(?=a)*/u: Invalid quantifier"},
		{"(?<=a)*", "", "SyntaxError: Invalid regular expression: /(?<=a)*/: Invalid quantifier", "SyntaxError: Invalid regular expression: /(?<=a)*/: Invalid quantifier"},
		{"(?:a", "", "SyntaxError: Invalid regular expression: /(?:a/: Unterminated group", "SyntaxError: Invalid regular expression: /(?:a/: Unterminated group"},
		{"(?x)", "", "SyntaxError: Invalid regular expression: /(?x)/: Invalid group", "SyntaxError: Invalid regular expression: /(?x)/: Invalid group"},
		{"(?i-i:a)", "", "SyntaxError: Invalid regular expression: /(?i-i:a)/: Repeated flag in flag group", "SyntaxError: Invalid regular expression: /(?i-i:a)/: Repeated flag in flag group"},
		{"(?ii:a)", "", "SyntaxError: Invalid regular expression: /(?ii:a)/: Repeated flag in flag group", "SyntaxError: Invalid regular expression: /(?ii:a)/: Repeated flag in flag group"},
		{"(?-:a)", "", "SyntaxError: Invalid regular expression: /(?-:a)/: Invalid flag group", "SyntaxError: Invalid regular expression: /(?-:a)/: Invalid flag group"},
		{"(?i)", "", "SyntaxError: Invalid regular expression: /(?i)/: Invalid group", "SyntaxError: Invalid regular expression: /(?i)/: Invalid group"},
		{"(?i-:a)", "", "no error", "no error"},
		{"(?--i:a)", "", "SyntaxError: Invalid regular expression: /(?--i:a)/: Multiple dashes in flag group", "SyntaxError: Invalid regular expression: /(?--i:a)/: Multiple dashes in flag group"},
		{"\\", "", "SyntaxError: Invalid regular expression: /\\/: \\ at end of pattern", "SyntaxError: Invalid regular expression: missing /"},
		{"[\\", "", "SyntaxError: Invalid regular expression: /[\\/: \\ at end of pattern", "SyntaxError: Invalid regular expression: missing /"},
		{"\\1", "u", "SyntaxError: Invalid regular expression: /\\1/u: Invalid escape", "SyntaxError: Invalid regular expression: /\\1/u: Invalid escape"},
		{"\\2(a)", "u", "SyntaxError: Invalid regular expression: /\\2(a)/u: Invalid escape", "SyntaxError: Invalid regular expression: /\\2(a)/u: Invalid escape"},
		{"\\c", "u", "SyntaxError: Invalid regular expression: /\\c/u: Invalid Unicode escape", "SyntaxError: Invalid regular expression: /\\c/u: Invalid Unicode escape"},
		{"\\a", "u", "SyntaxError: Invalid regular expression: /\\a/u: Invalid escape", "SyntaxError: Invalid regular expression: /\\a/u: Invalid escape"},
		{"\\-", "u", "SyntaxError: Invalid regular expression: /\\-/u: Invalid escape", "SyntaxError: Invalid regular expression: /\\-/u: Invalid escape"},
		{"\\u{110000}", "u", "SyntaxError: Invalid regular expression: /\\u{110000}/u: Invalid Unicode escape", "SyntaxError: Invalid regular expression: /\\u{110000}/u: Invalid Unicode escape"},
		{"\\u{", "u", "SyntaxError: Invalid regular expression: /\\u{/u: Invalid Unicode escape", "SyntaxError: Invalid regular expression: /\\u{/u: Invalid Unicode escape"},
		{"\\u12", "u", "SyntaxError: Invalid regular expression: /\\u12/u: Invalid Unicode escape", "SyntaxError: Invalid regular expression: /\\u12/u: Invalid Unicode escape"},
		{"\\x1", "u", "SyntaxError: Invalid regular expression: /\\x1/u: Invalid escape", "SyntaxError: Invalid regular expression: /\\x1/u: Invalid escape"},
		{"\\p", "u", "SyntaxError: Invalid regular expression: /\\p/u: Invalid property name", "SyntaxError: Invalid regular expression: /\\p/u: Invalid property name"},
		{"\\p{", "u", "SyntaxError: Invalid regular expression: /\\p{/u: Invalid property name", "SyntaxError: Invalid regular expression: /\\p{/u: Invalid property name"},
		{"\\p{L", "u", "SyntaxError: Invalid regular expression: /\\p{L/u: Invalid property name", "SyntaxError: Invalid regular expression: /\\p{L/u: Invalid property name"},
		{"\\p{Foo}", "u", "SyntaxError: Invalid regular expression: /\\p{Foo}/u: Invalid property name", "SyntaxError: Invalid regular expression: /\\p{Foo}/u: Invalid property name"},
		{"\\p{Script=Foo}", "u", "SyntaxError: Invalid regular expression: /\\p{Script=Foo}/u: Invalid property name", "SyntaxError: Invalid regular expression: /\\p{Script=Foo}/u: Invalid property name"},
		{"\\P{Basic_Emoji}", "v", "SyntaxError: Invalid regular expression: /\\P{Basic_Emoji}/v: Invalid property name", "SyntaxError: Invalid regular expression: /\\P{Basic_Emoji}/v: Invalid property name"},
		{"[\\p{Foo}]", "u", "SyntaxError: Invalid regular expression: /[\\p{Foo}]/u: Invalid property name in character class", "SyntaxError: Invalid regular expression: /[\\p{Foo}]/u: Invalid property name in character class"},
		{"\\p{Basic_Emoji}", "u", "SyntaxError: Invalid regular expression: /\\p{Basic_Emoji}/u: Invalid property name", "SyntaxError: Invalid regular expression: /\\p{Basic_Emoji}/u: Invalid property name"},
		{"[", "", "SyntaxError: Invalid regular expression: /[/: Unterminated character class", "SyntaxError: Invalid regular expression: missing /"},
		{"[a", "", "SyntaxError: Invalid regular expression: /[a/: Unterminated character class", "SyntaxError: Invalid regular expression: missing /"},
		{"[a", "u", "SyntaxError: Invalid regular expression: /[a/u: Unterminated character class", "SyntaxError: Invalid regular expression: missing /"},
		{"[b-a]", "", "SyntaxError: Invalid regular expression: /[b-a]/: Range out of order in character class", "SyntaxError: Invalid regular expression: /[b-a]/: Range out of order in character class"},
		{"[b-a]", "u", "SyntaxError: Invalid regular expression: /[b-a]/u: Range out of order in character class", "SyntaxError: Invalid regular expression: /[b-a]/u: Range out of order in character class"},
		{"[\\d-a]", "u", "SyntaxError: Invalid regular expression: /[\\d-a]/u: Invalid character class", "SyntaxError: Invalid regular expression: /[\\d-a]/u: Invalid character class"},
		{"[a-\\d]", "u", "SyntaxError: Invalid regular expression: /[a-\\d]/u: Invalid character class", "SyntaxError: Invalid regular expression: /[a-\\d]/u: Invalid character class"},
		{"[\\w-z]", "v", "SyntaxError: Invalid regular expression: /[\\w-z]/v: Invalid character class", "SyntaxError: Invalid regular expression: /[\\w-z]/v: Invalid character class"},
		{"[\\c]", "u", "SyntaxError: Invalid regular expression: /[\\c]/u: Invalid Unicode escape", "SyntaxError: Invalid regular expression: /[\\c]/u: Invalid Unicode escape"},
		{"[\\z]", "u", "SyntaxError: Invalid regular expression: /[\\z]/u: Invalid escape", "SyntaxError: Invalid regular expression: /[\\z]/u: Invalid escape"},
		{"[\\00]", "u", "SyntaxError: Invalid regular expression: /[\\00]/u: Invalid decimal escape", "SyntaxError: Invalid regular expression: /[\\00]/u: Invalid decimal escape"},
		{"[\\1]", "u", "SyntaxError: Invalid regular expression: /[\\1]/u: Invalid decimal escape", "SyntaxError: Invalid regular expression: /[\\1]/u: Invalid decimal escape"},
		{"\\00", "u", "SyntaxError: Invalid regular expression: /\\00/u: Invalid decimal escape", "SyntaxError: Invalid regular expression: /\\00/u: Invalid decimal escape"},
		{"\\01", "u", "SyntaxError: Invalid regular expression: /\\01/u: Invalid decimal escape", "SyntaxError: Invalid regular expression: /\\01/u: Invalid decimal escape"},
		{"\\8", "u", "SyntaxError: Invalid regular expression: /\\8/u: Invalid escape", "SyntaxError: Invalid regular expression: /\\8/u: Invalid escape"},
		{"[&&a]", "v", "SyntaxError: Invalid regular expression: /[&&a]/v: Invalid set operation in character class", "SyntaxError: Invalid regular expression: /[&&a]/v: Invalid set operation in character class"},
		{"[a&&&b]", "v", "SyntaxError: Invalid regular expression: /[a&&&b]/v: Invalid character in character class", "SyntaxError: Invalid regular expression: /[a&&&b]/v: Invalid character in character class"},
		{"[a--]", "v", "SyntaxError: Invalid regular expression: /[a--]/v: Invalid character in character class", "SyntaxError: Invalid regular expression: /[a--]/v: Invalid character in character class"},
		{"[a&&b--c]", "v", "SyntaxError: Invalid regular expression: /[a&&b--c]/v: Invalid set operation in character class", "SyntaxError: Invalid regular expression: /[a&&b--c]/v: Invalid set operation in character class"},
		{"[(]", "v", "SyntaxError: Invalid regular expression: /[(]/v: Invalid character in character class", "SyntaxError: Invalid regular expression: /[(]/v: Invalid character in character class"},
		{"[a-]", "v", "SyntaxError: Invalid regular expression: /[a-]/v: Invalid character in character class", "SyntaxError: Invalid regular expression: /[a-]/v: Invalid character in character class"},
		{"[[a]", "v", "SyntaxError: Invalid regular expression: /[[a]/v: Unterminated character class", "SyntaxError: Invalid regular expression: /[[a]/v: Unterminated character class"},
		{"[^\\q{ab}]", "v", "SyntaxError: Invalid regular expression: /[^\\q{ab}]/v: Negated character class may contain strings", "SyntaxError: Invalid regular expression: /[^\\q{ab}]/v: Negated character class may contain strings"},
		{"[\\q{a", "v", "SyntaxError: Invalid regular expression: /[\\q{a/v: Unterminated character class", "SyntaxError: Invalid regular expression: missing /"},
		{"[\\q]", "v", "SyntaxError: Invalid regular expression: /[\\q]/v: Invalid escape", "SyntaxError: Invalid regular expression: /[\\q]/v: Invalid escape"},
		{"[\\q{\\z}]", "v", "SyntaxError: Invalid regular expression: /[\\q{\\z}]/v: Invalid escape", "SyntaxError: Invalid regular expression: /[\\q{\\z}]/v: Invalid escape"},
		{"[a&&]", "v", "SyntaxError: Invalid regular expression: /[a&&]/v: Invalid character in character class", "SyntaxError: Invalid regular expression: /[a&&]/v: Invalid character in character class"},
		{"[a--b&&c]", "v", "SyntaxError: Invalid regular expression: /[a--b&&c]/v: Invalid set operation in character class", "SyntaxError: Invalid regular expression: /[a--b&&c]/v: Invalid set operation in character class"},
		{"[|]", "v", "SyntaxError: Invalid regular expression: /[|]/v: Invalid character in character class", "SyntaxError: Invalid regular expression: /[|]/v: Invalid character in character class"},
		{"[a]]", "v", "SyntaxError: Invalid regular expression: /[a]]/v: Lone quantifier brackets", "SyntaxError: Invalid regular expression: /[a]]/v: Lone quantifier brackets"},
		{"[a-z&&b]", "v", "SyntaxError: Invalid regular expression: /[a-z&&b]/v: Invalid set operation in character class", "SyntaxError: Invalid regular expression: /[a-z&&b]/v: Invalid set operation in character class"},
		{"[\\d-z]", "v", "SyntaxError: Invalid regular expression: /[\\d-z]/v: Invalid character class", "SyntaxError: Invalid regular expression: /[\\d-z]/v: Invalid character class"},
		{"a{99999999999,1}", "", "SyntaxError: Invalid regular expression: /a{99999999999,1}/: numbers out of order in {} quantifier", "SyntaxError: Invalid regular expression: /a{99999999999,1}/: numbers out of order in {} quantifier"},
		{"(?<𝒜>.)", "", "no error", "no error"},
		{"(?<\\u{110000}>.)", "u", "SyntaxError: Invalid regular expression: /(?<\\u{110000}>.)/u: Invalid Unicode escape", "SyntaxError: Invalid regular expression: /(?<\\u{110000}>.)/u: Invalid Unicode escape"},
		{"(?<a\\u0>.)", "", "SyntaxError: Invalid regular expression: /(?<a\\u0>.)/: Invalid Unicode escape", "SyntaxError: Invalid regular expression: /(?<a\\u0>.)/: Invalid Unicode escape"},
		{"(?<a>.)(?<b>.)\\k<c>", "u", "SyntaxError: Invalid regular expression: /(?<a>.)(?<b>.)\\k<c>/u: Invalid named capture referenced", "SyntaxError: Invalid regular expression: /(?<a>.)(?<b>.)\\k<c>/u: Invalid named capture referenced"},
		{"a", "gg", "SyntaxError: Invalid flags supplied to RegExp constructor 'gg'", "SyntaxError: Invalid regular expression flags"},
		{"a", "x", "SyntaxError: Invalid flags supplied to RegExp constructor 'x'", "SyntaxError: Invalid regular expression flags"},
		{"a", "uv", "SyntaxError: Invalid flags supplied to RegExp constructor 'uv'", "SyntaxError: Invalid regular expression flags"},
		{"a", "Z", "SyntaxError: Invalid flags supplied to RegExp constructor 'Z'", "SyntaxError: Invalid regular expression flags"},
		{"\\u{12}", "v", "no error", "no error"},
		{"[\\-]", "u", "no error", "no error"},
		{"[a-\\-]", "u", "SyntaxError: Invalid regular expression: /[a-\\-]/u: Range out of order in character class", "SyntaxError: Invalid regular expression: /[a-\\-]/u: Range out of order in character class"},
		{"x{1}?{1}", "", "SyntaxError: Invalid regular expression: /x{1}?{1}/: Nothing to repeat", "SyntaxError: Invalid regular expression: /x{1}?{1}/: Nothing to repeat"},
		{"(?<=x)+", "", "SyntaxError: Invalid regular expression: /(?<=x)+/: Invalid quantifier", "SyntaxError: Invalid regular expression: /(?<=x)+/: Invalid quantifier"},
		{"(?!x)+", "u", "SyntaxError: Invalid regular expression: /(?!x)+/u: Invalid quantifier", "SyntaxError: Invalid regular expression: /(?!x)+/u: Invalid quantifier"},
		{"(?!x)+", "", "no error", "no error"},
	} {
		if err := re.Global().Set("p", Str(c.pattern)); err != nil {
			t.Fatal(err)
		}
		if err := re.Global().Set("f", Str(c.flags)); err != nil {
			t.Fatal(err)
		}
		v, err := re.RunScript("", "try { new RegExp(p, f); 'no error' } catch (e) { e.name + ': ' + e.message }")
		if err != nil {
			t.Fatal(err)
		}
		if got := v.String(); got != c.ctor {
			t.Errorf("new RegExp(%q, %q):\n got  %s\n want %s", c.pattern, c.flags, got, c.ctor)
		}
		got := "no error"
		if _, err := re.RunScript("", "/"+c.pattern+"/"+c.flags); err != nil {
			got = firstLine(err.Error())
		}
		if got != c.literal {
			t.Errorf("/%s/%s:\n got  %s\n want %s", c.pattern, c.flags, got, c.literal)
		}
	}
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
