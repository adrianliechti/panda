package devtools

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/adrianliechti/scout/browser"
)

// netRequest is a network request of the page.
type netRequest struct {
	ID     string `json:"id"`
	URL    string `json:"url"`
	Method string `json:"method"`
	// Type is the resource type: Document, Stylesheet, Script, Image,
	// Fetch, XHR, Ping or Other.
	Type            string      `json:"type"`
	Status          int         `json:"status,omitzero"`
	StatusText      string      `json:"statusText,omitzero"`
	MimeType        string      `json:"mimeType,omitzero"`
	RequestHeaders  [][2]string `json:"requestHeaders"`
	ResponseHeaders [][2]string `json:"responseHeaders,omitzero"`
	PostData        string      `json:"postData,omitzero"`
	// times in ms since the Unix epoch: sent, the response's headers
	// received, finished (0 not yet)
	Start    float64 `json:"start"`
	Response float64 `json:"response,omitzero"`
	End      float64 `json:"end,omitzero"`
	Size     int     `json:"size"`
	Error    string  `json:"error,omitzero"`
	Finished bool    `json:"finished"`
	HasBody  bool    `json:"hasBody"`

	body []byte
}

func (q *netRequest) snapshot() *netRequest {
	c := *q
	c.body = nil
	return &c
}

func headerList(h http.Header) [][2]string {
	out := make([][2]string, 0, len(h))
	for k, vs := range h {
		for _, v := range vs {
			out = append(out, [2]string{k, v})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i][0]) < strings.ToLower(out[j][0]) })
	return out
}

func (in *Inspector) requestEvent(e browser.RequestEvent) {
	q := &netRequest{
		ID: e.ID, URL: e.URL, Method: e.Method, Type: e.Type,
		RequestHeaders: headerList(e.Headers), PostData: truncate(e.PostData, 1<<20), Start: ms(e.Time),
	}
	if q.Type == "" {
		q.Type = "Other"
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	in.reqs = append(in.reqs, q)
	in.reqByID[q.ID] = q
	if over := len(in.reqs) - in.opts.MaxRequests; over > 0 {
		for _, old := range in.reqs[:over] {
			delete(in.reqByID, old.ID)
			in.bodyBytes -= len(old.body)
		}
		in.reqs = append(in.reqs[:0:0], in.reqs[over:]...)
	}
	in.emitLocked("Network.updated", q.snapshot())
}

func (in *Inspector) responseEvent(e browser.ResponseEvent) {
	in.mu.Lock()
	defer in.mu.Unlock()
	q := in.reqByID[e.ID]
	if q == nil {
		return
	}
	q.Status, q.StatusText, q.MimeType = e.Status, e.StatusText, e.MimeType
	q.ResponseHeaders = headerList(e.Headers)
	q.Response = ms(e.Time)
	if e.URL != "" {
		q.URL = e.URL
	}
	in.emitLocked("Network.updated", q.snapshot())
}

func (in *Inspector) requestFinished(e browser.RequestFinishedEvent) {
	in.mu.Lock()
	defer in.mu.Unlock()
	q := in.reqByID[e.ID]
	if q == nil {
		return
	}
	q.Finished, q.End, q.Size = true, ms(e.Time), e.Size
	if e.Err != nil {
		q.Error = e.Err.Error()
	}
	if e.Body != nil && len(e.Body) <= in.opts.MaxBodyBytes {
		q.body = e.Body
		q.HasBody = true
		in.bodyBytes += len(e.Body)
		// the oldest bodies go first
		for _, old := range in.reqs {
			if in.bodyBytes <= in.opts.MaxBodyBytes {
				break
			}
			if old.body != nil && old != q {
				in.bodyBytes -= len(old.body)
				old.body, old.HasBody = nil, false
			}
		}
	}
	in.emitLocked("Network.updated", q.snapshot())
	// what a browser's console says of failed requests
	switch {
	case e.Err != nil && !strings.Contains(e.Err.Error(), "context canceled"):
		in.addMessageLocked(&consoleMessage{Source: "network", Level: "error", Type: "log", URL: q.URL,
			Text: fmt.Sprintf("Failed to load resource: %v", e.Err)})
	case q.Status >= 400:
		in.addMessageLocked(&consoleMessage{Source: "network", Level: "error", Type: "log", URL: q.URL,
			Text: fmt.Sprintf("Failed to load resource: the server responded with a status of %d (%s)", q.Status, q.StatusText)})
	}
}

func init() {
	methods["Network.clear"] = func(f *Frontend, r *request) (any, error) {
		in := f.in
		in.mu.Lock()
		in.reqs = nil
		in.reqByID = map[string]*netRequest{}
		in.bodyBytes = 0
		in.mu.Unlock()
		return nil, nil
	}
	methods["Network.setPreserveLog"] = func(f *Frontend, r *request) (any, error) {
		p, err := decode[struct{ Enabled bool }](r)
		if err != nil {
			return nil, err
		}
		f.in.mu.Lock()
		f.in.preserveNetwork = p.Enabled
		f.in.mu.Unlock()
		return nil, nil
	}
	// Network.getBody returns a response's body: as text when it is UTF-8,
	// else in base64.
	methods["Network.getBody"] = func(f *Frontend, r *request) (any, error) {
		p, err := decode[struct{ ID string }](r)
		if err != nil {
			return nil, err
		}
		in := f.in
		in.mu.Lock()
		q := in.reqByID[p.ID]
		var body []byte
		mime := ""
		if q != nil {
			body, mime = q.body, q.MimeType
		}
		in.mu.Unlock()
		if q == nil {
			return nil, errors.New("no such request")
		}
		if body == nil {
			return nil, errors.New("the response's body is not available")
		}
		return bodyResult(body, mime), nil
	}
}

// bodyResult is content for the frontend: text when it is UTF-8 and not an
// image, else base64.
func bodyResult(b []byte, mime string) map[string]any {
	if utf8.Valid(b) && !strings.HasPrefix(mime, "image/") {
		return map[string]any{"text": string(b), "mimeType": mime, "size": len(b)}
	}
	return map[string]any{"base64": base64.StdEncoding.EncodeToString(b), "mimeType": mime, "size": len(b)}
}
