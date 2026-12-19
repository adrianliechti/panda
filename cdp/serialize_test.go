package cdp

import (
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/wire"
)

// Describing values for Runtime.consoleAPICalled and evaluate results runs
// no page script: no getter, Proxy trap or toString, as in Chrome.
func TestRemoteObjectsInvisible(t *testing.T) {
	b := browser.New(browser.Options{})
	defer b.Close()
	hs := httptest.NewServer(NewServer(b, Options{}))
	defer hs.Close()
	resp, err := http.Get(hs.URL + "/json/version")
	if err != nil {
		t.Fatal(err)
	}
	var ver map[string]string
	_ = json.UnmarshalRead(resp.Body, &ver, wire.Decode)
	resp.Body.Close()
	c := dial(t, ver["webSocketDebuggerUrl"])
	defer c.ws.CloseNow()
	tid := c.call("", "Target.createTarget", map[string]any{"url": "about:blank"})["targetId"].(string)
	sid := c.call("", "Target.attachToTarget", map[string]any{"targetId": tid, "flatten": true})["sessionId"].(string)
	c.call(sid, "Runtime.enable", nil)

	c.call(sid, "Runtime.evaluate", map[string]any{"expression": `window.hits = [];
		const hit = k => { hits[hits.length] = k; };
		window.e = new Error('boom');
		Object.defineProperty(e, 'stack', {get() { hit('stack'); return ''; }});
		window.o = {};
		Object.defineProperty(o, 'g', {enumerable: true, get() { hit('getter'); return 1; }});
		o.toString = o.valueOf = o.toJSON = () => { hit('conversion'); return 0; };
		window.p = new Proxy([], {ownKeys() { hit('ownKeys'); return []; }, get() { hit('get'); },
			getPrototypeOf() { hit('getPrototypeOf'); return null; }, has() { hit('has'); return false; }});
		window.re = /x+/g;
		Object.defineProperty(re, 'source', {get() { hit('source'); return ''; }});
		class Thing {}
		Object.defineProperty(Thing.prototype, 'constructor', {get() { hit('constructor'); return Object; }});
		window.th = new Thing();
		window.m = new Map([[1, 2]]);
		Object.defineProperty(m, 'size', {get() { hit('size'); return 9; }});`})
	c.call(sid, "Runtime.evaluate", map[string]any{"expression": "console.log('%d', o, e, o, p, re, th, m, [1, 2])"})
	ev := c.waitEvent("Runtime.consoleAPICalled")
	var desc []string
	for _, a := range ev["args"].([]any) {
		m := a.(map[string]any)
		d, _ := m["description"].(string)
		if s, ok := m["subtype"].(string); ok {
			d = s + ":" + d
		}
		desc = append(desc, d)
	}
	got := strings.Join(desc, " | ")
	// V8 names th's class from the constructor recorded in its map
	// ("Thing"); scout reads the prototype's constructor data property and,
	// finding a getter there, does not call it.
	want := " | Object | error:Error: boom | Object | proxy:Proxy(Array) | regexp:/x+/g | Object | map:Map(1) | array:Array(2)"
	if got != want {
		t.Errorf("descriptions\n got %s\nwant %s", got, want)
	}
	r := c.call(sid, "Runtime.evaluate", map[string]any{"expression": "hits.join()", "returnByValue": true})
	if v := r["result"].(map[string]any)["value"]; v != "" {
		t.Errorf("page code ran while describing values: %v", v)
	}
}
