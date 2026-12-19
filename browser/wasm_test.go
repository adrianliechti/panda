package browser

import (
	"strings"
	"testing"
	"time"
)

// add.wasm: (func (export "add") (param i32 i32) (result i32) local.get 0 local.get 1 i32.add)
const wasmAddBytes = `new Uint8Array([0,97,115,109,1,0,0,0,1,7,1,96,2,127,127,1,127,3,2,1,0,7,7,1,3,97,100,100,0,0,10,9,1,7,0,32,0,32,1,106,11])`

// wasmImportsBytes imports a function, memory, i64 global and funcref table
// from "env" and exports functions using them (testdata in wasm_test.go's
// history: imports.wat).
const wasmImportsBytes = `new Uint8Array([0,97,115,109,1,0,0,0,1,52,10,96,0,1,127,96,3,127,126,124,1,127,96,1,127,1,127,96,2,127,127,0,96,0,0,96,2,127,127,1,127,96,1,111,1,111,96,0,2,127,126,96,2,126,126,1,126,96,1,125,1,125,2,42,4,3,101,110,118,3,108,111,103,0,1,3,101,110,118,3,109,101,109,2,1,1,10,3,101,110,118,1,103,3,126,1,3,101,110,118,1,116,1,112,0,2,3,14,13,2,3,2,4,4,5,0,2,6,7,8,9,2,7,89,12,7,99,97,108,108,76,111,103,0,1,5,115,116,111,114,101,0,2,4,103,114,111,119,0,3,4,105,110,99,71,0,4,4,116,114,97,112,0,5,3,100,105,118,0,6,9,99,97,108,108,84,97,98,108,101,0,8,2,105,100,0,9,4,112,97,105,114,0,10,5,97,100,100,54,52,0,11,2,102,108,0,12,3,114,101,99,0,13,9,7,1,0,65,0,11,1,7,10,106,13,17,0,32,0,66,123,68,0,0,0,0,0,0,248,63,16,0,11,9,0,32,0,32,1,54,2,0,11,6,0,32,0,64,0,11,9,0,35,0,66,1,124,36,0,11,3,0,0,11,7,0,32,0,32,1,109,11,4,0,65,7,11,7,0,32,0,17,0,0,11,4,0,32,0,11,6,0,65,1,66,2,11,7,0,32,0,32,1,124,11,4,0,32,0,11,9,0,32,0,65,1,106,16,13,11])`

// wasmExportsBytes exports a memory twice, a global, an externref table, a
// function twice; its start function stores 77 at 0; a custom section
// "meta" holds "abc".
const wasmExportsBytes = `new Uint8Array([0,97,115,109,1,0,0,0,1,8,2,96,0,1,127,96,0,0,3,4,3,0,0,1,4,4,1,111,0,1,5,3,1,0,1,6,6,1,127,0,65,5,11,7,48,7,6,109,101,109,111,114,121,2,0,4,109,101,109,50,2,0,1,107,3,0,3,116,97,98,1,0,1,102,0,0,2,102,50,0,0,9,115,116,97,114,116,95,114,97,110,0,1,8,1,2,10,25,3,4,0,65,1,11,7,0,65,0,40,2,0,11,10,0,65,0,65,205,0,54,2,0,11,11,8,1,0,65,16,11,2,104,105,0,8,4,109,101,116,97,97,98,99])`

// wasmJSPIBytes imports "wait" (i32 -> i32) and "note" (i32), and exports
// run(x) = note(x), wait(x) + wait(10).
const wasmJSPIBytes = `new Uint8Array([0,97,115,109,1,0,0,0,1,10,2,96,1,127,1,127,96,1,127,0,2,23,2,3,101,110,118,4,119,97,105,116,0,0,3,101,110,118,4,110,111,116,101,0,1,3,2,1,0,7,7,1,3,114,117,110,0,2,10,17,1,15,0,32,0,16,1,32,0,16,0,65,10,16,0,106,11])`

