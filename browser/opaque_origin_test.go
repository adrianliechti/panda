package browser

import (
	"context"
	"testing"
	"time"
)

// TestOpaqueOriginFrames checks that opaque origins compare by identity:
// a document with an opaque origin (SetContent on a new page, at
// about:blank) is same-origin with the srcdoc and about:blank frames that
// inherit its origin, but not with a data: URL frame, which has its own.
// Chromium agrees.
func TestOpaqueOriginFrames(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<iframe srcdoc="<p>hi</p>"></iframe><iframe></iframe><iframe src="data:text/html,<p>d</p>"></iframe>`); err != nil {
		t.Fatal(err)
	}
	got := eval(t, p, `(() => {
		const r = [location.href, origin];
		for (let i = 0; i < 3; i++) {
			try { r.push(frames[i].innerWidth + ':' + frames[i].document.body.innerHTML + ':' + frames[i].origin) } catch (e) { r.push(e.name) }
		}
		return r.join(' | ');
	})()`)
	if want := "about:blank | null | 300:<p>hi</p>:null | 300::null | SecurityError"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	// the srcdoc frame reaches its parent, and posts to it with "/"
	eval(t, p, `addEventListener('message', e => { window.got = e.data + ':' + e.origin });
		frames[0].eval("parent.postMessage(parent.document.querySelectorAll('iframe').length, '/')")`)
	for i := 0; i < 100 && got != "3:null"; i++ {
		time.Sleep(10 * time.Millisecond)
		got = eval(t, p, `String(window.got)`)
	}
	if got != "3:null" {
		t.Errorf("postMessage from the srcdoc frame: %s", got)
	}
}
