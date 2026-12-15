package regexp_test

import (
	"fmt"
	"math/rand"
	"testing"
	"unicode/utf16"

	"panda/js/regexp"
	old "panda/js/regexp/oldre_tmp"
)

var diffPatterns = []struct{ p, f string }{
	{`a`, ""}, {`abc`, ""}, {`a|b|c`, ""}, {`(a)(b)?`, ""}, {`a*`, ""}, {`a+?`, ""}, {`a{2,3}`, ""}, {`a{2,}?b`, ""},
	{`(a|ab)(c|bcd)(d*)`, ""}, {`(a*)*b`, ""}, {`(a*)+`, ""}, {`(?:a|b)*c`, ""}, {`(a+|b)*`, ""}, {`(a+|b){0,}`, ""},
	{`(z)((a+)?(b+)?(c))*`, ""}, {`(?=(a+))a*b\1`, ""}, {`(?=(a+))`, ""}, {`(.*?)a(?!(a+)b\2c)\2(.*)`, ""},
	{`(?<=\$)\d+(\.\d*)?`, ""}, {`(?<!\$)\d+`, ""}, {`(?<=(\d+)(\d+))$`, ""}, {`(?<=\1(a))b`, ""}, {`(?<=(?<a>\w){3})f`, ""},
	{`^\s+|\s+$`, "g"}, {`,\s*`, ""}, {`\b(\w)(\w*)`, ""}, {`\B\w`, ""}, {`(\w+)@(\w+)\.com`, ""},
	{`^([a-z][a-z0-9+.-]*):\/\/([^\/?#:]+)(?::(\d+))?(\/[^?#]*)?(?:\?([^#]*))?(?:#(.*))?$`, "i"},
	{`ABC`, "i"}, {`[a-c]+`, "i"}, {`K`, "i"}, {`K`, "iu"}, {`k`, "iu"}, {`ß`, "i"}, {`[^a]`, "i"},
	{`^a`, "m"}, {`a$`, "m"}, {`^$`, "m"}, {`.`, ""}, {`.`, "s"}, {`.+`, "u"}, {`\u{1F600}`, "u"}, {`[\u{1F600}-\u{1F64F}]`, "u"},
	{`\ud83d`, "u"}, {`\ude00`, "u"}, {`\ud83d`, ""}, {`.`, "u"}, {`^.$`, "u"}, {`^.$`, ""},
	{`(a)|b`, ""}, {`(?:(a)|b)+`, ""}, {`(a\1)`, ""}, {`(a)\1`, "i"}, {`\1(a)`, ""}, {`(?<x>a)\k<x>`, ""},
	{`(?<x>a)|(?<x>b)`, ""}, {`x*y+$`, ""}, {`[xyz]*1`, ""}, {`(?:ab)*?c`, ""}, {`a??b`, ""}, {`(a?)??b`, ""},
	{`(?:)`, ""}, {`(?:a*)*`, ""}, {`(?:a?)*?b`, ""}, {`(?=a)*`, ""}, {`(a|b)*?c`, ""}, {`[^]`, ""}, {`[]`, ""},
	{`\d{3}-\d{4}`, ""}, {`[\w-]+\.(js|css)`, ""}, {`(?i:a)b`, ""}, {`(?-i:a)b`, "i"}, {`[\p{L}--[a-z]]`, "v"},
	{`[\q{abc|d}x]`, "v"}, {`\p{Lu}+`, "u"}, {`(a)(?:b(c))*`, ""}, {`(?:(a)|(b))+`, ""}, {`((a)|b)+`, ""},
	{`a(?=b)`, ""}, {`a(?!b)`, ""}, {`(?<=a)b`, ""}, {`(?<!a)b`, ""}, {`(?<=a+)b`, ""}, {`(?<=a*?)b`, ""}, {`(?<=^|,)\w`, ""},
	{`\s+$`, ""}, {`\s+$`, "m"}, {`[^,]+`, "g"}, {`(\d+)\s*(px|em)`, ""}, {`^(?:\+|-)?\d+$`, ""}, {`\$\{(\w+)\}`, "g"},
}

var diffInputs = []string{
	"", "a", "aa", "aaa", "ab", "abc", "aab", "abcd", "zaacbbbcac", "aaab", "baaabac", "$1.50 $2", "12345", "hello world",
	"   hello world, this is a test   ", "alpha, beta,gamma,  delta", "the quick brown fox", "mail someone@example.com now",
	"https://example.com:8080/path?x=1#frag", "HTTP://X.ORG/", "ABC abc AbC", "K k K", "ß SS", "a\nb\nc", "\n", "x\r\ny",
	"\U0001F600\U0001F601", "a\U0001F600b", "\x01", "\x02x", "\x01\x02", "a\x01b", "xyz1", "xxyy", "abababc", "ac", "bc", "aabbcc",
	"555-1234", "file-name.js x.css", "foo_bar", "a,b,,c", "10px 2em", "+42", "-x", "${a} ${bb}", "abcdef ABCDEF", "qwerty",
}

