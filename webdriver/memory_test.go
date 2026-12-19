package webdriver

import (
	"net/http/httptest"
	"testing"

	"github.com/adrianliechti/scout/browser"
)

// TestSessionForgetsDiscardedDocuments checks that a session does not
// hold on to the documents a page navigated away from: frames destroyed
// with them leave its browsing context ids, and element references to
// them keep only what reports a stale element.
func TestSessionForgetsDiscardedDocuments(t *testing.T) {
	s := site(t)
	srv := NewServer(Options{Browser: browser.Options{ViewportWidth: 1280, ViewportHeight: 800}})
	hs := httptest.NewServer(srv)
	t.Cleanup(func() { hs.Close(); srv.Close() })
	d := &wd{t: t, base: hs.URL}
	caps := d.start(map[string]any{"webSocketUrl": true})
	c := dialBiDi(t, str(caps["webSocketUrl"]))
	c.call("session.subscribe", map[string]any{"events": []string{"browsingContext"}})
	handle := d.ok("GET", d.s("/window"), nil).(string)
	ss := srv.session(d.sid)

	var first string
	for i := 0; i < 10; i++ {
		c.call("browsingContext.navigate", map[string]any{"context": handle, "url": s.URL + "/", "wait": "complete"})
		id := d.find("css selector", "#h")
		if i == 0 {
			first = id
		}
	}
	ss.mu.Lock()
	frames, docs, live := len(ss.frameIDs), len(ss.elemDocs), 0
	for _, r := range ss.elems {
		if !r.gone {
			live++
		}
	}
	ss.mu.Unlock()
	// the page and its iframe; the current document
	if frames != 2 {
		t.Errorf("frame ids: %d, want 2", frames)
	}
	if docs != 1 || live != 1 {
		t.Errorf("element references to %d documents, %d live, want 1 and 1", docs, live)
	}
	d.fail("GET", d.s("/element/"+first+"/text"), nil, "stale element reference")
}
