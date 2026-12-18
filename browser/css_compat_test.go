package browser

import (
	"context"
	"testing"
	"time"
)

// TestCSSChromeCompat checks parsing details where scout followed neither
// Chrome nor the specs (found with css3test.com).
func TestCSSChromeCompat(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><style id=st></style><div id=d><span id=s></span></div>`); err != nil {
		t.Fatal(err)
	}
	rules := func(text string) string {
		return `st.textContent = ` + "`" + text + "`" + `; st.sheet.cssRules.length + ''`
	}
	scheme := func(v string) string {
		return `d.style.cssText = ''; d.style.colorScheme = '` + v + `'; d.style.colorScheme`
	}
	cases := []struct{ src, want string }{
		// selector(): the sign of An+B was lost when the argument was re-serialized
		{`CSS.supports('selector(:nth-child(3n+1))')`, "true"},
		{`CSS.supports('selector(:nth-last-of-type(-n+1))')`, "true"},
		{`CSS.supports('selector(:nth-child(3n+))')`, "false"},
		// layer names are <ident>s: only the CSS-wide keywords are reserved
		{rules(`@layer default, framework;`), "1"},
		{rules(`@layer a.default { p { color: red } }`), "1"},
		{rules(`@layer theme, base, components, utilities;`), "1"},
		{rules(`@layer inherit;`), "0"},
		// color-scheme: normal | [ light | dark | <custom-ident> ]+ && only?
		{`'colorScheme' in d.style`, "true"},
		{scheme(`light dark`), "light dark"},
		{scheme(`only Light`), "light only"},
		{scheme(`light none`), "light none"},
		{scheme(`normal`), "normal"},
		{scheme(`only`), ""},
		{scheme(`normal light`), ""},
		{scheme(`light only dark`), ""},
		{scheme(`default`), ""},
		{`d.style.colorScheme = 'dark'; getComputedStyle(s).colorScheme`, "dark"},
		{`getComputedStyle(document.body).colorScheme`, "normal"},
	}
	for _, tc := range cases {
		if got := eval(t, p, tc.src); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.src, got, tc.want)
		}
	}
}
