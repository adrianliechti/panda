package mcp

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adrianliechti/scout/agent"
	"github.com/adrianliechti/scout/browser"
)

const loginPage = `<!doctype html><html><head><title>Sign in</title></head><body>
<h1>Sign in</h1>
<p>Welcome back. <a href="/help">Need help?</a></p>
<form action="/done" method="get">
  <label>Email <input name="email" type="email" required></label>
  <label for="pw">Password</label><input id="pw" name="pw" type="password">
  <select name="plan"><option value="f">Free</option><option value="p">Pro</option></select>
  <label><input type="checkbox" name="remember"> Remember me</label>
  <button type="submit">Continue</button>
</form>
<button id="more" onclick="document.body.insertAdjacentHTML('beforeend', '<p>Loaded more</p><button>New one</button>')">More</button>
<button onclick="alert('hi there')">Alert</button>
<div hidden><button>Invisible</button></div>
<table><tr><th>Plan</th><th>Price</th></tr><tr><td>Free</td><td>0</td></tr><tr><td>Pro</td><td>9</td></tr></table>
</body></html>`

func site() *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, loginPage)
	})
	mux.HandleFunc("/done", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		q := r.URL.Query()
		fmt.Fprintf(w, "<!doctype html><title>Done</title><p>email=%s pw=%d plan=%s remember=%s</p>",
			q.Get("email"), len(q.Get("pw")), q.Get("plan"), q.Get("remember"))
	})
	return httptest.NewServer(mux)
}

type harness struct {
	t  *testing.T
	cs *sdk.ClientSession
}

func (h *harness) call(name string, args map[string]any) (string, bool) {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res, err := h.cs.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		h.t.Fatalf("%s: protocol error: %v", name, err)
	}
	var sb strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*sdk.TextContent); ok {
			sb.WriteString(tc.Text)
		}
	}
	return sb.String(), res.IsError
}

func (h *harness) ok(name string, args map[string]any) string {
	h.t.Helper()
	out, isErr := h.call(name, args)
	if isErr {
		h.t.Fatalf("%s(%v) failed: %s", name, args, out)
	}
	return out
}

// idOf finds the [id] of the first state line matching re.
func idOf(t *testing.T, state, re string) int {
	t.Helper()
	m := regexp.MustCompile(`\*?\[(\d+)\] ` + re).FindStringSubmatch(state)
	if m == nil {
		t.Fatalf("no element matching %q in state:\n%s", re, state)
	}
	var id int
	fmt.Sscan(m[1], &id)
	return id
}