// TestWebAssemblyJSPI suspends a promising export on the promises of a
// Suspending import, with other calls interleaved.
func TestWebAssemblyJSPI(t *testing.T) {
	p := fingerprintPage(t, Options{UserAgent: chromeMacUA})
	if g := await(t, p, `(async () => {
		const notes = [];
		const env = {
			wait: new WebAssembly.Suspending(async (x) => { await new Promise((r) => setTimeout(r, 5)); return x * 2; }),
			note: (x) => notes.push(x),
		};
		const { instance } = await WebAssembly.instantiate(`+wasmJSPIBytes+`, { env });
		const run = WebAssembly.promising(instance.exports.run);
		const a = run(1), b = run(2);
		const out = [a instanceof Promise, notes.join('/')];
		out.push((await Promise.all([a, b])).join('/'));
		try { instance.exports.run(3); } catch (e) { out.push(e instanceof WebAssembly.SuspendError); }
		env.wait = new WebAssembly.Suspending((x) => x + 1); // no promise: no suspension
		const sync = await WebAssembly.instantiate(`+wasmJSPIBytes+`, { env });
		out.push(await WebAssembly.promising(sync.instance.exports.run)(1), sync.instance.exports.run(1));
		return out.join();
	})()`); g != "true,1/2,22/24,true,13,13" {
		t.Errorf("JSPI: %s", g)
	}
}

// TestWebAssembly runs modules through the JavaScript API: imports of each
// kind, calls both ways, memory growth, traps, and the namespace's shape.
func TestWebAssembly(t *testing.T) {
	p := fingerprintPage(t, Options{UserAgent: chromeMacUA})
	expectEval(t, p, [][2]string{
		{`typeof WebAssembly + Object.prototype.toString.call(WebAssembly)`, "object[object WebAssembly]"},
		{`Object.keys(WebAssembly).join()`, "compile,validate,instantiate,compileStreaming,instantiateStreaming,promising"},
		{`WebAssembly.validate(` + wasmAddBytes + `) + ' ' + WebAssembly.validate(new Uint8Array([1,2,3]))`, "true false"},
		{`(() => { const i = new WebAssembly.Instance(new WebAssembly.Module(` + wasmAddBytes + `)); return [i.exports.add(2, 40), i.exports.add.name, i.exports.add.length, Object.isFrozen(i.exports)].join(); })()`, "42,0,2,true"},
		{`(() => { try { new WebAssembly.Module(new Uint8Array([1,2,3])); } catch (e) { return e instanceof WebAssembly.CompileError && e.message.startsWith('WebAssembly.Module(): '); } })()`, "true"},
		{`(() => { try { WebAssembly.Module(new Uint8Array(0)); } catch (e) { return e.message; } })()`, "WebAssembly.Module must be invoked with 'new'"},
		{`WebAssembly.RuntimeError('x') instanceof WebAssembly.RuntimeError && Object.getPrototypeOf(WebAssembly.LinkError) === Error && new WebAssembly.LinkError('m').name`, "LinkError"},
		// imports, calls both ways
		{`(() => {
			const mem = new WebAssembly.Memory({ initial: 1, maximum: 10 });
			const g = new WebAssembly.Global({ value: 'i64', mutable: true }, 41n);
			const t = new WebAssembly.Table({ element: 'anyfunc', initial: 2 });
			let seen;
			const env = { log: (a, b, c) => { seen = [a, typeof b, b, c]; return 99; }, mem, g, t };
			const e = new WebAssembly.Instance(new WebAssembly.Module(` + wasmImportsBytes + `), { env }).exports;
			const out = [e.callLog(3), seen.join(' ')];
			e.store(8, 0x01020304);
			out.push(new Uint8Array(mem.buffer)[8]);
			const before = mem.buffer;
			out.push(e.grow(1), before.byteLength, mem.buffer.byteLength, mem.grow(1), mem.buffer.byteLength);
			e.incG();
			out.push(g.value);
			out.push(t.get(0)(), t.get(1), e.callTable(0), t.get(0) === t.get(0));
			try { e.trap(); } catch (x) { out.push(x.constructor.name + ':' + x.message); }
			try { e.div(1, 0); } catch (x) { out.push(x.message); }
			try { e.callTable(1); } catch (x) { out.push(x.message); }
			const o = {};
			out.push(e.id(o) === o, e.id(null), e.id(undefined), e.pair().join('/'), e.add64(2n ** 62n, 2n ** 62n), e.fl(0.1));
			try { e.add64(1, 2); } catch (x) { out.push(x.constructor.name); }
			const boom = new Error('boom');
			env.log = () => { throw boom; };
			const e2 = new WebAssembly.Instance(new WebAssembly.Module(` + wasmImportsBytes + `), { env }).exports;
			try { e2.callLog(1); } catch (x) { out.push(x === boom); }
			try { e.rec(0); } catch (x) { out.push(x.constructor.name); }
			return out.join();
		})()`, "99,3 bigint -5 1.5,4,1,0,131072,2,196608,42,7,,7,true,RuntimeError:unreachable,divide by zero,null function or function signature mismatch,true,,,1/2,-9223372036854775808,0.10000000149011612,TypeError,true,RangeError"},
		// exports: identity, start function, custom sections
		{`(() => {
			const m = new WebAssembly.Module(` + wasmExportsBytes + `);
			const e = new WebAssembly.Instance(m).exports;
			return [e.memory === e.mem2, e.f === e.f2, e.start_ran(), e.k.value, e.k instanceof WebAssembly.Global, e.tab.get(0),
				new TextDecoder().decode(WebAssembly.Module.customSections(m, 'meta')[0]),
				WebAssembly.Module.exports(m).map((x) => x.kind).join('/'), new TextDecoder().decode(new Uint8Array(e.memory.buffer, 16, 2))].join();
		})()`, "true,true,77,5,true,,abc,memory/memory/global/table/function/function/function,hi"},
		// link errors
		{`(() => { try { new WebAssembly.Instance(new WebAssembly.Module(` + wasmImportsBytes + `), { env: {} }); } catch (e) { return e.constructor.name + ': ' + e.message; } })()`,
			`LinkError: WebAssembly.Instance(): Import #0 "env" "log": function import requires a callable`},
		{`(() => { try { new WebAssembly.Instance(new WebAssembly.Module(` + wasmImportsBytes + `)); } catch (e) { return e.message; } })()`,
			"WebAssembly.Instance(): Imports argument must be present and must be an object"},
	})
	for _, c := range [][2]string{
		{`WebAssembly.instantiate(` + wasmAddBytes + `).then(({ module, instance }) => [module instanceof WebAssembly.Module, instance.exports.add(1, 2)].join())`, "true,3"},
		{`WebAssembly.compile(` + wasmAddBytes + `).then((m) => WebAssembly.instantiate(m)).then((i) => i.exports.add(5, 5))`, "10"},
		{`WebAssembly.instantiateStreaming(new Response(` + wasmAddBytes + `, { headers: { 'content-type': 'application/wasm' } })).then((r) => r.instance.exports.add(20, 22))`, "42"},
		{`WebAssembly.compileStreaming(new Response(` + wasmAddBytes + `)).catch((e) => e.message)`, "WebAssembly.compileStreaming(): Incorrect response MIME type. Expected 'application/wasm'."},
		{`WebAssembly.compile(new Uint8Array([0, 97, 115, 109])).catch((e) => e.constructor.name)`, "CompileError"},
		{`(async () => { const m = await WebAssembly.compile(` + wasmAddBytes + `); const c = structuredClone(m); return new WebAssembly.Instance(c).exports.add(1, 1); })()`, "2"},
	} {
		if g := await(t, p, c[0]); g != c[1] {
			t.Errorf("%s = %q, want %q", c[0], g, c[1])
		}
	}
}

