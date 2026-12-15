package regexp_test

import (
	"testing"

	"panda/js/regexp"
)

func BenchmarkMatchEmail(b *testing.B) {
	re, _ := regexp.Compile(toU16(`(\w+)@(\w+)\.com`), "")
	m := &regexp.Machine{}
	s := "mail me: someone@example.com now"
	for i := 0; i < b.N; i++ {
		if m.Exec(re, s, nil, 0, false, nil) == nil {
			b.Fatal("no match")
		}
	}
}

func BenchmarkMatchURL(b *testing.B) {
	re, _ := regexp.Compile(toU16(`^([a-z][a-z0-9+.-]*):\/\/([^\/?#:]+)(?::(\d+))?(\/[^?#]*)?(?:\?([^#]*))?(?:#(.*))?$`), "i")
	m := &regexp.Machine{}
	s := "https://example.com/path/to/page?x=1&y=2#frag"
	for i := 0; i < b.N; i++ {
		if m.Exec(re, s, nil, 0, false, nil) == nil {
			b.Fatal("no match")
		}
	}
}