func toU16(s string) []uint16 {
	u := utf16.Encode([]rune(s))
	for i, c := range u {
		switch c {
		case 1:
			u[i] = 0xd83d
		case 2:
			u[i] = 0xde00
		}
	}
	return u
}

func TestDifferential(t *testing.T) {
	m := &regexp.Machine{}
	rnd := rand.New(rand.NewSource(1))
	inputs := append([]string(nil), diffInputs...)
	alpha := []rune("abc$1,. \nxyzAB\U0001F600")
	for i := 0; i < 300; i++ {
		n := rnd.Intn(12)
		var rs []rune
		for j := 0; j < n; j++ {
			rs = append(rs, alpha[rnd.Intn(len(alpha))])
		}
		inputs = append(inputs, string(rs))
	}
	checked := 0
	for _, pt := range diffPatterns {
		pu := toU16(pt.p)
		nre, err1 := regexp.Compile(pu, pt.f)
		ore, err2 := old.Compile(pu, pt.f)
		if (err1 == nil) != (err2 == nil) {
			t.Errorf("/%s/%s: compile mismatch %v vs %v", pt.p, pt.f, err1, err2)
			continue
		}
		if err1 != nil {
			continue
		}
		for _, in := range inputs {
			u := toU16(in)
			ascii := true
			for _, c := range u {
				if c >= 128 || c < 3 {
					ascii = false
				}
			}
			for start := 0; start <= len(u); start++ {
				for _, sticky := range []bool{false, true} {
					want := ore.Match(u, start, sticky, nil)
					got := nre.Match(u, start, sticky, nil)
					if fmt.Sprint(got) != fmt.Sprint(want) {
						t.Errorf("/%s/%s on %q start %d sticky %v: got %v want %v", pt.p, pt.f, in, start, sticky, got, want)
					}
					if ascii {
						g2 := m.Exec(nre, in, nil, start, sticky, nil)
						if fmt.Sprint(g2) != fmt.Sprint(want) {
							t.Errorf("ASCII /%s/%s on %q start %d sticky %v: got %v want %v", pt.p, pt.f, in, start, sticky, g2, want)
						}
					}
					checked++
				}
			}
		}
	}
	t.Logf("%d comparisons", checked)
}

func randPattern(rnd *rand.Rand, depth int) string {
	atoms := []string{"a", "b", "c", ".", "[ab]", "[^a]", "\\w", "\\s", "x", "\\b", "^", "$"}
	quants := []string{"", "", "", "*", "+", "?", "{1,2}", "{0,3}", "*?", "+?", "??", "{2}"}
	n := 1 + rnd.Intn(4)
	s := ""
	for i := 0; i < n; i++ {
		var a string
		switch r := rnd.Intn(10); {
		case r < 6 || depth > 2:
			a = atoms[rnd.Intn(len(atoms))]
		case r == 6:
			a = "(" + randPattern(rnd, depth+1) + ")"
		case r == 7:
			a = "(?:" + randPattern(rnd, depth+1) + "|" + randPattern(rnd, depth+1) + ")"
		case r == 8:
			a = []string{"(?=", "(?!", "(?<=", "(?<!"}[rnd.Intn(4)] + randPattern(rnd, depth+1) + ")"
		default:
			a = "\\1"
		}
		q := quants[rnd.Intn(len(quants))]
		if a == "^" || a == "$" || a == "\\b" || a[0] == '(' && len(a) > 2 && a[1] == '?' && (a[2] == '=' || a[2] == '!' || a[2] == '<') {
			q = ""
		}
		s += a + q
	}
	return s
}

func TestDifferentialRandom(t *testing.T) {
	rnd := rand.New(rand.NewSource(7))
	alpha := []rune("abcx \n")
	var inputs []string
	for i := 0; i < 40; i++ {
		n := rnd.Intn(9)
		var rs []rune
		for j := 0; j < n; j++ {
			rs = append(rs, alpha[rnd.Intn(len(alpha))])
		}
		inputs = append(inputs, string(rs))
	}
	m := &regexp.Machine{}
	bad := 0
	for i := 0; i < 4000 && bad < 20; i++ {
		p := randPattern(rnd, 0)
		flags := []string{"", "i", "m", "s", "u", "g"}[rnd.Intn(6)]
		pu := toU16(p)
		nre, err1 := regexp.Compile(pu, flags)
		ore, err2 := old.Compile(pu, flags)
		if (err1 == nil) != (err2 == nil) {
			t.Errorf("/%s/%s: compile mismatch %v vs %v", p, flags, err1, err2)
			bad++
			continue
		}
		if err1 != nil {
			continue
		}
		for _, in := range inputs {
			u := toU16(in)
			for start := 0; start <= len(u); start += 1 + rnd.Intn(3) {
				want := ore.Match(u, start, false, nil)
				got := m.Exec(nre, in, nil, start, false, nil)
				got2 := nre.Match(u, start, false, nil)
				if fmt.Sprint(got) != fmt.Sprint(want) || fmt.Sprint(got2) != fmt.Sprint(want) {
					t.Errorf("/%s/%s on %q start %d: got %v / %v want %v", p, flags, in, start, got, got2, want)
					bad++
				}
			}
		}
	}
}
