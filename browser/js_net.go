package browser

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/dop251/goja"
	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

// ---------------------------------------------------------------------------
// URL parsing: the WHATWG parser lives in urlparse.go.

// ParseURL parses input against an optional base like the URL constructor.
func ParseURL(input string, base *url.URL) (*url.URL, error) {
	var b *wURL
	if base != nil {
		bu, err := whatwgParse(base.String(), nil)
		if err != nil {
			return nil, err
		}
		b = bu
	}
	u, err := whatwgParse(input, b)
	if err != nil {
		return nil, err
	}
	return u.toNetURL(), nil
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func escapeStrayPercents(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && !(i+2 < len(s) && isHex(s[i+1]) && isHex(s[i+2])) {
			sb.WriteString("%25")
			continue
		}
		sb.WriteByte(s[i])
	}
	return sb.String()
}

func isHex(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F'
}

// ---------------------------------------------------------------------------
// Native helpers for polyfill.js

func (c *Context) installNetwork() {
	vm := c.vm
	n := vm.NewObject()
	c.native = n

	c.installURLNatives(n)
	c.installPerfNatives(n)
	c.installNavTimingNatives(n) // perf_nav.go
	c.installNavNatives(n)
	c.installWebCrypto(n)
	c.installCanvasNatives(n)
	c.installBlobURLNatives(n) // blob_urls.go
	_ = n.Set("documentURL", func(goja.FunctionCall) goja.Value { return vm.ToValue(c.baseURL().String()) })
	_ = n.Set("utf8Encode", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(vm.NewArrayBuffer([]byte(argString(call, 0))))
	})
	_ = n.Set("decode", func(call goja.FunctionCall) goja.Value {
		b := bytesOf(call.Argument(0))
		label := strings.ToLower(argString(call, 1))
		fatal := call.Argument(2).ToBoolean()
		if label == "utf-8" || label == "utf8" || label == "" || label == "undefined" {
			if fatal && !utf8.Valid(b) {
				c.throwType("The encoded data was not valid for encoding utf-8")
			}
			return vm.ToValue(strings.ToValidUTF8(string(b), "�"))
		}
		enc, _ := charset.Lookup(label)
		if enc == nil {
			return vm.ToValue(string(b))
		}
		out, err := io.ReadAll(enc.NewDecoder().Reader(bytes.NewReader(b)))
		if err != nil {
			return vm.ToValue(string(b))
		}
		return vm.ToValue(string(out))
	})
	_ = n.Set("validEncoding", func(call goja.FunctionCall) goja.Value {
		label := strings.ToLower(strings.TrimSpace(argString(call, 0)))
		if label == "utf-8" || label == "utf8" || label == "unicode-1-1-utf-8" {
			return vm.ToValue("utf-8")
		}
		if _, name := charset.Lookup(label); name != "" {
			return vm.ToValue(name)
		}
		return goja.Null()
	})
	_ = n.Set("randomBytes", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(vm.NewArrayBuffer(randomBytes(int(call.Argument(0).ToInteger()))))
	})
	_ = n.Set("digest", func(call goja.FunctionCall) goja.Value {
		alg := strings.ToUpper(strings.ReplaceAll(argString(call, 0), "-", ""))
		data := bytesOf(call.Argument(1))
		var sum []byte
		switch alg {
		case "SHA1":
			s := sha1.Sum(data)
			sum = s[:]
		case "SHA256":
			s := sha256.Sum256(data)
			sum = s[:]
		case "SHA384":
			s := sha512.Sum384(data)
			sum = s[:]
		case "SHA512":
			s := sha512.Sum512(data)
			sum = s[:]
		default:
			return goja.Null()
		}
		return vm.ToValue(vm.NewArrayBuffer(sum))
	})
	_ = n.Set("formData", func(call goja.FunctionCall) goja.Value {
		form := c.nodeArg(call.Argument(0))
		if src, t := c.foreignTarget(call.Argument(0)); form == nil && t != nil && src.native != nil {
			// Another realm's form: its entry list is built there (membrane.go).
			if v, err := c.foreignCall(src, src.native.Get("formData"), call.Arguments); err == nil {
				return v
			}
		}
		if form == nil || !isTag(form, "form") {
			c.throwType("Failed to construct 'FormData': parameter 1 is not of type 'HTMLFormElement'.")
		}
		submitter := c.nodeArg(call.Argument(1))
		var items []any
		for _, e := range c.formDataSet(form, submitter) {
			if e.obj != nil {
				items = append(items, vm.NewArray(e.name, e.obj, false))
				continue
			}
			items = append(items, vm.NewArray(e.name, e.value, e.file))
		}
		return vm.NewArray(items...)
	})
	_ = n.Set("fetch", c.nativeFetch)
	_ = n.Set("parseHTMLDocument", func(call goja.FunctionCall) goja.Value {
		d, err := html.ParseWithOptions(strings.NewReader(argString(call, 0)), html.ParseOptionEnableScripting(false))
		if err != nil {
			return goja.Null()
		}
		c.extractTemplates(d)
		c.markScriptsStarted(d)
		c.setDocURL(d, call.Argument(1))
		return c.wrap(d)
	})
	_ = n.Set("parseXMLDocument", func(call goja.FunctionCall) goja.Value {
		typ := ""
		if t := call.Argument(1); !isNullish(t) {
			typ = t.String()
		}
		d := c.parseXMLDocument(argString(call, 0), typ)
		c.setDocURL(d, call.Argument(2))
		return c.wrap(d)
	})
	_ = n.Set("createDocument", func(call goja.FunctionCall) goja.Value {
		d := &html.Node{Type: html.DocumentNode}
		if call.Argument(0).ToBoolean() {
			c.xmlDocs[d] = true
			if t := call.Argument(1); !isNullish(t) {
				c.setDocContentType(d, t.String())
			}
		}
		return c.wrap(d)
	})
	_ = n.Set("serialize", func(call goja.FunctionCall) goja.Value {
		nd := c.nodeArg(call.Argument(0))
		if nd == nil {
			c.throwType("Failed to execute 'serializeToString' on 'XMLSerializer': parameter 1 is not of type 'Node'.")
		}
		out, err := c.xmlSerialize(nd, false)
		if err != nil {
			c.throwDOM("InvalidStateError", err.Error())
		}
		return vm.ToValue(out)
	})
	_ = n.Set("setHelpers", func(call goja.FunctionCall) goja.Value {
		o := call.Argument(0).ToObject(vm)
		fn := func(k string) goja.Callable { f, _ := goja.AssertFunction(o.Get(k)); return f }
		c.helpers.queueMicrotask = fn("queueMicrotask")
		c.helpers.domException = fn("domException")
		c.helpers.structuredClone = fn("structuredClone")
		return goja.Undefined()
	})
	_ = n.Set("isNode", func(call goja.FunctionCall) goja.Value { return vm.ToValue(c.nodeArg(call.Argument(0)) != nil) })
	_ = n.Set("textOf", func(call goja.FunctionCall) goja.Value {
		nd := c.nodeArg(call.Argument(0))
		if nd == nil {
			return vm.ToValue("")
		}
		return vm.ToValue(textContent(nd))
	})
	_ = n.Set("visible", func(call goja.FunctionCall) goja.Value {
		nd := c.nodeArg(call.Argument(0))
		return vm.ToValue(nd != nil && c.isRendered(nd))
	})
	_ = n.Set("evalMedia", func(call goja.FunctionCall) goja.Value { return vm.ToValue(c.evalMediaQuery(argString(call, 0))) })
	_ = n.Set("now", func(goja.FunctionCall) goja.Value { return vm.ToValue(c.now()) })

	c.installCodec(n)
	c.installNetRequest(n)
	c.installWebSocket(n)
}