// wasmExceptionsBytes imports a tag (i32), WebAssembly.JSTag and a
// function js(i32); it exports a tag t (i32 f64), throw(x) of t, catchImp,
// catchAll, catchJS and rethrow around a call of js (try_table), legacy
// (try, catch, catch_all) and spin, a loop without end.
const wasmExceptionsBytes = `new Uint8Array([0,97,115,109,1,0,0,0,1,27,6,96,1,127,0,96,1,111,0,96,2,127,124,0,96,1,127,1,127,96,1,127,1,111,96,0,0,2,34,3,3,101,110,118,3,116,97,103,4,0,0,3,101,110,118,5,106,115,116,97,103,4,0,1,3,101,110,118,2,106,115,0,0,3,8,7,0,3,3,4,0,3,5,13,3,1,0,2,7,71,8,1,116,4,2,5,116,104,114,111,119,0,1,8,99,97,116,99,104,73,109,112,0,2,8,99,97,116,99,104,65,108,108,0,3,7,99,97,116,99,104,74,83,0,4,7,114,101,116,104,114,111,119,0,5,6,108,101,103,97,99,121,0,6,4,115,112,105,110,0,7,10,128,1,7,15,0,32,0,68,0,0,0,0,0,0,4,64,8,2,11,22,0,2,127,31,64,1,0,0,0,32,0,16,0,11,65,127,15,11,65,1,106,11,20,0,2,64,31,64,1,2,0,32,0,16,0,11,65,0,15,11,65,7,11,19,0,2,111,31,64,1,0,1,0,32,0,16,0,11,208,111,15,11,11,17,0,2,105,31,64,1,3,0,32,0,16,0,11,15,11,10,11,20,0,6,127,32,0,16,0,65,0,7,0,65,228,0,106,25,65,126,11,11,7,0,3,64,12,0,11,11])`

