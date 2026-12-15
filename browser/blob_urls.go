package browser

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/dop251/goja"
)

// Blob URL store (File API "blob URL store"): URL.createObjectURL registers
// a Blob's bytes with the Browser so that navigations and subresource loads
// of blob: URLs (frames, scripts...) can be served from Go.

type blobEntry struct {
	data []byte
	typ  string
}

func (c *Context) installBlobURLNatives(n *goja.Object) {
	_ = n.Set("blobURLRegister", func(call goja.FunctionCall) goja.Value {
		data := append([]byte(nil), bytesOf(call.Argument(1))...)
		c.page.b.blobs.Store(argString(call, 0), blobEntry{data: data, typ: argString(call, 2)})
		return goja.Undefined()
	})
	_ = n.Set("blobURLLookup", func(call goja.FunctionCall) goja.Value {
		id := argString(call, 0)
		u, err := url.Parse(id)
		if err != nil || urlOrigin(u) != c.origin() {
			return goja.Null() // only same-origin documents can fetch a blob URL
		}
		v, ok := c.page.b.blobs.Load(id)
		if !ok {
			return goja.Null()
		}
		e := v.(blobEntry)
		o := c.vm.NewObject()
		_ = o.Set("bytes", c.vm.NewArrayBuffer(append([]byte(nil), e.data...)))
		_ = o.Set("type", e.typ)
		return o
	})
	_ = n.Set("blobURLRevoke", func(call goja.FunctionCall) goja.Value {
		c.page.b.blobs.Delete(argString(call, 0))
		return goja.Undefined()
	})
}

// fetchBlobURL serves a blob: URL from the store.
func (p *Page) fetchBlobURL(u *url.URL) (*resourceResponse, error) {
	key := u.String()
	if i := strings.IndexByte(key, '#'); i >= 0 {
		key = key[:i]
	}
	v, ok := p.b.blobs.Load(key)
	if !ok {
		return nil, errBlobNotFound
	}
	e := v.(blobEntry)
	h := http.Header{}
	if e.typ != "" {
		h.Set("Content-Type", e.typ)
	}
	return &resourceResponse{url: u, status: 200, statusText: "OK", headers: h, body: e.data}, nil
}

type blobError struct{}

func (blobError) Error() string { return "blob URL not found" }

var errBlobNotFound error = blobError{}