func TestMCPBrowsing(t *testing.T) {
	srv := site()
	defer srv.Close()
	b := browser.New(browser.Options{})
	defer b.Close()
	sess := agent.New(b, agent.Options{})
	defer sess.Close()
	server := New(sess, Options{})

	ctx := context.Background()
	st, ct := sdk.NewInMemoryTransports()
	ss, err := server.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := sdk.NewClient(&sdk.Implementation{Name: "test"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	h := &harness{t: t, cs: cs}

	tools, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) < 10 {
		t.Fatalf("only %d tools", len(tools.Tools))
	}

	out := h.ok("browser_navigate", map[string]any{"url": srv.URL + "/"})
	t.Logf("navigate:\n%s", out)
	for _, want := range []string{"[state] Sign in", "# Sign in", `textbox "Email"`, `textbox "Password"`, `combobox`, `options: Free | Pro`,
		`checkbox "Remember me" unchecked`, `button "Continue"`, `link "Need help?"`, "Welcome back."} {
		if !strings.Contains(out, want) {
			t.Errorf("state lacks %q", want)
		}
	}
	if strings.Contains(out, "Invisible") {
		t.Errorf("state shows hidden button")
	}

	email := idOf(t, out, `textbox "Email"`)
	r := h.ok("browser_type", map[string]any{"id": email, "text": "ada@example.com"})
	if !strings.Contains(r, "page changed") {
		t.Errorf("type result: %s", r)
	}
	if !strings.Contains(r, `= "ada@example.com"`) {
		t.Errorf("state after typing lacks the value: %s", r)
	}
	pw := idOf(t, out, `textbox "Password"`)
	r = h.ok("browser_type", map[string]any{"id": pw, "text": "secret"})
	if strings.Contains(r, "secret") || !strings.Contains(r, "<6 characters, hidden>") {
		t.Errorf("password leaked or not masked: %s", r)
	}
	r = h.ok("browser_select", map[string]any{"id": idOf(t, out, "combobox"), "option": "pro"})
	if !strings.Contains(r, `= "Pro"`) {
		t.Errorf("select: %s", r)
	}
	if msg, isErr := h.call("browser_select", map[string]any{"id": idOf(t, out, "combobox"), "option": "Gold"}); !isErr || !strings.Contains(msg, "Free | Pro") {
		t.Errorf("bad option should list options: %v %s", isErr, msg)
	}
	r = h.ok("browser_click", map[string]any{"id": idOf(t, out, `checkbox "Remember me"`)})
	if !strings.Contains(r, `checkbox "Remember me" checked`) {
		t.Errorf("checkbox: %s", r)
	}

	// Dynamic content: new elements are marked with *.
	r = h.ok("browser_click", map[string]any{"id": idOf(t, out, `button "More"`)})
	if !strings.Contains(r, "page changed") || !regexp.MustCompile(`\*\[\d+\] button "New one"`).MatchString(r) {
		t.Errorf("more: %s", r)
	}

	// Dialogs are reported.
	r = h.ok("browser_click", map[string]any{"id": idOf(t, out, `button "Alert"`)})
	if !strings.Contains(r, `[dialog alert] "hi there" (accepted)`) {
		t.Errorf("alert: %s", r)
	}

	// Reading tools.
	md := h.ok("browser_markdown", map[string]any{"links": true})
	for _, want := range []string{"# Sign in", "[Need help?](" + srv.URL + "/help)", "| Plan | Price |", "| Pro | 9 |"} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown lacks %q:\n%s", want, md)
		}
	}
	if s := h.ok("browser_search", map[string]any{"pattern": "welcome"}); !strings.Contains(s, "«Welcome»") {
		t.Errorf("search: %s", s)
	}
	f := h.ok("browser_find", map[string]any{"selector": "button[type=submit]"})
	if !strings.Contains(f, "1 elements match") {
		t.Errorf("find: %s", f)
	}
	if v := h.ok("browser_eval", map[string]any{"expression": "document.querySelectorAll('button').length"}); !strings.HasPrefix(v, "5") {
		t.Errorf("eval: %s", v)
	}
	if v := h.ok("browser_eval", map[string]any{"expression": "new Promise(r => setTimeout(() => r({a: 1}), 20))"}); !strings.Contains(v, `"a": 1`) {
		t.Errorf("eval promise: %s", v)
	}

	// Submitting navigates; old ids become stale.
	r = h.ok("browser_click", map[string]any{"id": idOf(t, out, `button "Continue"`)})
	if !strings.Contains(r, "navigated to "+srv.URL+"/done") || !strings.Contains(r, "email=ada@example.com pw=6 plan=p remember=on") {
		t.Errorf("submit: %s", r)
	}
	if msg, isErr := h.call("browser_click", map[string]any{"id": email}); !isErr || !strings.Contains(msg, "stale") {
		t.Errorf("stale id: %v %s", isErr, msg)
	}
	r = h.ok("browser_back", nil)
	if !strings.Contains(r, "navigated to "+srv.URL+"/") {
		t.Errorf("back: %s", r)
	}
	shot, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: "browser_screenshot", Arguments: map[string]any{}})
	if err != nil || shot.IsError || len(shot.Content) != 1 {
		t.Fatalf("screenshot: %v %+v", err, shot)
	}
	if img, ok := shot.Content[0].(*sdk.ImageContent); !ok || img.MIMEType != "image/png" || !bytes.HasPrefix(img.Data, []byte("\x89PNG")) {
		t.Errorf("screenshot content: %T", shot.Content[0])
	}
	if tabs := h.ok("browser_tabs", nil); !strings.Contains(tabs, srv.URL) {
		t.Errorf("tabs: %s", tabs)
	}
}

func TestDomainPolicy(t *testing.T) {
	b := browser.New(browser.Options{})
	defer b.Close()
	sess := agent.New(b, agent.Options{AllowedDomains: []string{"example.com"}})
	defer sess.Close()
	if _, err := sess.Navigate(context.Background(), "https://evil.test/", false); err == nil || !strings.Contains(err.Error(), "not in the allowed domains") {
		t.Fatalf("expected domain error, got %v", err)
	}
}

