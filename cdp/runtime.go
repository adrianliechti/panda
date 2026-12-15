package cdp

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"

	"github.com/dop251/goja"
	"golang.org/x/net/html"

	"panda/browser"
)

func init() {
	handlers["Runtime.enable"] = runtimeEnable
	handlers["Runtime.disable"] = func(r *request) (any, error) { r.s.setEnabled("Runtime", false); return nil, nil }
	handlers["Runtime.evaluate"] = runtimeEvaluate
	handlers["Runtime.callFunctionOn"] = runtimeCallFunctionOn
	handlers["Runtime.getProperties"] = runtimeGetProperties
	handlers["Runtime.releaseObject"] = func(r *request) (any, error) {
		var p struct{ ObjectID string }
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		r.s.target.releaseObject(p.ObjectID)
		return nil, nil
	}
	handlers["Runtime.releaseObjectGroup"] = func(r *request) (any, error) {
		var p struct{ ObjectGroup string }
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		r.s.target.releaseGroup(p.ObjectGroup)
		return nil, nil
	}
	handlers["Runtime.addBinding"] = func(r *request) (any, error) {
		var p struct{ Name string }
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		r.s.target.page.AddBinding(p.Name)
		return nil, nil
	}
	handlers["Runtime.removeBinding"] = func(r *request) (any, error) { return nil, nil }
	handlers["Runtime.runIfWaitingForDebugger"] = func(r *request) (any, error) { return nil, nil }
	handlers["Runtime.getIsolateId"] = func(r *request) (any, error) { return map[string]any{"id": r.s.target.id}, nil }
	handlers["Runtime.getHeapUsage"] = func(r *request) (any, error) {
		return map[string]any{"usedSize": 8 << 20, "totalSize": 16 << 20, "embedderHeapUsedSize": 0, "backingStorageSize": 0}, nil
	}
	handlers["Runtime.globalLexicalScopeNames"] = func(r *request) (any, error) { return map[string]any{"names": []string{}}, nil }
	handlers["Runtime.compileScript"] = runtimeCompileScript
	handlers["Runtime.runScript"] = runtimeRunScript
	handlers["Runtime.discardConsoleEntries"] = func(r *request) (any, error) { return nil, nil }
}

func runtimeEnable(r *request) (any, error) {
	t := r.s.target
	err := t.page.Do(func(c *browser.Context) {
		r.s.setEnabled("Runtime", true)
		t.mu.Lock()
		ecs := append([]*execContext(nil), t.byCtx[c]...)
		t.mu.Unlock()
		for _, ec := range ecs {
			r.s.event("Runtime.executionContextCreated", map[string]any{"context": t.execDescription(ec)})
		}
	})
	return nil, err
}

// ---------------------------------------------------------------------------
// RemoteObject

var nodeTypeNames = map[html.NodeType]string{html.DocumentNode: "#document", html.TextNode: "#text", html.CommentNode: "#comment"}

