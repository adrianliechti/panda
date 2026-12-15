package browser

import (
	"context"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"sync"

	"github.com/dop251/goja"
)

// Dedicated workers (HTML "Web workers"). Each worker runs its script in a
// realm of its own: a Context with its own goja runtime and an empty
// document, which worker.js turns into a DedicatedWorkerGlobalScope. Workers
// share the page's event loop: their timers run with the page's
// (Page.frameContexts) and messages travel as tasks. worker.js serializes
// messages into realm-neutral records (plain objects, arrays, primitives and
// ArrayBuffers) that are copied between the runtimes here.

type workerState struct {
	id       int64
	page     *Page
	owner    *Context     // the realm that created the Worker object
	obj      *goja.Object // the Worker object, in owner
	ctx      *Context     // the worker realm, once its script arrived
	url      *url.URL
	loaderID string
	module   bool
	name     string
	shared   bool          // a SharedWorker: inbox holds connections
	owners   []sharedOwner // a SharedWorker's connected objects

	terminated bool  // terminate(), owner gone or close() took effect
	ready      bool  // the script ran: messages to the worker flow
	inbox      []any // messages for the worker, oldest first
	outbox     []func()
}

type sharedOwner struct {
	ctx *Context
	obj *goja.Object
}

// portBridge links two MessagePorts entangled across realms; ends[i] is the
// receiving side in one realm.
type portBridge struct {
	ends [2]struct {
		ctx     *Context
		fn      goja.Value
		pending []any
		gone    bool // its realm was discarded
	}
}

var workerReg = struct {
	sync.Mutex
	seq     int64
	list    []*workerState
	bridges map[int64]*portBridge
}{bridges: map[int64]*portBridge{}}

// workerContexts lists the live worker realms of the page.
func (p *Page) workerContexts() []*Context {
	workerReg.Lock()
	defer workerReg.Unlock()
	var out []*Context
	for _, ws := range workerReg.list {
		if ws.page == p && ws.ctx != nil && !ws.ctx.disposed {
			out = append(out, ws.ctx)
		}
	}
	return out
}

func workerByID(id int64) *workerState {
	workerReg.Lock()
	defer workerReg.Unlock()
	for _, ws := range workerReg.list {
		if ws.id == id {
			return ws
		}
	}
	return nil
}

func (ws *workerState) unregister() {
	workerReg.Lock()
	defer workerReg.Unlock()
	for i, x := range workerReg.list {
		if x == ws {
			workerReg.list = append(workerReg.list[:i:i], workerReg.list[i+1:]...)
			return
		}
	}
}

// terminate stops the worker: no further events reach either side.
func (ws *workerState) terminate() {
	if ws.terminated {
		return
	}
	ws.terminated = true
	ws.inbox = nil
	ws.outbox = nil
	if ws.ctx != nil {
		ws.ctx.dispose()
	}
	ws.unregister()
}

// ---------------------------------------------------------------------------
// Realm-neutral values

var arrayBufferType = reflect.TypeOf(goja.ArrayBuffer{})

type neutralObj struct {
	keys []string
	vals []any
}

// exportNeutral copies a record tree built by worker.js out of its runtime.
// Primitives are runtime-independent goja values and are kept as is.
func exportNeutral(v goja.Value) any {
	o, ok := v.(*goja.Object)
	if !ok {
		return v
	}
	if o.ClassName() == "Array" {
		n := int(o.Get("length").ToInteger())
		out := make([]any, n)
		for i := 0; i < n; i++ {
			out[i] = exportNeutral(o.Get(strconv.Itoa(i)))
		}
		return out
	}
	if o.ExportType() == arrayBufferType {
		if ab, ok := o.Export().(goja.ArrayBuffer); ok {
			return append([]byte{}, ab.Bytes()...)
		}
	}
	keys := o.Keys()
	out := &neutralObj{keys: keys, vals: make([]any, len(keys))}
	for i, k := range keys {
		out.vals[i] = exportNeutral(o.Get(k))
	}
	return out
}