// TestWebAssemblyExceptions throws exceptions both ways between JavaScript
// and code: WebAssembly.Exception of a tag, other values through JSTag,
// rethrown with their identity; and stops a loop that never ends.
func TestWebAssemblyExceptions(t *testing.T) {
	p := fingerprintPage(t, Options{UserAgent: chromeMacUA, ScriptTimeout: 300 * time.Millisecond})
	if g := await(t, p, `(async () => {
		const imp = new WebAssembly.Tag({ parameters: ['i32'] });
		let mode = '';
		const boom = new Error('boom');
		const env = { tag: imp, jstag: WebAssembly.JSTag, js: (x) => {
			if (mode === 'exc') throw new WebAssembly.Exception(imp, [x]);
			if (mode === 'err') throw boom;
		} };
		const { instance } = await WebAssembly.instantiate(`+wasmExceptionsBytes+`, { env });
		const e = instance.exports;
		const out = [e.t instanceof WebAssembly.Tag, e.t === instance.exports.t];
		try { e.throw(5); } catch (x) { out.push(x instanceof WebAssembly.Exception, x.is(e.t), x.is(imp), x.getArg(e.t, 0), x.getArg(e.t, 1)); }
		mode = 'exc';
		out.push(e.catchImp(41), e.legacy(3));
		mode = 'err';
		out.push(e.catchAll(1), e.catchJS(1) === boom, e.legacy(3));
		try { e.rethrow(1); } catch (x) { out.push(x === boom); }
		mode = 'exc';
		try { e.rethrow(1); } catch (x) { out.push(x instanceof WebAssembly.Exception && x.getArg(imp, 0)); }
		mode = '';
		out.push(e.catchImp(1), e.legacy(3));
		return out.join();
	})()`); g != "true,true,true,true,false,5,2.5,42,103,7,true,-2,true,1,-1,0" {
		t.Errorf("exceptions: %s", g)
	}
	// a trap of code that JavaScript called is not the code's to catch
	if g := await(t, p, `(async () => {
		const add = new WebAssembly.Instance(new WebAssembly.Module(`+wasmAddBytes+`)).exports.add;
		const bad = new WebAssembly.Instance(new WebAssembly.Module(`+wasmImportsBytes+`), { env: {
			log: () => 0, mem: new WebAssembly.Memory({ initial: 1, maximum: 10 }), g: new WebAssembly.Global({ value: 'i64', mutable: true }, 0n),
			t: new WebAssembly.Table({ element: 'anyfunc', initial: 2 }) } }).exports;
		let trapErr;
		const env = { tag: new WebAssembly.Tag({ parameters: ['i32'] }), jstag: WebAssembly.JSTag, js: () => { try { bad.trap(); } catch (x) { trapErr = x; throw x; } } };
		const e = (await WebAssembly.instantiate(`+wasmExceptionsBytes+`, { env })).instance.exports;
		try { e.catchAll(1); return 'caught'; } catch (x) { return [x === trapErr, x instanceof WebAssembly.RuntimeError, add(1, 2)].join(); }
	})()`); g != "true,true,3" {
		t.Errorf("trap through JavaScript: %s", g)
	}
	// a loop that never ends stops at the script's deadline
	start := time.Now()
	g := eval(t, p, `new WebAssembly.Instance(new WebAssembly.Module(`+wasmExceptionsBytes+`), { env: {
		tag: new WebAssembly.Tag({ parameters: ['i32'] }), jstag: WebAssembly.JSTag, js() {} } }).exports.spin()`)
	if !strings.Contains(g, "deadline exceeded") || time.Since(start) > 5*time.Second {
		t.Errorf("spin: %s after %v", g, time.Since(start))
	}
	if g := eval(t, p, `1 + 1`); g != "2" {
		t.Errorf("after the interrupt: %s", g)
	}
}