// remote converts v to a CDP RemoteObject. It must run on the page loop.
func (ec *execContext) remote(v goja.Value, byValue bool, group string) (map[string]any, error) {
	if v == nil || goja.IsUndefined(v) {
		return map[string]any{"type": "undefined"}, nil
	}
	if goja.IsNull(v) {
		return map[string]any{"type": "object", "subtype": "null", "value": nil}, nil
	}
	if sym, ok := v.(*goja.Symbol); ok {
		ro := map[string]any{"type": "symbol", "description": sym.String()}
		if !byValue {
			ro["objectId"] = ec.t.addObject(ec, v, group)
		}
		return ro, nil
	}
	o, isObj := v.(*goja.Object)
	if !isObj {
		switch x := v.Export().(type) {
		case string:
			return map[string]any{"type": "string", "value": x}, nil
		case bool:
			return map[string]any{"type": "boolean", "value": x}, nil
		case int64:
			return map[string]any{"type": "number", "value": x, "description": strconv.FormatInt(x, 10)}, nil
		case float64:
			return numberObject(x), nil
		case *big.Int:
			s := x.String() + "n"
			return map[string]any{"type": "bigint", "unserializableValue": s, "description": s}, nil
		}
		return map[string]any{"type": "undefined"}, nil
	}
	if byValue {
		val, err := ec.jsonValue(v)
		if err != nil {
			return nil, err
		}
		typ := "object"
		if _, fn := goja.AssertFunction(o); fn {
			typ = "function"
		}
		ro := map[string]any{"type": typ}
		if val != nil {
			ro["value"] = val
		} else {
			ro["value"] = map[string]any{}
		}
		return ro, nil
	}
	ro := map[string]any{"type": "object", "objectId": ec.t.addObject(ec, v, group)}
	className := ec.className(o)
	ro["className"] = className
	c := ec.ctx
	if n := c.NodeOf(o); n != nil {
		ro["subtype"] = "node"
		ro["description"] = nodeDescription(n)
		return ro, nil
	}
	if _, fn := goja.AssertFunction(o); fn {
		ro["type"] = "function"
		ro["className"] = "Function"
		ro["description"] = ec.funcSource(o)
		return ro, nil
	}
	switch o.ClassName() {
	case "Array":
		ro["subtype"] = "array"
		ro["description"] = fmt.Sprintf("%s(%d)", className, o.Get("length").ToInteger())
	case "Error":
		ro["subtype"] = "error"
		ro["description"] = errorDescription(o)
	case "RegExp":
		ro["subtype"] = "regexp"
		ro["description"] = safeString(o)
	case "Date":
		ro["subtype"] = "date"
		ro["description"] = safeString(o)
	case "Map", "Set", "WeakMap", "WeakSet":
		ro["subtype"] = strings.ToLower(o.ClassName())
		if sz := o.Get("size"); sz != nil && !goja.IsUndefined(sz) {
			ro["description"] = fmt.Sprintf("%s(%d)", o.ClassName(), sz.ToInteger())
		} else {
			ro["description"] = o.ClassName()
		}
	case "Promise":
		ro["subtype"] = "promise"
		ro["description"] = "Promise"
	case "ArrayBuffer":
		ro["subtype"] = "arraybuffer"
		ro["description"] = fmt.Sprintf("ArrayBuffer(%d)", o.Get("byteLength").ToInteger())
	default:
		if strings.HasSuffix(className, "Array") && o.Get("BYTES_PER_ELEMENT") != nil && !goja.IsUndefined(o.Get("BYTES_PER_ELEMENT")) {
			ro["subtype"] = "typedarray"
			ro["description"] = fmt.Sprintf("%s(%d)", className, o.Get("length").ToInteger())
		} else {
			ro["description"] = className
		}
	}
	return ro, nil
}

func numberObject(x float64) map[string]any {
	switch {
	case math.IsNaN(x):
		return map[string]any{"type": "number", "unserializableValue": "NaN", "description": "NaN"}
	case math.IsInf(x, 1):
		return map[string]any{"type": "number", "unserializableValue": "Infinity", "description": "Infinity"}
	case math.IsInf(x, -1):
		return map[string]any{"type": "number", "unserializableValue": "-Infinity", "description": "-Infinity"}
	case x == 0 && math.Signbit(x):
		return map[string]any{"type": "number", "unserializableValue": "-0", "description": "-0"}
	}
	return map[string]any{"type": "number", "value": x, "description": strconv.FormatFloat(x, 'g', -1, 64)}
}

func (ec *execContext) className(o *goja.Object) (name string) {
	defer func() {
		if recover() != nil {
			name = o.ClassName()
		}
	}()
	if p := o.Prototype(); p != nil {
		if ctor, ok := p.Get("constructor").(*goja.Object); ok {
			if n := ctor.Get("name"); n != nil && n.String() != "" {
				return n.String()
			}
		}
	}
	return o.ClassName()
}

func (ec *execContext) funcSource(o *goja.Object) string {
	h := ec.t.helpersFor(ec.ctx)
	if h.funcStr != nil {
		if v, err := h.funcStr(o); err == nil {
			return v.String()
		}
	}
	return "function () { [native code] }"
}

func safeString(o *goja.Object) (s string) {
	defer func() {
		if recover() != nil {
			s = o.ClassName()
		}
	}()
	return o.String()
}

var gojaFrameSuffix = regexp.MustCompile(`:(\d+):(\d+)\(\d+\)`)