// importNeutral builds a record tree in vm.
func importNeutral(vm *goja.Runtime, x any) goja.Value {
	switch v := x.(type) {
	case nil:
		return goja.Undefined()
	case goja.Value:
		return v
	case []any:
		items := make([]any, len(v))
		for i, e := range v {
			items[i] = importNeutral(vm, e)
		}
		return vm.NewArray(items...)
	case []byte:
		return vm.ToValue(vm.NewArrayBuffer(append([]byte{}, v...)))
	case *neutralObj:
		o := vm.NewObject()
		for i, k := range v.keys {
			_ = o.Set(k, importNeutral(vm, v.vals[i]))
		}
		return o
	}
	return goja.Undefined()
}

// ---------------------------------------------------------------------------
// Natives

// installWorkerNatives adds the helpers worker.js uses, in every realm (any
// realm can create workers); N.isWorker marks a worker realm.
func (c *Context) installWorkerNatives(n *goja.Object) {
	vm := c.vm
	_ = n.Set("isWorker", c.worker != nil)

	// N.workerNew(obj, url, type, name, blob) -> id. blob is undefined
	// (fetch url), null (a revoked blob URL: load failure) or the
	// {bytes, type} of a blob URL resolved at construction.
	_ = n.Set("workerNew", func(call goja.FunctionCall) goja.Value {
		ws := c.newWorker(call, false)
		c.onDispose = append(c.onDispose, ws.terminate)
		ws.begin(call.Argument(4))
		return vm.ToValue(ws.id)
	})
	// N.sharedWorkerConnect(obj, url, type, name, blob, port): connects a
	// SharedWorker object to the page's worker for (url, name), creating
	// it if needed; port is the serialized worker side of its port.
	_ = n.Set("sharedWorkerConnect", func(call goja.FunctionCall) goja.Value {
		obj, _ := call.Argument(0).(*goja.Object)
		u, name := call.Argument(1).String(), call.Argument(3).String()
		var ws *workerState
		workerReg.Lock()
		for _, x := range workerReg.list {
			if x.shared && x.page == c.page && !x.terminated && x.url.String() == u && x.name == name && x.owner.origin() == c.origin() {
				ws = x
			}
		}
		workerReg.Unlock()
		fresh := ws == nil
		if fresh {
			ws = c.newWorker(call, true)
		}
		ws.owners = append(ws.owners, sharedOwner{c, obj})
		c.onDispose = append(c.onDispose, func() { ws.dropOwner(c) })
		ws.inbox = append(ws.inbox, exportNeutral(call.Argument(5)))
		if fresh {
			ws.begin(call.Argument(4))
		} else if ws.ready {
			c.page.post(ws.deliverOne)
		}
		return goja.Undefined()
	})
	_ = n.Set("workerPost", func(call goja.FunctionCall) goja.Value {
		ws := workerByID(call.Argument(0).ToInteger())
		if ws == nil || ws.terminated {
			return goja.Undefined()
		}
		ws.inbox = append(ws.inbox, exportNeutral(call.Argument(1)))
		if ws.ready {
			c.page.post(ws.deliverOne)
		}
		return goja.Undefined()
	})
	_ = n.Set("workerTerminate", func(call goja.FunctionCall) goja.Value {
		if ws := workerByID(call.Argument(0).ToInteger()); ws != nil {
			ws.terminate()
		}
		return goja.Undefined()
	})

	// Ports entangled across realms (worker.js).
	_ = n.Set("portBridgeNew", func(goja.FunctionCall) goja.Value {
		workerReg.Lock()
		defer workerReg.Unlock()
		workerReg.seq++
		workerReg.bridges[workerReg.seq] = &portBridge{}
		return vm.ToValue(workerReg.seq)
	})
	_ = n.Set("portBridgeAttach", func(call goja.FunctionCall) goja.Value {
		workerReg.Lock()
		b := workerReg.bridges[call.Argument(0).ToInteger()]
		workerReg.Unlock()
		side := int(call.Argument(1).ToInteger()) & 1
		if b == nil {
			return goja.Undefined()
		}
		e := &b.ends[side]
		e.ctx, e.fn = c, call.Argument(2)
		for range e.pending {
			c.page.post(func() { b.deliverOne(side) })
		}
		id := call.Argument(0).ToInteger()
		c.onDispose = append(c.onDispose, func() { // drop the realm's end
			e.ctx, e.fn, e.pending = nil, nil, nil
			e.gone = true
			if b.ends[1-side].gone {
				workerReg.Lock()
				delete(workerReg.bridges, id)
				workerReg.Unlock()
			}
		})
		return goja.Undefined()
	})
	_ = n.Set("portBridgeSend", func(call goja.FunctionCall) goja.Value {
		workerReg.Lock()
		b := workerReg.bridges[call.Argument(0).ToInteger()]
		workerReg.Unlock()
		if b == nil {
			return goja.Undefined()
		}
		to := 1 - int(call.Argument(1).ToInteger())&1
		e := &b.ends[to]
		if e.gone {
			return goja.Undefined()
		}
		e.pending = append(e.pending, exportNeutral(call.Argument(2)))
		if e.ctx != nil {
			c.page.post(func() { b.deliverOne(to) })
		}
		return goja.Undefined()
	})

	ws := c.worker
	if ws == nil {
		return
	}
	_ = n.Set("workerInfo", func(goja.FunctionCall) goja.Value {
		o := vm.NewObject()
		_ = o.Set("url", c.url.String())
		_ = o.Set("name", ws.name)
		_ = o.Set("type", map[bool]string{true: "module", false: "classic"}[ws.module])
		_ = o.Set("shared", ws.shared)
		_ = o.Set("origin", c.origin())
		return o
	})
	_ = n.Set("setWorkerLocation", func(call goja.FunctionCall) goja.Value {
		if o, ok := call.Argument(0).(*goja.Object); ok {
			c.location = o
		}
		return goja.Undefined()
	})
	_ = n.Set("defineHandlerProps", func(call goja.FunctionCall) goja.Value {
		proto, _ := call.Argument(0).(*goja.Object)
		var names []string
		_ = vm.ExportTo(call.Argument(1), &names)
		if proto != nil {
			c.defineHandlerProps(proto, names)
		}
		return goja.Undefined()
	})
	// N.workerGlobalPost(data): self.postMessage.
	_ = n.Set("workerGlobalPost", func(call goja.FunctionCall) goja.Value {
		if ws.terminated {
			return goja.Undefined()
		}
		data := exportNeutral(call.Argument(0))
		ws.toOwner(func() {
			o := ws.owner
			if fn, ok := goja.AssertFunction(o.native.Get("workerMessage")); ok {
				_, _ = o.Call(fn, goja.Undefined(), ws.obj, importNeutral(o.vm, data))
			}
		})
		return goja.Undefined()
	})
	// N.workerClose(): self.close() takes effect once the current task ends.
	_ = n.Set("workerClose", func(goja.FunctionCall) goja.Value {
		ws.inbox = nil
		ws.ready = false
		c.timers = nil // closing: no more tasks run here
		c.timerMap = map[int]*jsTimer{}
		c.page.post(ws.terminate)
		return goja.Undefined()
	})
	// N.importScriptFetch(url) -> source text, fetched synchronously.
	_ = n.Set("importScriptFetch", func(call goja.FunctionCall) goja.Value {
		raw := call.Argument(0).String()
		u, err := url.Parse(raw)
		if err == nil {
			res, err2 := c.page.doRequest(context.Background(), resourceRequest{url: u, typ: "Script", loaderID: c.loaderID,
				referrer: c.url.String(), headers: http.Header{"Accept": {"*/*"}}})
			if err2 == nil && res.status < 400 {
				return vm.ToValue(string(res.body))
			}
		}
		c.throwDOM("NetworkError", "Failed to execute 'importScripts' on 'WorkerGlobalScope': The script at '"+raw+"' failed to load.")
		return goja.Undefined()
	})
	// N.workerRunScript(src, url): runs a classic script in the global
	// scope; its exceptions propagate to the caller.
	_ = n.Set("workerRunScript", func(call goja.FunctionCall) goja.Value {
		prg, err := c.page.b.compile(call.Argument(1).String(), call.Argument(0).String(), false)
		if err != nil {
			if ctor, ok := vm.Get("SyntaxError").(*goja.Object); ok {
				if ex, err2 := vm.New(ctor, vm.ToValue(err.Error())); err2 == nil {
					panic(ex)
				}
			}
			panic(vm.NewGoError(err))
		}
		v, err := vm.RunProgram(prg)
		if err != nil {
			panic(err)
		}
		return v
	})
	// N.ownerBlob(url) -> {bytes, type} | null: a blob URL of the worker's
	// owner (or its owners).
	_ = n.Set("ownerBlob", func(call goja.FunctionCall) goja.Value {
		for o := ws.owner; o != nil && !o.disposed; {
			if fn, ok := goja.AssertFunction(o.native.Get("blobLookup")); ok {
				if v, err := fn(goja.Undefined(), call.Argument(0)); err == nil && !goja.IsNull(v) && !goja.IsUndefined(v) {
					return importNeutral(vm, exportNeutral(v))
				}
			}
			if o.worker == nil {
				break
			}
			o = o.worker.owner
		}
		return goja.Null()
	})
}

