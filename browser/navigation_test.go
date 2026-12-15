package browser

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func TestCanRewriteURL(t *testing.T) {
	cases := []struct {
		doc, target string
		want        bool
	}{
		{"http://a.test/x", "http://a.test/y?q#f", true},
		{"http://a.test/x", "http://a.test:80/y", true},
		{"http://a.test/x", "https://a.test/x", false},
		{"http://a.test/x", "http://b.test/x", false},
		{"http://a.test/x", "http://u@a.test/x", false},
		{"http://a.test:8080/x", "http://a.test/x", false},
		{"file:///a/b", "file:///a/b?q#f", true},
		{"file:///a/b", "file:///a/c", false},
		{"about:blank", "about:blank#x", true},
		{"about:blank", "about:srcdoc", false},
		{"blob:http://a.test/1", "blob:http://a.test/2", false},
	}
	for _, tc := range cases {
		d, _ := url.Parse(tc.doc)
		g, _ := url.Parse(tc.target)
		if got := canRewriteURL(d, g); got != tc.want {
			t.Errorf("canRewriteURL(%s, %s) = %v, want %v", tc.doc, tc.target, got, tc.want)
		}
	}
}

func TestPercentDecode(t *testing.T) {
	for in, want := range map[string]string{
		"a%20b": "a b", "%41%4a%4A": "AJJ", "100%": "100%", "%zz%2": "%zz%2", "x%2": "x%2", "plain": "plain",
	} {
		if got := percentDecode(in); got != want {
			t.Errorf("percentDecode(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSessionHistoryPushReplace(t *testing.T) {
	u, _ := url.Parse("http://a.test/")
	h := &sessionHistory{idx: -1}
	a, b, c := newHistoryEntry(u, nil), newHistoryEntry(u, nil), newHistoryEntry(u, nil)
	h.push(a)
	h.push(b)
	h.idx = 0
	if dropped := h.push(c); len(dropped) != 1 || dropped[0] != b {
		t.Fatalf("push dropped %v, want the forward entry", dropped)
	}
	if len(h.entries) != 2 || h.current() != c {
		t.Fatalf("entries %d, current %v", len(h.entries), h.current())
	}
	d := newHistoryEntry(u, nil)
	if old := h.replace(d); old != c || d.key != c.key || d.id == c.id {
		t.Fatalf("replace must keep the key and mint a new id")
	}
	for i := 0; i < maxHistoryEntries+5; i++ {
		h.push(newHistoryEntry(u, nil))
	}
	if len(h.entries) != maxHistoryEntries || h.idx != maxHistoryEntries-1 {
		t.Fatalf("history not capped: %d entries, idx %d", len(h.entries), h.idx)
	}
}

func TestHistoryAndNavigationAPI(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(`<!DOCTYPE html><body><div style="height:2000px"></div><script>
window.log = [];
addEventListener('popstate', (e) => log.push('pop:' + JSON.stringify(e.state)));
navigation.addEventListener('navigate', (e) => {
  log.push('nav:' + e.navigationType + ':' + new URL(e.destination.url).pathname);
  if (e.canIntercept && e.destination.url.endsWith('/spa')) e.intercept({ handler: () => Promise.resolve() });
});
addEventListener('scroll', () => log.push('scroll:' + scrollY));
</script></body>`))
	}))
	defer srv.Close()
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, srv.URL+"/start"); err != nil {
		t.Fatal(err)
	}
	steps := map[string]string{
		`history.pushState({n: 1}, '', '/one'); history.pushState({n: 2}, '', '/two'); [history.length, location.pathname, navigation.entries().length, navigation.currentEntry.index].join()`: "3,/two,3,2",
		`history.back(); [location.pathname, JSON.stringify(history.state), navigation.canGoForward].join()`:                                                                                   `/one,{"n":1},true`,
		`navigation.navigate('/spa'); [location.pathname, navigation.canGoForward, history.length].join()`:                                                                                     "/spa,false,3",
		`navigation.updateCurrentEntry({state: 7}); navigation.currentEntry.getState()`:                                                                                                        "7",
		`(() => { try { history.pushState(null, '', 'https://other.test/'); } catch (e) { return e.name } })()`:                                                                                "SecurityError",
		`location.hash = 'frag'; location.href.endsWith('/spa#frag') + ':' + navigation.currentEntry.getState()`:                                                                               "true:7",
		`scrollTo(0, 40); scrollBy({top: 2}); [scrollY, pageYOffset].join()`:                                                                                                                   "42,42",
		`log.join(' ')`: `nav:push:/one nav:push:/two nav:traverse:/one pop:{"n":1} nav:push:/spa nav:push:/spa pop:null`,
	}
	order := []string{
		`history.pushState({n: 1}, '', '/one'); history.pushState({n: 2}, '', '/two'); [history.length, location.pathname, navigation.entries().length, navigation.currentEntry.index].join()`,
		`history.back(); [location.pathname, JSON.stringify(history.state), navigation.canGoForward].join()`,
		`navigation.navigate('/spa'); [location.pathname, navigation.canGoForward, history.length].join()`,
		`navigation.updateCurrentEntry({state: 7}); navigation.currentEntry.getState()`,
		`(() => { try { history.pushState(null, '', 'https://other.test/'); } catch (e) { return e.name } })()`,
		`location.hash = 'frag'; location.href.endsWith('/spa#frag') + ':' + navigation.currentEntry.getState()`,
		`scrollTo(0, 40); scrollBy({top: 2}); [scrollY, pageYOffset].join()`,
		`log.join(' ')`,
	}
	for _, src := range order {
		if got, want := eval(t, p, src), steps[src]; got != want {
			t.Errorf("%s\n  = %q\n want %q", src, got, want)
		}
	}
	// scroll events are coalesced into one per frame
	time.Sleep(100 * time.Millisecond)
	if got := eval(t, p, `log.filter((l) => l.startsWith('scroll')).join()`); got != "scroll:42" {
		t.Errorf("scroll events = %q, want one scroll:42", got)
	}
}