// errorDescription renders an error like V8 does: "Name: message\n    at ...".
func errorDescription(o *goja.Object) (desc string) {
	defer func() {
		if recover() != nil {
			desc = "Error"
		}
	}()
	head := "Error"
	if n := o.Get("name"); n != nil && !goja.IsUndefined(n) {
		head = n.String()
	}
	if m := o.Get("message"); m != nil && !goja.IsUndefined(m) && m.String() != "" {
		head += ": " + m.String()
	}
	st := o.Get("stack")
	if st == nil || goja.IsUndefined(st) {
		return head
	}
	var frames []string
	for _, line := range strings.Split(st.String(), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "at ") {
			frames = append(frames, "    "+gojaFrameSuffix.ReplaceAllString(line, ":$1:$2"))
		}
	}
	if len(frames) == 0 {
		return head
	}
	return head + "\n" + strings.Join(frames, "\n")
}

func nodeDescription(n *html.Node) string {
	switch n.Type {
	case html.ElementNode:
		s := strings.ToLower(n.Data)
		for _, a := range n.Attr {
			if a.Key == "id" && a.Val != "" {
				s += "#" + a.Val
			}
		}
		for _, a := range n.Attr {
			if a.Key == "class" {
				for _, c := range strings.Fields(a.Val) {
					s += "." + c
				}
			}
		}
		return s
	case html.DoctypeNode:
		return n.Data
	}
	if d, ok := nodeTypeNames[n.Type]; ok {
		return d
	}
	return "#document-fragment"
}

// jsonValue serializes v with the pristine JSON.stringify.
func (ec *execContext) jsonValue(v goja.Value) (any, error) {
	h := ec.t.helpersFor(ec.ctx)
	if h.stringify == nil {
		return v.Export(), nil
	}
	s, err := h.stringify(goja.Undefined(), v)
	if err != nil {
		return nil, serverError("Object reference chain is too long")
	}
	if s == nil || goja.IsUndefined(s) {
		return nil, nil
	}
	return json.RawMessage(s.String()), nil
}

// ---------------------------------------------------------------------------
// Exceptions

func (ec *execContext) exceptionDetails(err error) map[string]any {
	vm := ec.ctx.VM()
	d := map[string]any{
		"exceptionId":        exceptionSeq.Add(1),
		"text":               "Uncaught",
		"lineNumber":         0,
		"columnNumber":       0,
		"executionContextId": ec.id,
	}
	var thrown goja.Value
	var ex *goja.Exception
	var syn *goja.CompilerSyntaxError
	var intr *goja.InterruptedError
	switch {
	case errors.As(err, &ex):
		thrown = ex.Value()
	case errors.As(err, &syn):
		if v, e2 := vm.New(vm.Get("SyntaxError"), vm.ToValue(syn.Message)); e2 == nil {
			thrown = v
		}
		d["lineNumber"] = syn.File.Position(syn.Offset).Line - 1
		d["columnNumber"] = syn.File.Position(syn.Offset).Column - 1
	case errors.As(err, &intr):
		d["text"] = "Execution was terminated"
	default:
		if v, e2 := vm.New(vm.Get("Error"), vm.ToValue(err.Error())); e2 == nil {
			thrown = v
		}
	}
	if thrown != nil {
		ro, _ := ec.remote(thrown, false, "")
		d["exception"] = ro
		if o, ok := thrown.(*goja.Object); !ok || o.ClassName() != "Error" {
			d["text"] = "Uncaught"
		}
	}
	return d
}

// ---------------------------------------------------------------------------
// evaluate / callFunctionOn

type evalOpts struct {
	byValue      bool
	awaitPromise bool
	group        string
}

