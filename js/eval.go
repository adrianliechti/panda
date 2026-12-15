package js

import (
	"fmt"
	"os"

	"panda/js/parser"
)

// compile compiles a parsed program for this runtime.
func (r *Runtime) compile(prog *parser.Program, src *sourceInfo, kind int, ev *evalContext) (*funcCode, error) {
	c := newCompiler(r, prog, src)
	fc, err := c.compileProgram(kind, ev)
	if err == nil && debugDisassemble {
		fmt.Fprintln(os.Stderr, fc.disassemble())
	}
	return fc, err
}

// runProgramCode runs compiled top-level code with the given this value.
func (r *Runtime) runProgramCode(fc *funcCode, this Value) Value {
	return r.runProgramWithCells(fc, this, nil)
}

func (r *Runtime) runProgramInst(fc *funcCode, ci *codeInst, this Value) Value {
	fnObj := r.newClosure(fc, ci, nil)
	c := fnObj.internal.(*closure)
	fr := r.newFrame(fnObj, c, this, nil, nil)
	v, _ := r.exec(fr)
	return v
}

func (r *Runtime) runProgramWithCells(fc *funcCode, this Value, cells []*Cell) Value {
	fnObj := r.newClosure(fc, newCodeInst(fc), cells)
	c := fnObj.internal.(*closure)
	fr := r.newFrame(fnObj, c, this, nil, nil)
	v, _ := r.exec(fr)
	return v
}

// evalCall implements a call through an identifier named eval: a direct
// eval when the callee is %eval% (§19.2.1.1 PerformEval), an ordinary call
// otherwise.
func (r *Runtime) evalCall(fr *frame, this, fn Value, args []Value, scopeIdx int) Value {
	if fn.k != KindObject || fn.obj() != r.evalFn {
		if fn.k != KindObject || fn.obj().flags&objCallable == 0 {
			panic(r.newTypeError("eval is not a function"))
		}
		return r.callObj(fn.obj(), this, args)
	}
	x := arg(args, 0)
	if x.k != KindString {
		return x
	}
	es := fr.code.evalScopes[scopeIdx]
	cells := make([]*Cell, len(es.vars))
	for i, ev := range es.vars {
		if ev.cap.fromCell {
			c := fr.cells[ev.cap.idx]
			if c == nil {
				c = &Cell{v: uninit}
				fr.cells[ev.cap.idx] = c
			}
			cells[i] = c
		} else {
			cells[i] = fr.clo.cells[ev.cap.idx]
		}
	}
	src := x.str().WTF8()
	prog, err := parser.Parse(src, parser.Options{
		File:               "<input>",
		Strict:             es.strict,
		AllowNewTarget:     es.allowNewTarget,
		AllowSuperProperty: es.allowSuperProp,
		AllowSuperCall:     es.allowSuperCall,
		InClassFieldInit:   es.inClassField,
	})
	if err != nil {
		panic(r.syntaxErrorFrom(err))
	}
	ctx := &evalContext{scope: es, cells: cells, direct: true}
	fc, err := r.compile(prog, &sourceInfo{file: "<input>", src: src}, progEval, ctx)
	if err != nil {
		panic(r.syntaxErrorFrom(err))
	}
	thisv := fr.this
	if fr.code.isArrow || thisv.k == kindUninit {
		thisv = Undefined
	}
	return r.runProgramWithCells(fc, thisv, cells)
}

// indirectEval implements the global eval function (§19.2.1).
func (r *Runtime) indirectEval(x Value) Value {
	if x.k != KindString {
		return x
	}
	src := x.str().WTF8()
	prog, err := parser.Parse(src, parser.Options{File: "<input>"})
	if err != nil {
		panic(r.syntaxErrorFrom(err))
	}
	fc, err := r.compile(prog, &sourceInfo{file: "<input>", src: src}, progEval, nil)
	if err != nil {
		panic(r.syntaxErrorFrom(err))
	}
	return r.runProgramCode(fc, r.globalThis())
}

// compileScript parses and compiles a script.
func (r *Runtime) compileScript(name, src string, strict bool) (*funcCode, error) {
	prog, err := parser.Parse(src, parser.Options{File: name, Strict: strict})
	if err != nil {
		return nil, r.syntaxErrorFrom(err)
	}
	fc, err := r.compile(prog, &sourceInfo{file: name, src: src}, progScript, nil)
	if err != nil {
		return nil, r.syntaxErrorFrom(err)
	}
	return fc, nil
}

// RunScript compiles and runs a script in the main realm, returning its
// completion value.
func (r *Runtime) RunScript(name, src string) (v Value, err error) {
	return r.Realm().RunScript(name, src)
}

// Eval runs src as a script and then drains the job queue.
func (r *Runtime) Eval(name, src string) (Value, error) {
	v, err := r.RunScript(name, src)
	if err != nil {
		return v, err
	}
	return v, r.RunJobs()
}
