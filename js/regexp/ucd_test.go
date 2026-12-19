package regexp_test

import (
	"testing"

	"github.com/adrianliechti/scout/js/regexp"
)

func TestUnicodeProperties(t *testing.T) {
	tests := []struct {
		p, f, in string
		match    bool
	}{
		{`^\p{Extended_Pictographic}$`, "u", "\U0001F600", true},
		{`^\p{ExtPict}$`, "u", "a", false},
		{`^\p{Emoji_Presentation}$`, "u", "⌚", true},
		{`^\p{Emoji}$`, "u", "#", true},
		{`^\p{Script=Grek}$`, "u", "λ", true},
		{`^\p{sc=Latn}$`, "u", "λ", false},
		{`^\p{scx=Hira}$`, "u", "ー", true}, // KATAKANA-HIRAGANA PROLONGED SOUND MARK
		{`^\p{sc=Hira}$`, "u", "ー", false},
		{`^\p{gc=Cn}$`, "u", "΋", true},
		{`^\p{Changes_When_NFKC_Casefolded}$`, "u", "A", true},
		{`^\p{RGI_Emoji}$`, "v", "\U0001F469‍\U0001F4BB", true}, // woman technologist
		{`^\p{RGI_Emoji_Flag_Sequence}$`, "v", "\U0001F1E9\U0001F1EA", true},
		{`^\p{Basic_Emoji}$`, "v", "\U0001F600", true},
	}
	for _, tt := range tests {
		re, err := regexp.Compile(toU16(tt.p), tt.f)
		if err != nil {
			t.Errorf("%s: %v", tt.p, err)
			continue
		}
		if got := re.Match(toU16(tt.in), 0, false, nil) != nil; got != tt.match {
			t.Errorf("/%s/%s on %q = %v, want %v", tt.p, tt.f, tt.in, got, tt.match)
		}
	}
	for _, p := range []string{`\p{Script=Foo}`, `\p{script=Latin}`, `\p{Block=Basic_Latin}`, `\p{lu}`, `\p{ascii}`} {
		if _, err := regexp.Compile(toU16(p), "u"); err == nil {
			t.Errorf("%s: compiled, want SyntaxError", p)
		}
	}
	if _, err := regexp.Compile(toU16(`\p{RGI_Emoji}`), "u"); err == nil {
		t.Errorf("property of strings accepted in u-mode")
	}
}