// finishEval turns a completion into a reply, waiting for promises if asked.
// It runs on the page loop.
func (ec *execContext) finishEval(r *request, v goja.Value, err error, o evalOpts) {
	if err != nil {
		var ex *goja.Exception
		ro := map[string]any{"type": "undefined"}
		if errors.As(err, &ex) {
			ro, _ = ec.remote(ex.Value(), false, o.group)
		}
		r.reply(map[string]any{"result": ro, "exceptionDetails": ec.exceptionDetails(err)}, nil)
		return
	}
	if o.awaitPromise {
		if po, ok := v.(*goja.Object); ok {
			if p, ok := po.Export().(*goja.Promise); ok {
				ec.awaitPromise(r, po, p, o)
				return
			}
		}
	}
	ro, rerr := ec.remote(v, o.byValue, o.group)
	if rerr != nil {
		r.reply(nil, rerr)
		return
	}
	r.reply(map[string]any{"result": ro}, nil)
}

func (ec *execContext) awaitPromise(r *request, po *goja.Object, p *goja.Promise, o evalOpts) {
	settle := func(val goja.Value, rejected bool) {
		if rejected {
			ro, _ := ec.remote(val, false, o.group)
			d := ec.exceptionDetails(&goja.Exception{})
			d["exception"] = ro
			d["text"] = "Uncaught (in promise)"
			if obj, ok := val.(*goja.Object); ok && obj.ClassName() == "Error" {
				d["text"] = "Uncaught (in promise) " + errorDescription(obj)
			}
			r.reply(map[string]any{"result": ro, "exceptionDetails": d}, nil)
			return
		}
		ro, err := ec.remote(val, o.byValue, o.group)
		if err != nil {
			r.reply(nil, err)
			return
		}
		r.reply(map[string]any{"result": ro}, nil)
	}
	switch p.State() {
	case goja.PromiseStateFulfilled:
		settle(p.Result(), false)
		return
	case goja.PromiseStateRejected:
		// Mark as handled, then report.
		h := ec.t.helpersFor(ec.ctx)
		if h.then != nil {
			noop := ec.ctx.VM().ToValue(func(goja.FunctionCall) goja.Value { return goja.Undefined() })
			_, _ = h.then(po, noop, noop)
		}
		settle(p.Result(), true)
		return
	}
	t := ec.t
	t.mu.Lock()
	if t.pending[ec.ctx] == nil {
		t.pending[ec.ctx] = map[*request]bool{}
	}
	t.pending[ec.ctx][r] = true
	t.mu.Unlock()
	done := func() {
		t.mu.Lock()
		delete(t.pending[ec.ctx], r)
		t.mu.Unlock()
	}
	vm := ec.ctx.VM()
	onFul := vm.ToValue(func(call goja.FunctionCall) goja.Value {
		done()
		settle(call.Argument(0), false)
		return goja.Undefined()
	})
	onRej := vm.ToValue(func(call goja.FunctionCall) goja.Value {
		done()
		settle(call.Argument(0), true)
		return goja.Undefined()
	})
	h := t.helpersFor(ec.ctx)
	if h.then != nil {
		_, _ = h.then(po, onFul, onRej)
	} else if then, ok := goja.AssertFunction(po.Get("then")); ok {
		_, _ = then(po, onFul, onRej)
	}
}

// resolveExec finds the execution context for a request.
func resolveExec(t *target, id int64, unique string) (*execContext, error) {
	if unique != "" {
		if ec := t.execByUnique(unique); ec != nil {
			return ec, nil
		}
		return nil, serverError("Cannot find context with specified id")
	}
	if id != 0 {
		if ec := t.exec(id); ec != nil {
			return ec, nil
		}
		return nil, serverError("Cannot find context with specified id")
	}
	return nil, nil
}

// onLoop runs fn on the page loop with the exec context's document, failing
// if that document is gone.
func (ec *execContext) onLoop(fn func(c *browser.Context)) error {
	var gone bool
	err := ec.t.page.Do(func(c *browser.Context) {
		if ec.ctx.Disposed() {
			gone = true
			return
		}
		fn(ec.ctx)
	})
	if err != nil {
		return serverError("Target closed")
	}
	if gone {
		return serverError("Execution context was destroyed.")
	}
	return nil
}