// submittableElements lists the controls whose form owner is form, in tree
// order: the listed elements plus image buttons (which form.elements omits
// but which do take part in constructing the form data set).
func (c *Context) submittableElements(form *html.Node) []*html.Node {
	return findAll(rootOf(form), func(n *html.Node) bool {
		if !isTag(n, "button", "fieldset", "input", "object", "output", "select", "textarea") && !c.isFACE(n) {
			return false
		}
		return c.formOwner(n) == form
	})
}

func bytesOf(v goja.Value) []byte {
	if isNullish(v) {
		return nil
	}
	switch x := v.Export().(type) {
	case goja.ArrayBuffer:
		return x.Bytes()
	case []byte:
		return x
	case string:
		return []byte(x)
	}
	if o, ok := v.(*goja.Object); ok {
		if buf, ok := o.Get("buffer").Export().(goja.ArrayBuffer); ok {
			off := int(o.Get("byteOffset").ToInteger())
			l := int(o.Get("byteLength").ToInteger())
			b := buf.Bytes()
			if off+l <= len(b) {
				return b[off : off+l]
			}
		}
	}
	return []byte(v.String())
}

// nativeFetch(method, url, headers [[k,v]], body ArrayBuffer|string|null, redirect) -> Promise
func (c *Context) nativeFetch(call goja.FunctionCall) goja.Value {
	vm := c.vm
	method := strings.ToUpper(argString(call, 0))
	u, err := c.resolve(argString(call, 1))
	if err != nil {
		c.throwType("Failed to fetch: invalid URL")
	}
	headers := http.Header{}
	if arr, ok := call.Argument(2).(*goja.Object); ok {
		var pairs [][]string
		_ = vm.ExportTo(arr, &pairs)
		for _, p := range pairs {
			if len(p) == 2 {
				headers.Add(p[0], p[1])
			}
		}
	}
	var body []byte
	if b := call.Argument(3); !isNullish(b) {
		body = bytesOf(b)
	}
	redirect := "follow"
	if r := call.Argument(4); !isNullish(r) {
		redirect = r.String()
	}
	typ := "Fetch"
	if t := call.Argument(5); !isNullish(t) {
		typ = t.String()
	}
	if headers.Get("Accept") == "" {
		headers.Set("Accept", "*/*")
	}
	promise, resolve, reject := vm.NewPromise()
	p := c.page
	p.requestStarted()
	referrer := c.url.String()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), p.b.opts.NavigationTimeout)
		defer cancel()
		res, err := p.doRequest(ctx, resourceRequest{url: u, method: method, headers: headers, body: body,
			typ: typ, loaderID: c.loaderID, referrer: referrer, redirect: redirect})
		p.post(func() {
			p.requestFinished()
			if c.disposed {
				return
			}
			if err != nil {
				te := vm.NewTypeError("Failed to fetch")
				_ = reject(te)
				return
			}
			o := vm.NewObject()
			_ = o.Set("status", res.status)
			_ = o.Set("statusText", res.statusText)
			_ = o.Set("url", res.url.String())
			_ = o.Set("redirected", res.redirected)
			var hs []any
			for k, vs := range res.headers {
				for _, v := range vs {
					hs = append(hs, vm.NewArray(strings.ToLower(k), v))
				}
			}
			_ = o.Set("headers", vm.NewArray(hs...))
			_ = o.Set("body", vm.NewArrayBuffer(res.body))
			_ = resolve(o)
		})
	}()
	return vm.ToValue(promise)
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// parseXML parses an XML document (xml.go).
func (c *Context) parseXML(src string) *html.Node { return c.parseXMLDocument(src, "") }

var _ = mime.ParseMediaType
