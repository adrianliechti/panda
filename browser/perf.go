package browser

import (
	"mime"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/dop251/goja"
)

// Resource Timing: the requests a document makes (scripts, fetch, XHR,
// beacons) are recorded from the page's network events and handed to
// perf.js, which turns them into PerformanceResourceTiming entries.

type resourceTimingRec struct {
	name, initiator string
	start, resp     time.Time
	end             time.Time
	status          int
	headers         http.Header
	finalURL        string
	size            int
	failed          bool
}

func resourceInitiator(typ string) string {
	switch typ {
	case "Script":
		return "script"
	case "Fetch":
		return "fetch"
	case "XHR":
		return "xmlhttprequest"
	case "Ping":
		return "beacon"
	case "Stylesheet":
		return "link"
	case "Image":
		return "img"
	}
	return ""
}

// minimizedMIME implements "minimize a supported MIME type" (MIME Sniffing).
func minimizedMIME(ct string) string {
	if ct == "" {
		return ""
	}
	essence, _, err := mime.ParseMediaType(ct)
	if err != nil {
		essence = strings.ToLower(strings.TrimSpace(strings.SplitN(ct, ";", 2)[0]))
	}
	switch essence {
	case "application/ecmascript", "application/javascript", "application/x-ecmascript", "application/x-javascript",
		"text/ecmascript", "text/javascript", "text/javascript1.0", "text/javascript1.1", "text/javascript1.2",
		"text/javascript1.3", "text/javascript1.4", "text/javascript1.5", "text/jscript", "text/livescript",
		"text/x-ecmascript", "text/x-javascript":
		return "text/javascript"
	case "application/json", "text/json":
		return "application/json"
	case "image/svg+xml":
		return essence
	case "text/xml", "application/xml":
		return "application/xml"
	}
	if strings.HasSuffix(essence, "+json") {
		return "application/json"
	}
	if strings.HasSuffix(essence, "+xml") {
		return "application/xml"
	}
	return essence
}

func timingAllowed(page *url.URL, final string, h http.Header) bool {
	u, err := url.Parse(final)
	if err != nil {
		return false
	}
	origin := urlOrigin(page)
	if urlOrigin(u) == origin {
		return true
	}
	for _, v := range h.Values("Timing-Allow-Origin") {
		for _, item := range strings.Split(v, ",") {
			item = strings.TrimSpace(item)
			if item == "*" || item == origin {
				return true
			}
		}
	}
	return false
}

// installPerfNatives provides N.takeResourceTimings(), and calls
// N.resourceTimingsReady() (set by perf.js) from a task when new entries
// are available.
func (c *Context) installPerfNatives(n *goja.Object) {
	vm := c.vm
	p := c.page
	loader := c.loaderID
	var mu sync.Mutex
	inflight := map[string]*resourceTimingRec{}
	var done []*resourceTimingRec
	unsub := p.Subscribe(func(ev Event) {
		switch e := ev.(type) {
		case RequestEvent:
			in := resourceInitiator(e.Type)
			if e.LoaderID != loader {
				// A nested frame's document fetch (perf_nav.go).
				if o, ok := frameLoadOwners.Load(e.LoaderID); ok && o == c && e.Type == "Document" {
					in = "iframe"
				} else {
					return
				}
			}
			if in == "" {
				return
			}
			mu.Lock()
			inflight[e.ID] = &resourceTimingRec{name: e.URL, initiator: in, start: e.Time}
			mu.Unlock()
		case ResponseEvent:
			mu.Lock()
			if r := inflight[e.ID]; r != nil {
				r.resp, r.status, r.headers, r.finalURL = e.Time, e.Status, e.Headers, e.URL
			}
			mu.Unlock()
		case RequestFinishedEvent:
			mu.Lock()
			r := inflight[e.ID]
			if r != nil {
				delete(inflight, e.ID)
				r.end, r.size, r.failed = e.Time, e.Size, e.Err != nil
				done = append(done, r)
			}
			mu.Unlock()
			if r != nil {
				p.post(func() {
					if c.disposed {
						return
					}
					if fn, ok := goja.AssertFunction(c.native.Get("resourceTimingsReady")); ok {
						if _, err := fn(goja.Undefined()); err != nil {
							c.reportException(err)
						}
					}
				})
			}
		}
	})
	c.onDispose = append(c.onDispose, unsub)

	rel := func(t time.Time) float64 {
		if t.IsZero() {
			return 0
		}
		d := float64(t.Sub(c.timeOrigin).Microseconds()) / 1000
		if d < 0 {
			return 0
		}
		return d
	}
	_ = n.Set("takeResourceTimings", func(goja.FunctionCall) goja.Value {
		mu.Lock()
		list := done
		done = nil
		mu.Unlock()
		out := make([]any, 0, len(list))
		for _, r := range list {
			o := vm.NewObject()
			_ = o.Set("name", r.name)
			_ = o.Set("initiatorType", r.initiator)
			_ = o.Set("startTime", rel(r.start))
			_ = o.Set("responseEnd", rel(r.end))
			if r.failed || r.resp.IsZero() {
				_ = o.Set("failed", true)
				out = append(out, o)
				continue
			}
			_ = o.Set("responseStart", rel(r.resp))
			_ = o.Set("redirected", r.finalURL != "" && r.finalURL != r.name)
			_ = o.Set("allowed", timingAllowed(c.url, r.finalURL, r.headers))
			_ = o.Set("status", r.status)
			_ = o.Set("contentType", minimizedMIME(r.headers.Get("Content-Type")))
			_ = o.Set("contentEncoding", strings.ToLower(r.headers.Get("Content-Encoding")))
			hdr := len("HTTP/1.1 200 OK\r\n\r\n")
			for k, vs := range r.headers {
				for _, v := range vs {
					hdr += len(k) + len(v) + 4
				}
			}
			_ = o.Set("headerSize", hdr)
			_ = o.Set("bodySize", r.size)
			_ = o.Set("secure", strings.HasPrefix(r.name, "https:"))
			out = append(out, o)
		}
		return vm.NewArray(out...)
	})
	_ = n.Set("documentContentType", func(goja.FunctionCall) goja.Value { return vm.ToValue(c.mimeType) })
}