func runtimeEvaluate(r *request) (any, error) {
	var p struct {
		Expression      string
		ObjectGroup     string
		ContextID       int64
		UniqueContextID string
		ReturnByValue   bool
		AwaitPromise    bool
		ReplMode        bool
	}
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	t := r.s.target
	ec, err := resolveExec(t, p.ContextID, p.UniqueContextID)
	if err != nil {
		return nil, err
	}
	if ec == nil {
		_ = t.page.Do(func(c *browser.Context) { ec = t.defaultExec(c) })
		if ec == nil {
			return nil, serverError("Cannot find default execution context")
		}
	}
	expr := p.Expression
	if p.ReplMode && strings.Contains(expr, "await") {
		expr = "(async () => (" + expr + "))()"
		p.AwaitPromise = true
	}
	o := evalOpts{byValue: p.ReturnByValue, awaitPromise: p.AwaitPromise, group: p.ObjectGroup}
	if err := ec.onLoop(func(c *browser.Context) {
		v, err := c.Evaluate(expr)
		ec.finishEval(r, v, err, o)
	}); err != nil {
		return nil, err
	}
	return nil, errAsync
}

type callArgument struct {
	Value               json.RawMessage `json:"value"`
	UnserializableValue string          `json:"unserializableValue"`
	ObjectID            string          `json:"objectId"`
}

var unserializableRe = regexp.MustCompile(`^(NaN|-?Infinity|-0|-?\d+n)$`)

func (ec *execContext) argValue(a callArgument) (goja.Value, error) {
	vm := ec.ctx.VM()
	switch {
	case a.ObjectID != "":
		ref := ec.t.object(a.ObjectID)
		if ref == nil {
			return nil, serverError("Could not find object with given id")
		}
		if ref.ec.ctx != ec.ctx {
			return nil, serverError("Argument should belong to the same JavaScript world as target object")
		}
		return ref.v, nil
	case a.UnserializableValue != "":
		if !unserializableRe.MatchString(a.UnserializableValue) {
			return nil, serverError("Couldn't parse value object in call argument")
		}
		return vm.RunString(a.UnserializableValue)
	case len(a.Value) > 0:
		h := ec.t.helpersFor(ec.ctx)
		if h.parse != nil {
			return h.parse(goja.Undefined(), vm.ToValue(string(a.Value)))
		}
		var x any
		_ = json.Unmarshal(a.Value, &x)
		return vm.ToValue(x), nil
	}
	return goja.Undefined(), nil
}

func runtimeCallFunctionOn(r *request) (any, error) {
	var p struct {
		FunctionDeclaration string
		ObjectID            string
		Arguments           []callArgument
		ReturnByValue       bool
		AwaitPromise        bool
		ExecutionContextID  int64
		UniqueContextID     string
		ObjectGroup         string
	}
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	t := r.s.target
	var this goja.Value = goja.Undefined()
	var ec *execContext
	if p.ObjectID != "" {
		ref := t.object(p.ObjectID)
		if ref == nil {
			return nil, serverError("Could not find object with given id")
		}
		ec, this = ref.ec, ref.v
		if p.ObjectGroup == "" {
			p.ObjectGroup = ref.group
		}
	} else {
		var err error
		ec, err = resolveExec(t, p.ExecutionContextID, p.UniqueContextID)
		if err != nil {
			return nil, err
		}
		if ec == nil {
			return nil, serverError("Either ObjectId or executionContextId or uniqueContextId must be specified")
		}
	}
	o := evalOpts{byValue: p.ReturnByValue, awaitPromise: p.AwaitPromise, group: p.ObjectGroup}
	var argErr error
	if err := ec.onLoop(func(c *browser.Context) {
		args := make([]goja.Value, 0, len(p.Arguments))
		for _, a := range p.Arguments {
			v, err := ec.argValue(a)
			if err != nil {
				argErr = err
				return
			}
			args = append(args, v)
		}
		v, err := c.CallFunction(p.FunctionDeclaration, this, args...)
		ec.finishEval(r, v, err, o)
	}); err != nil {
		return nil, err
	}
	if argErr != nil {
		return nil, argErr
	}
	return nil, errAsync
}