func TestHTTPSessionsAreIsolated(t *testing.T) {
	// Cleanups run last-in first-out: clients close before the servers.
	srv := site()
	t.Cleanup(srv.Close)
	b := browser.New(browser.Options{})
	t.Cleanup(b.Close)
	hs := httptest.NewServer(Handler(b, agent.Options{}, Options{}))
	t.Cleanup(hs.Close)

	connect := func() *harness {
		cs, err := sdk.NewClient(&sdk.Implementation{Name: "test"}, nil).
			Connect(context.Background(), &sdk.StreamableClientTransport{Endpoint: hs.URL}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cs.Close() })
		return &harness{t: t, cs: cs}
	}
	a, c := connect(), connect()
	a.ok("browser_navigate", map[string]any{"url": srv.URL + "/"})
	if tabs := c.ok("browser_tabs", nil); !strings.Contains(tabs, "no tabs") {
		t.Fatalf("second session sees the first one's tabs: %s", tabs)
	}
	if tabs := a.ok("browser_tabs", nil); !strings.Contains(tabs, srv.URL) {
		t.Fatalf("first session lost its tab: %s", tabs)
	}

	// A web page must not be able to drive the server.
	req, _ := http.NewRequest("POST", hs.URL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin request got %d, want 403", resp.StatusCode)
	}
}

// TestAgentInputTrusted checks that the agent's typing, picking and
// scrolling fire the trusted events a user's would and call none of the
// page's script.
func TestAgentInputTrusted(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<!doctype html><title>Form</title>
<label>Day <input id="d" type="date"></label>
<label>Size <select id="s"><option>Small</option><option>Medium</option></select></label>
<div id="e" contenteditable aria-label="Note">old</div>
<div style="height:3000px">tall</div>
<script>
window.log = [];
for (const t of ['beforeinput', 'input', 'change', 'wheel'])
	addEventListener(t, e => log.push(t + ':' + e.isTrusted + ':' + (e.target.id || e.target.localName)), true);
window.seen = [];
const hook = (o, k) => {
	const d = Object.getOwnPropertyDescriptor(o, k);
	if (d.get) Object.defineProperty(o, k, {...d, get() { seen.push(k); return d.get.call(this); }});
	else Object.defineProperty(o, k, {...d, value: function (...a) { seen.push(k); return d.value.apply(this, a); }});
};
hook(EventTarget.prototype, 'dispatchEvent');
hook(HTMLElement.prototype, 'focus');
hook(HTMLSelectElement.prototype, 'options');
hook(HTMLOptionElement.prototype, 'selected');
hook(Node.prototype, 'textContent');
hook(Element.prototype, 'scrollBy');
hook(Element.prototype, 'clientHeight');
hook(window, 'scrollBy');
hook(window, 'innerHeight');
hook(Document.prototype, 'activeElement');
</script>`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	b := browser.New(browser.Options{})
	defer b.Close()
	s := agent.New(b, agent.Options{})
	defer s.Close()
	ctx := context.Background()
	if _, err := s.Navigate(ctx, srv.URL+"/", false); err != nil {
		t.Fatal(err)
	}
	state, err := s.State(ctx, agent.StateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Type(ctx, idOf(t, state, `\S+ "Day"`), "2024-05-06", false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Select(ctx, idOf(t, state, `combobox "Size"`), "medium"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Type(ctx, idOf(t, state, `\S+ "Note"`), "new", false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Scroll(ctx, 0, true, 1); err != nil {
		t.Fatal(err)
	}
	out, _, err := s.Eval(ctx, `[document.getElementById('d').value, document.getElementById('s').value, document.getElementById('e').innerHTML, scrollY > 0, log.join(' '), seen.join(' ')]`, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Log(out)
	for _, want := range []string{`"2024-05-06"`, `"Medium"`, `"new"`, `true`,
		`"input:true:d change:true:d input:true:s change:true:s beforeinput:true:e input:true:e beforeinput:true:e input:true:e wheel:true:`, `""`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in %s", want, out)
		}
	}
}
