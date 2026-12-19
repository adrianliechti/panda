package devtools

import (
	"strings"
	"testing"

	"encoding/json/jsontext"
)

// TestInvalidUTF8 logs a string with a lone surrogate: its message still
// reaches the frontend (with a replacement character).
func TestInvalidUTF8(t *testing.T) {
	srv := testServer(t)
	_, _, in := openPage(t, srv.URL, Options{})
	tf := connect(t, in)
	tf.mustCall("Inspector.enable", nil, nil)
	tf.mustCall("Console.evaluate", map[string]any{"expression": `console.log("lone \ud800 surrogate"); document.title = "t\udc00"; 1`}, nil)
	tf.event("Console.messageAdded", func(p jsontext.Value) bool { return strings.Contains(string(p), "surrogate") })
	var res struct{ Result *remoteObject }
	tf.mustCall("Console.evaluate", map[string]any{"expression": `"x\ud800y"`}, &res)
	if res.Result == nil || !strings.HasPrefix(res.Result.Description, "x") {
		t.Errorf("result %+v", res.Result)
	}
	// in the DOM: a text and an attribute
	tf.mustCall("Console.evaluate", map[string]any{"expression": `const d = document.createElement("div"); d.id = "odd"; d.title = "a\ud800b"; d.textContent = "c\udc00d"; document.body.prepend(d); 1`}, nil)
	var doc struct{ Root domNode }
	tf.mustCall("DOM.getDocument", nil, &doc)
	var found struct{ IDs []int }
	tf.mustCall("DOM.search", map[string]any{"query": "#odd"}, &found)
	if len(found.IDs) != 1 {
		t.Fatalf("search %v", found.IDs)
	}
	var outer struct{ HTML string }
	tf.mustCall("DOM.getOuterHTML", map[string]any{"id": found.IDs[0]}, &outer)
	if !strings.Contains(outer.HTML, "odd") {
		t.Errorf("outer HTML %q", outer.HTML)
	}
}