// ---------------------------------------------------------------------------
// Lifecycle

// newWorker registers a worker created by c from the arguments
// (obj, url, type, name) of N.workerNew or N.sharedWorkerConnect.
func (c *Context) newWorker(call goja.FunctionCall, shared bool) *workerState {
	obj, _ := call.Argument(0).(*goja.Object)
	u, err := url.Parse(call.Argument(1).String())
	if obj == nil || err != nil {
		c.throwType("Failed to construct 'Worker': invalid arguments.")
	}
	workerReg.Lock()
	defer workerReg.Unlock()
	workerReg.seq++
	ws := &workerState{id: workerReg.seq, page: c.page, owner: c, obj: obj, url: u, loaderID: newLoaderID(),
		module: call.Argument(2).String() == "module", name: call.Argument(3).String(), shared: shared}
	workerReg.list = append(workerReg.list, ws)
	return ws
}

// begin loads the worker's script: blob is undefined (fetch the URL), null
// (a revoked blob URL: load failure) or the {bytes, type} of a blob URL
// resolved at construction.
func (ws *workerState) begin(blob goja.Value) {
	switch {
	case goja.IsNull(blob):
		ws.page.post(ws.loadFailed)
	case !goja.IsUndefined(blob):
		src := ""
		if o, ok := blob.(*goja.Object); ok {
			if b, ok := exportNeutral(o.Get("bytes")).([]byte); ok {
				src = string(b)
			}
		}
		ws.page.post(func() { ws.start(src, ws.url) })
	default:
		ws.fetch()
	}
}

