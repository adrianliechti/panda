package js

import "testing"

func TestRegExpFastPaths(t *testing.T) {
	cases := []struct{ src, want string }{
		{`"aXbXc".replace(/X/g, "-")`, "a-b-c"},
		{`"abc".replace(/x*/g, "-")`, "-a-b-c-"},
		{`"\u{1F600}\u{1F600}".replace(/(?:)/gu, "-")`, "-\U0001F600-\U0001F600-"},
		{`"\u{1F600}".replace(/(?:)/g, "-").length`, "5"},
		{`"john smith".replace(/(\w+)\s(\w+)/, "$2, $1")`, "smith, john"},
		{`"x".replace(/(?<a>x)/, "[$<a>$&$$$'$\u0060]")`, "[xx$]"},
		{`"2020-01-02".replace(/(?<y>\d+)-(?<m>\d+)-(?<d>\d+)/, (...a) => JSON.stringify(a[a.length-1]))`, `{"y":"2020","m":"01","d":"02"}`},
		{`"abc".replace(/b/, (m, p, s) => m + p + s)`, "ab1abcc"},
		{`var re = /a/y; re.lastIndex = 1; ["aa".replace(re, "b"), re.lastIndex].join()`, "ab,2"},
		{`var re = /a/y; re.lastIndex = 1; ["ba".replace(re, "b"), re.lastIndex].join()`, "bb,2"},
		{`var re = /a/y; ["ba".replace(re, "c"), re.lastIndex].join()`, "ba,0"},
		{`var re = /a/g; re.lastIndex = 5; ["aa".replace(re, "b"), re.lastIndex].join()`, "bb,0"},
		{`var re = /a/; re.lastIndex = 5; ["aa".replace(re, "b"), re.lastIndex].join()`, "ba,5"},
		{`var re = /a/g; re.test("aa"); var i1 = re.lastIndex; re.test("aa"); var i2 = re.lastIndex; re.test("aa"); [i1, i2, re.lastIndex].join()`, "1,2,0"},
		{`var re = /a/g; re.lastIndex = 7; [re.test("aaa"), re.lastIndex].join()`, "false,0"},
		{`var re = /a/; re.lastIndex = 7; [re.test("aaa"), re.lastIndex].join()`, "true,7"},
		{`var re = /a/g; re.lastIndex = {valueOf() { return 1 }}; [re.test("ab"), re.lastIndex].join()`, "false,0"},
		{`"a, b,c ,d".split(/\s*,\s*/).join("|")`, "a|b|c|d"},
		{`"a1b2c".split(/(\d)/).join("|")`, "a|1|b|2|c"},
		{`"a1b2c".split(/(\d)/, 2).join("|")`, "a|1"},
		{`"abc".split(/(?:)/).join("|")`, "a|b|c"},
		{`"".split(/x/).length + "," + "".split(/(?:)/).length`, "1,0"},
		{`"\u{1F600}x".split(/(?:)/u).length`, "2"},
		{`"\u{1F600}x".split(/(?:)/).length`, "3"},
		{`"ab".split(/a|(z)/).map(String).join("|")`, "|undefined|b"},
		{`"aaa".match(/a*?/g).join("|")`, "|||"},
		{`"aXbX".match(/X/g).join()`, "X,X"},
		{`"ab".match(/x/g)`, "null"},
		{`var re = /a/g; re.lastIndex = 3; "aa".match(re).length + "," + re.lastIndex`, "2,0"},
		{`"abc".match(/b/).index`, "1"},
		// modified objects take the generic paths
		{`var re = /a/g; re.exec = function () { return null }; "aa".replace(re, "b")`, "aa"},
		{`var re = /b/g; Object.defineProperty(re, "flags", {value: ""}); "bb".replace(re, "x") + re.lastIndex`, "xb1"},
		{`class R extends RegExp { exec(s) { return super.exec(s) } }; "aa".replace(new R("a", "g"), "b")`, "bb"},
		{`var saved = RegExp.prototype.exec; RegExp.prototype.exec = function () { return null }; var r = /a/.test("a"); RegExp.prototype.exec = saved; r`, "false"},
		{`var calls = 0; var desc = Object.getOwnPropertyDescriptor(RegExp.prototype, "global"); Object.defineProperty(RegExp.prototype, "global", {get() { calls++; return desc.get.call(this) }, configurable: true}); "aa".replace(/a/g, "b"); Object.defineProperty(RegExp.prototype, "global", desc); calls > 0`, "true"},
		{`var sp = Object.getOwnPropertyDescriptor(RegExp, Symbol.species); var used = false; Object.defineProperty(RegExp, Symbol.species, {get() { used = true; return RegExp }, configurable: true}); "a,b".split(/,/); Object.defineProperty(RegExp, Symbol.species, sp); used`, "true"},
		{`"The Quick".replace(/\b(\w)(\w*)/g, (m, a, b) => a.toLowerCase() + b.toUpperCase())`, "tHE qUICK"},
		{`"x".replace(/x/, function () { return arguments.length })`, "3"},
		{`var kept; "ab".replace(/(a)/, function (...r) { kept = r; return "" }); "c".replace(/(c)/, function () { return "" }); kept.join()`, "a,a,0,ab"},
	}
	r := New()
	re := r.Realm()
	for _, c := range cases {
		got := mustRun(t, re, c.src).String()
		if got != c.want {
			t.Errorf("%s = %q, want %q", c.src, got, c.want)
		}
	}
}
