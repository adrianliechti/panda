package browser

import (
	"math/rand/v2"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The pattern moduleDeps replaced: the scan finds the same specifiers.
var staticImportRe = regexp.MustCompile(`(?m)(?:^|[;}\s])(?:import\s*(?:[\w$*{}\s,]+?\s*from\s*)?|export\s*(?:\*(?:\s*as\s+[\w$]+)?|\{[^}]*\})\s*from\s*)["']([^"'\n]+)["']`)

func TestModuleDeps(t *testing.T) {
	cases := map[string][]string{
		`import "a"; import b from './b.js'`:                     {"a", "./b.js"},
		`import {x as y, z} from "c";export * from 'd'`:          {"c", "d"},
		"export * as ns from \"e\"\nexport {f, g as h} from 'f'": {"e", "f"},
		`x.import("a"); reimport "b"; import("c")`:               nil,
		`}import*as m from"g"`:                                   {"g"},
		`export const a = 1; export default "x"`:                 nil,
		"import a,\n{b}\nfrom\n'h'":                              {"h"},
		`import "unterminated`:                                   nil,
	}
	for src, want := range cases {
		if got := moduleDeps(src); !slices.Equal(got, want) {
			t.Errorf("moduleDeps(%q) = %q, want %q", src, got, want)
		}
	}
	toks := []string{"import", "export", "from", "as", " ", "\n", ";", "}", "{", "*", ",", "a", "b$", `"x"`, `'y'`, `"`, `'`,
		"(", ")", "=", ".", "port", "im", "ex", "fro", "m", "\t"}
	r := rand.New(rand.NewPCG(3, 4))
	for range 200000 {
		var sb strings.Builder
		for range 1 + r.IntN(14) {
			sb.WriteString(toks[r.IntN(len(toks))])
		}
		src := sb.String()
		var want []string
		for _, m := range staticImportRe.FindAllStringSubmatch(src, -1) {
			want = append(want, m[1])
		}
		if got := moduleDeps(src); !slices.Equal(got, want) {
			t.Fatalf("moduleDeps(%q) = %q, the pattern finds %q", src, got, want)
		}
	}
}

func BenchmarkModuleDeps(b *testing.B) {
	var sb strings.Builder
	for i := 0; sb.Len() < 2<<20; i++ {
		sb.WriteString(`function f(a){return a.map(x=>x*2).filter(Boolean)};var s="string with import word";const {a,b}=o;`)
		if i%500 == 0 {
			sb.WriteString(`import {q} from "./chunk.js";`)
		}
	}
	src := sb.String()
	for b.Loop() {
		moduleDeps(src)
	}
}