// dropOwner forgets a discarded realm using a shared worker; the worker
// ends with its last owner.
func (ws *workerState) dropOwner(c *Context) {
	kept := ws.owners[:0]
	for _, o := range ws.owners {
		if o.ctx != c {
			kept = append(kept, o)
		}
	}
	ws.owners = kept
	if len(kept) == 0 {
		ws.terminate()
	} else if ws.owner == c {
		ws.owner, ws.obj = kept[0].ctx, kept[0].obj
	}
}

// fetch fetches the worker's script.
func (ws *workerState) fetch() {
	p := ws.page
	p.requestStarted()
	referrer := ws.owner.url.String()
	u := ws.url
	go func() {
		defer p.post(p.requestFinished)
		res, err := p.doRequest(context.Background(), resourceRequest{url: u, typ: "Script", loaderID: ws.loaderID, referrer: referrer,
			headers: http.Header{"Accept": {"*/*"}}})
		p.post(func() {
			if err != nil || res.status < 200 || res.status >= 300 {
				ws.loadFailed()
				return
			}
			ws.start(string(res.body), res.url)
		})
	}()
}

// loadFailed fires a plain error event at the Worker object.
func (ws *workerState) loadFailed() {
	if ws.terminated || ws.owner.disposed {
		return
	}
	if ws.shared {
		for _, o := range ws.owners {
			if !o.ctx.disposed {
				o.ctx.dispatchSimple(o.obj, "error", false, true)
			}
		}
	} else {
		ws.owner.dispatchSimple(ws.obj, "error", false, true)
	}
	ws.terminate()
}

