package browser

import (
	"context"
	"testing"
	"time"
)

// A worker's global has none of the window's [LegacyUnforgeable] members
// (testharness.js tells a worker from a window by 'document' in self).
func TestWorkerGlobalHasNoWindowMembers(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!doctype html><script>
		window.result = '';
		const src = "postMessage(['window', 'document', 'top'].map(k => k + ':' + (k in self)).join(' ') + ' ' + Object.prototype.toString.call(location))";
		const w = new Worker(URL.createObjectURL(new Blob([src], {type: 'text/javascript'})));
		w.onmessage = e => { window.result = e.data; };
		w.onerror = e => { window.result = 'error: ' + e.message; };
	</script>`); err != nil {
		t.Fatal(err)
	}
	want := "window:false document:false top:false [object WorkerLocation]"
	var got string
	for i := 0; i < 100; i++ {
		got = evalIn(t, p, "", "window.result")
		if got != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got != want {
		t.Errorf("worker globals = %q, want %q", got, want)
	}
}