func runtimeGetProperties(r *request) (any, error) {
	var p struct {
		ObjectID               string
		OwnProperties          bool
		AccessorPropertiesOnly bool
	}
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	t := r.s.target
	ref := t.object(p.ObjectID)
	if ref == nil {
		return nil, serverError("Could not find object with given id")
	}
	ec := ref.ec
	var out []any
	var ferr error
	err := ec.onLoop(func(c *browser.Context) {
		o, ok := ref.v.(*goja.Object)
		if !ok {
			return
		}
		h := t.helpersFor(c)
		if h.props == nil {
			return
		}
		res, err := h.props(goja.Undefined(), o, c.VM().ToValue(p.OwnProperties), c.VM().ToValue(p.AccessorPropertiesOnly))
		if err != nil {
			ferr = serverError(err.Error())
			return
		}
		arr := res.(*goja.Object)
		n := int(arr.Get("length").ToInteger())
		for i := 0; i < n; i++ {
			e := arr.Get(strconv.Itoa(i)).(*goja.Object)
			name := e.Get("0").String()
			d := e.Get("1").(*goja.Object)
			own := e.Get("2").ToBoolean()
			prop := map[string]any{
				"name":         name,
				"configurable": d.Get("configurable").ToBoolean(),
				"enumerable":   d.Get("enumerable").ToBoolean(),
				"isOwn":        own,
			}
			if g := d.Get("get"); g != nil && !goja.IsUndefined(g) {
				prop["get"], _ = ec.remote(g, false, ref.group)
			}
			if s := d.Get("set"); s != nil && !goja.IsUndefined(s) {
				prop["set"], _ = ec.remote(s, false, ref.group)
			}
			if _, isAcc := prop["get"]; !isAcc {
				if _, isSet := prop["set"]; !isSet {
					prop["value"], _ = ec.remote(d.Get("value"), false, ref.group)
					prop["writable"] = d.Get("writable").ToBoolean()
				}
			}
			out = append(out, prop)
		}
	})
	if err != nil {
		return nil, err
	}
	if ferr != nil {
		return nil, ferr
	}
	if out == nil {
		out = []any{}
	}
	return map[string]any{"result": out, "internalProperties": []any{}}, nil
}

// ---------------------------------------------------------------------------
// compileScript / runScript

var compiledScripts = struct {
	m map[string]string
}{m: map[string]string{}}

func runtimeCompileScript(r *request) (any, error) {
	var p struct {
		Expression         string
		SourceURL          string
		PersistScript      bool
		ExecutionContextID int64
	}
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	t := r.s.target
	ec, err := resolveExec(t, p.ExecutionContextID, "")
	if err != nil {
		return nil, err
	}
	if ec == nil {
		_ = t.page.Do(func(c *browser.Context) { ec = t.defaultExec(c) })
	}
	if ec == nil {
		return nil, serverError("Cannot find default execution context")
	}
	var details map[string]any
	_ = ec.onLoop(func(c *browser.Context) {
		if _, err := goja.Compile(p.SourceURL, p.Expression, false); err != nil {
			details = ec.exceptionDetails(err)
		}
	})
	if details != nil {
		return map[string]any{"exceptionDetails": details}, nil
	}
	if !p.PersistScript {
		return map[string]any{}, nil
	}
	id := randomID()
	t.mu.Lock()
	compiledScripts.m[id] = p.Expression
	t.mu.Unlock()
	return map[string]any{"scriptId": id}, nil
}

func runtimeRunScript(r *request) (any, error) {
	var p struct {
		ScriptID           string
		ExecutionContextID int64
		ObjectGroup        string
		ReturnByValue      bool
		AwaitPromise       bool
	}
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	t := r.s.target
	t.mu.Lock()
	src, ok := compiledScripts.m[p.ScriptID]
	t.mu.Unlock()
	if !ok {
		return nil, serverError("No script with given id")
	}
	ec, err := resolveExec(t, p.ExecutionContextID, "")
	if err != nil {
		return nil, err
	}
	if ec == nil {
		_ = t.page.Do(func(c *browser.Context) { ec = t.defaultExec(c) })
	}
	if ec == nil {
		return nil, serverError("Cannot find default execution context")
	}
	o := evalOpts{byValue: p.ReturnByValue, awaitPromise: p.AwaitPromise, group: p.ObjectGroup}
	if err := ec.onLoop(func(c *browser.Context) {
		v, err := c.Evaluate(src)
		ec.finishEval(r, v, err, o)
	}); err != nil {
		return nil, err
	}
	return nil, errAsync
}