// start creates the worker realm and runs the worker's script.
func (ws *workerState) start(src string, u *url.URL) {
	if ws.terminated || ws.owner.disposed {
		return
	}
	c := newContext(ws.page, u, []byte("<!DOCTYPE html><html><head></head><body></body></html>"), "text/html", ws.loaderID)
	c.worker = ws
	ws.ctx = c
	if u.Scheme == "blob" { // a blob URL worker has its creator's origin
		c.fx().origin = ws.owner.origin()
	}
	c.install() // worker.js reshapes the global for a worker realm
	if ws.module {
		c.loadModuleGraph(u, src, func() {
			if ws.terminated {
				return
			}
			c.runModule(src, u, false)
			ws.scriptRan()
		})
		return
	}
	_, _ = c.runScriptSource(src, u.String())
	ws.scriptRan()
}

// scriptRan enables the worker's message port: queued messages follow.
func (ws *workerState) scriptRan() {
	if ws.terminated || ws.ready {
		return
	}
	ws.ready = true
	for range ws.inbox {
		ws.page.post(ws.deliverOne)
	}
}

// deliverOne delivers the oldest message for the worker.
func (ws *workerState) deliverOne() {
	if ws.terminated || len(ws.inbox) == 0 || ws.ctx == nil || ws.ctx.disposed {
		return
	}
	data := ws.inbox[0]
	ws.inbox = ws.inbox[1:]
	c := ws.ctx
	deliver := "globalMessage"
	if ws.shared {
		deliver = "globalConnect"
	}
	if fn, ok := goja.AssertFunction(c.native.Get(deliver)); ok {
		_, _ = c.Call(fn, goja.Undefined(), importNeutral(c.vm, data))
	}
}

// toOwner queues f as a task of the owner, in order.
func (ws *workerState) toOwner(f func()) {
	ws.outbox = append(ws.outbox, f)
	ws.page.post(func() {
		if ws.terminated || len(ws.outbox) == 0 || ws.owner.disposed {
			return
		}
		f := ws.outbox[0]
		ws.outbox = ws.outbox[1:]
		f()
	})
}

// uncaughtError forwards an exception not handled in the worker to the
// Worker object, as a cancelable ErrorEvent (its error is null).
func (ws *workerState) uncaughtError(msg, file string, line, col int) {
	if ws.terminated || ws.shared {
		return
	}
	ws.toOwner(func() {
		o := ws.owner
		ev := o.newEventObject("ErrorEvent", "error", false, true)
		o.setEventField(ev, "message", msg)
		o.setEventField(ev, "filename", file)
		o.setEventField(ev, "lineno", line)
		o.setEventField(ev, "colno", col)
		o.setEventField(ev, "error", goja.Null())
		o.dispatch(ws.obj, ev)
	})
}

// deliverOne delivers the oldest message waiting at side i of the bridge.
func (b *portBridge) deliverOne(i int) {
	e := &b.ends[i]
	if len(e.pending) == 0 || e.ctx == nil {
		return
	}
	data := e.pending[0]
	e.pending = e.pending[1:]
	c := e.ctx
	if c.disposed {
		return
	}
	if fn, ok := goja.AssertFunction(e.fn); ok {
		_, _ = c.Call(fn, goja.Undefined(), importNeutral(c.vm, data))
	}
}
