package js

// Iterator prototypes, array/string iterators and iterator helpers.

const (
	iterKindKeys = iota
	iterKindValues
	iterKindEntries
)

type arrayIterState struct {
	obj   Value
	kind  int
	index int
	done  bool
}

func (r *Runtime) initIterators() {
	r.iteratorProto = r.newObjectProto(r.objectProto, classObject)
	ip := r.iteratorProto
	r.defineFuncSym(ip, symIterator, "[Symbol.iterator]", 0, func(r *Runtime, this Value, args []Value) Value {
		return this
	})
	r.asyncIteratorProto = r.newObjectProto(r.objectProto, classObject)
	r.defineFuncSym(r.asyncIteratorProto, symAsyncIterator, "[Symbol.asyncIterator]", 0, func(r *Runtime, this Value, args []Value) Value {
		return this
	})
	// %ArrayIteratorPrototype%
	aip := r.newObjectProto(ip, classObject)
	r.arrayIteratorProto = aip
	r.arrayIterNext = r.defineFunc(aip, "next", 0, func(r *Runtime, this Value, args []Value) Value {
		if this.k != KindObject {
			panic(r.newTypeError("not an Array Iterator"))
		}
		st, ok := this.obj().internal.(*arrayIterState)
		if !ok || this.obj().class != classIterator {
			panic(r.newTypeError("not an Array Iterator"))
		}
		if st.done {
			return objVal(r.createIterResult(Undefined, true))
		}
		o := st.obj.obj()
		var n int
		if o.class == classTypedArray {
			ta := o.internal.(*typedArray)
			if ta.isOutOfBounds(r) {
				panic(r.newTypeError("TypedArray is detached or out of bounds"))
			}
			n = ta.length(r)
		} else {
			n = int(r.toLength(r.get(o, atomLength, st.obj)))
		}
		if st.index >= n {
			st.done = true
			return objVal(r.createIterResult(Undefined, true))
		}
		i := st.index
		st.index++
		switch st.kind {
		case iterKindKeys:
			return objVal(r.createIterResult(Number(float64(i)), false))
		case iterKindValues:
			return objVal(r.createIterResult(r.get(o, r.indexKey(uint32(i)), st.obj), false))
		}
		v := r.get(o, r.indexKey(uint32(i)), st.obj)
		return objVal(r.createIterResult(objVal(r.newArrayFrom([]Value{Number(float64(i)), v})), false))
	})
	r.setOwn(aip, symToStringTag, StringValue("Array Iterator"), propConfigurable)

	// %AsyncFromSyncIteratorPrototype%
	afs := r.newObjectProto(r.asyncIteratorProto, classObject)
	r.asyncFromSyncIteratorProto = afs
	afsMethod := func(name string, mode int) {
		r.defineFunc(afs, name, 1, func(r *Runtime, this Value, args []Value) Value {
			cap := r.newNativeCapability()
			it := this.obj().internal.(*iterRecord)
			var res Value
			exc := r.tryCall(func() {
				iter := objVal(it.iter)
				switch mode {
				case resumeNext:
					if len(args) > 0 {
						res = r.call(it.next, iter, args[0])
					} else {
						res = r.call(it.next, iter)
					}
				case resumeReturn:
					m := r.getMethod(iter, atomReturn)
					if m.k == KindUndefined {
						res = objVal(r.createIterResult(arg(args, 0), true))
						return
					}
					if len(args) > 0 {
						res = r.call(m, iter, args[0])
					} else {
						res = r.call(m, iter)
					}
				case resumeThrow:
					m := r.getMethod(iter, atomThrow)
					if m.k == KindUndefined {
						r.iteratorClose(it)
						panic(r.newTypeError("iterator does not have a throw method"))
					}
					res = r.call(m, iter, arg(args, 0))
				}
				if res.k != KindObject {
					panic(r.newTypeError("iterator result is not an object"))
				}
			})
			if exc != nil {
				cap.doReject(r, exc.val)
				return cap.promise
			}
			r.asyncFromSyncContinuation(res.obj(), cap, it, mode != resumeReturn)
			return cap.promise
		})
	}
	afsMethod("next", resumeNext)
	afsMethod("return", resumeReturn)
	afsMethod("throw", resumeThrow)

	// Iterator constructor
	ctor := r.newNativeCtor("Iterator", 0, nil, func(r *Runtime, args []Value, nt *Object) Value {
		if nt == nil || nt == r.iteratorCtorObj() {
			panic(r.newTypeError("Iterator cannot be constructed directly"))
		}
		return objVal(r.ordinaryCreateFromConstructor(nt, r.iteratorProto, classObject))
	}, ip)
	r.setOwn(r.global, r.atoms.internGo("Iterator"), objVal(ctor), propHidden)
	r.defineGetter(ip, symToStringTag, "[Symbol.toStringTag]", func(r *Runtime, this Value, args []Value) Value {
		return StringValue("Iterator")
	}, func(r *Runtime, this Value, args []Value) Value {
		if this.k != KindObject {
			panic(r.newTypeError("not an object"))
		}
		if this.obj() == r.iteratorProto {
			panic(r.newTypeError("cannot set toStringTag on Iterator.prototype"))
		}
		r.createDataPropertyOrThrow(this.obj(), symToStringTag, arg(args, 0))
		return Undefined
	})
}

func (r *Runtime) iteratorCtorObj() *Object {
	v := r.get(r.iteratorProto, atomConstructor, objVal(r.iteratorProto))
	if v.k == KindObject {
		return v.obj()
	}
	return nil
}

// asyncFromSyncContinuation implements §27.1.6.4 AsyncFromSyncIteratorContinuation.
func (r *Runtime) asyncFromSyncContinuation(result *Object, cap *promiseCapability, it *iterRecord, closeOnRejection bool) {
	var done bool
	var value Value
	var vp *Object
	exc := r.tryCall(func() {
		done = toBoolean(r.get(result, atomDone, objVal(result)))
		value = r.get(result, atomValue, objVal(result))
		vp = r.promiseResolveIntrinsic(value)
	})
	if exc != nil {
		if !done && closeOnRejection && vp == nil {
			// value retrieval failed: close the iterator only when the
			// promise resolution failed
		}
		cap.doReject(r, exc.val)
		return
	}
	r.performPromiseThenNative(vp, func(v Value) Value {
		cap.doResolve(r, objVal(r.createIterResult(v, done)))
		return Undefined
	}, func(e Value) Value {
		if !done && closeOnRejection {
			r.iteratorCloseQuiet(it)
		}
		cap.doReject(r, e)
		return Undefined
	})
}

// createAsyncFromSyncIterator implements §27.1.6.1.
func (r *Runtime) createAsyncFromSyncIterator(sync *iterRecord) *iterRecord {
	o := r.newObjectProto(r.asyncFromSyncIteratorProto, classAsyncFromSyncIterator)
	o.internal = sync
	next := r.get(r.asyncFromSyncIteratorProto, atomNext, objVal(o))
	return &iterRecord{iter: o, next: next}
}

// newArrayIterator implements §23.1.5.1 CreateArrayIterator.
func (r *Runtime) newArrayIterator(obj Value, kind int) *Object {
	o := r.newObjectProto(r.arrayIteratorProto, classIterator)
	o.internal = &arrayIterState{obj: obj, kind: kind}
	return o
}

// ---------------------------------------------------------------------------
// Iterator helpers (§27.1.3.2)

type iterHelper struct {
	underlying *iterRecord
	next       func() (Value, bool) // returns value, done
	done       bool
	running    bool
}

func (r *Runtime) initIteratorHelpers() {
	ip := r.iteratorProto
	hp := r.newObjectProto(ip, classObject)
	r.iteratorHelperProto = hp
	r.setOwn(hp, symToStringTag, StringValue("Iterator Helper"), propConfigurable)
	thisHelper := func(v Value) *iterHelper {
		if v.k == KindObject {
			if h, ok := v.obj().internal.(*iterHelper); ok {
				return h
			}
		}
		panic(r.newTypeError("not an Iterator Helper"))
	}
	r.defineFunc(hp, "next", 0, func(r *Runtime, this Value, args []Value) Value {
		h := thisHelper(this)
		if h.running {
			panic(r.newTypeError("iterator helper is already running"))
		}
		if h.done {
			return objVal(r.createIterResult(Undefined, true))
		}
		h.running = true
		var v Value
		var done bool
		exc := r.tryCall(func() { v, done = h.next() })
		h.running = false
		if exc != nil {
			h.done = true
			panic(exc)
		}
		if done {
			h.done = true
			return objVal(r.createIterResult(Undefined, true))
		}
		return objVal(r.createIterResult(v, false))
	})
	r.defineFunc(hp, "return", 0, func(r *Runtime, this Value, args []Value) Value {
		h := thisHelper(this)
		if h.running {
			panic(r.newTypeError("iterator helper is already running"))
		}
		if !h.done {
			h.done = true
			r.iteratorClose(h.underlying)
		}
		return objVal(r.createIterResult(Undefined, true))
	})
	getDirect := func(this Value) *iterRecord {
		if this.k != KindObject {
			panic(r.newTypeError("Iterator helper called on non-object"))
		}
		return &iterRecord{iter: this.obj(), next: r.get(this.obj(), atomNext, this)}
	}
	newHelper := func(u *iterRecord, next func() (Value, bool)) Value {
		o := r.newObjectProto(hp, classIterator)
		o.internal = &iterHelper{underlying: u, next: next}
		return objVal(o)
	}
	checkFn := func(this Value, f Value) {
		if this.k != KindObject {
			panic(r.newTypeError("Iterator helper called on non-object"))
		}
		if !f.isCallable() {
			panic(r.newTypeError("callback is not a function"))
		}
	}
	callClose := func(u *iterRecord, f Value, args ...Value) (res Value) {
		if exc := r.tryCall(func() { res = r.call(f, Undefined, args...) }); exc != nil {
			r.iteratorCloseQuiet(u)
			panic(exc)
		}
		return
	}
	r.defineFunc(ip, "map", 1, func(r *Runtime, this Value, args []Value) Value {
		f := arg(args, 0)
		checkFn(this, f)
		u := getDirect(this)
		n := 0
		return newHelper(u, func() (Value, bool) {
			v, ok := r.iterStep(u)
			if !ok {
				return Undefined, true
			}
			res := callClose(u, f, v, Number(float64(n)))
			n++
			return res, false
		})
	})
	r.defineFunc(ip, "filter", 1, func(r *Runtime, this Value, args []Value) Value {
		f := arg(args, 0)
		checkFn(this, f)
		u := getDirect(this)
		n := 0
		return newHelper(u, func() (Value, bool) {
			for {
				v, ok := r.iterStep(u)
				if !ok {
					return Undefined, true
				}
				res := callClose(u, f, v, Number(float64(n)))
				n++
				if toBoolean(res) {
					return v, false
				}
			}
		})
	})
	limitArg := func(this Value, v Value) float64 {
		if this.k != KindObject {
			panic(r.newTypeError("Iterator helper called on non-object"))
		}
		n := r.toNumber(v)
		if n != n {
			panic(r.newRangeError("invalid limit"))
		}
		l := r.toIntegerOrInfinity(Number(n))
		if l < 0 {
			panic(r.newRangeError("invalid limit"))
		}
		return l
	}
	r.defineFunc(ip, "take", 1, func(r *Runtime, this Value, args []Value) Value {
		limit := limitArg(this, arg(args, 0))
		u := getDirect(this)
		remaining := limit
		return newHelper(u, func() (Value, bool) {
			if remaining == 0 {
				r.iteratorClose(u)
				return Undefined, true
			}
			if remaining != posInf {
				remaining--
			}
			v, ok := r.iterStep(u)
			if !ok {
				return Undefined, true
			}
			return v, false
		})
	})
	r.defineFunc(ip, "drop", 1, func(r *Runtime, this Value, args []Value) Value {
		limit := limitArg(this, arg(args, 0))
		u := getDirect(this)
		remaining := limit
		return newHelper(u, func() (Value, bool) {
			for remaining > 0 {
				if remaining != posInf {
					remaining--
				}
				if _, ok := r.iterStep(u); !ok {
					return Undefined, true
				}
			}
			v, ok := r.iterStep(u)
			if !ok {
				return Undefined, true
			}
			return v, false
		})
	})
	r.defineFunc(ip, "flatMap", 1, func(r *Runtime, this Value, args []Value) Value {
		f := arg(args, 0)
		checkFn(this, f)
		u := getDirect(this)
		n := 0
		var inner *iterRecord
		return newHelper(u, func() (Value, bool) {
			for {
				if inner != nil {
					var v Value
					var ok bool
					if exc := r.tryCall(func() { v, ok = r.iterStep(inner) }); exc != nil {
						r.iteratorCloseQuiet(u)
						panic(exc)
					}
					if ok {
						return v, false
					}
					inner = nil
				}
				v, ok := r.iterStep(u)
				if !ok {
					return Undefined, true
				}
				mapped := callClose(u, f, v, Number(float64(n)))
				n++
				if exc := r.tryCall(func() { inner = r.getIteratorFlattenable(mapped) }); exc != nil {
					r.iteratorCloseQuiet(u)
					panic(exc)
				}
			}
		})
	})
	reduceLike := func(name string, body func(u *iterRecord, f Value, args []Value) Value) {
		r.defineFunc(ip, name, 1, func(r *Runtime, this Value, args []Value) Value {
			f := arg(args, 0)
			checkFn(this, f)
			return body(getDirect(this), f, args)
		})
	}
	reduceLike("forEach", func(u *iterRecord, f Value, args []Value) Value {
		n := 0
		for {
			v, ok := r.iterStep(u)
			if !ok {
				return Undefined
			}
			callClose(u, f, v, Number(float64(n)))
			n++
		}
	})
	reduceLike("some", func(u *iterRecord, f Value, args []Value) Value {
		n := 0
		for {
			v, ok := r.iterStep(u)
			if !ok {
				return False
			}
			if toBoolean(callClose(u, f, v, Number(float64(n)))) {
				r.iteratorClose(u)
				return True
			}
			n++
		}
	})
	reduceLike("every", func(u *iterRecord, f Value, args []Value) Value {
		n := 0
		for {
			v, ok := r.iterStep(u)
			if !ok {
				return True
			}
			if !toBoolean(callClose(u, f, v, Number(float64(n)))) {
				r.iteratorClose(u)
				return False
			}
			n++
		}
	})
	reduceLike("find", func(u *iterRecord, f Value, args []Value) Value {
		n := 0
		for {
			v, ok := r.iterStep(u)
			if !ok {
				return Undefined
			}
			if toBoolean(callClose(u, f, v, Number(float64(n)))) {
				r.iteratorClose(u)
				return v
			}
			n++
		}
	})
	reduceLike("reduce", func(u *iterRecord, f Value, args []Value) Value {
		n := 0
		var acc Value
		if len(args) > 1 {
			acc = args[1]
		} else {
			v, ok := r.iterStep(u)
			if !ok {
				panic(r.newTypeError("reduce of empty iterator with no initial value"))
			}
			acc = v
			n = 1
		}
		for {
			v, ok := r.iterStep(u)
			if !ok {
				return acc
			}
			acc = callClose(u, f, acc, v, Number(float64(n)))
			n++
		}
	})
	r.defineFunc(ip, "toArray", 0, func(r *Runtime, this Value, args []Value) Value {
		u := getDirect(this)
		var vals []Value
		for {
			v, ok := r.iterStep(u)
			if !ok {
				if vals == nil {
					vals = []Value{}
				}
				return objVal(r.newArrayFrom(vals))
			}
			vals = append(vals, v)
		}
	})
	// Iterator.from
	ctor := r.iteratorCtorObj()
	wp := r.newObjectProto(ip, classObject)
	r.wrapForValidIteratorProto = wp
	r.defineFunc(wp, "next", 0, func(r *Runtime, this Value, args []Value) Value {
		it := this.obj().internal.(*iterRecord)
		return r.call(it.next, objVal(it.iter))
	})
	r.defineFunc(wp, "return", 0, func(r *Runtime, this Value, args []Value) Value {
		it := this.obj().internal.(*iterRecord)
		m := r.getMethod(objVal(it.iter), atomReturn)
		if m.k == KindUndefined {
			return objVal(r.createIterResult(Undefined, true))
		}
		return r.call(m, objVal(it.iter))
	})
	r.defineFunc(ctor, "from", 1, func(r *Runtime, this Value, args []Value) Value {
		o := arg(args, 0)
		var it *iterRecord
		if o.k == KindString {
			it = r.getIterator(o, false)
		} else {
			it = r.getIteratorFlattenable(o)
		}
		r.materializeIter(it)
		if r.ordinaryHasInstance(objVal(ctor), objVal(it.iter)) {
			return objVal(it.iter)
		}
		w := r.newObjectProto(wp, classObject)
		w.internal = it
		return objVal(w)
	})
}

// getIteratorFlattenable implements §7.4.13 GetIteratorFlattenable.
func (r *Runtime) getIteratorFlattenable(v Value) *iterRecord {
	if v.k != KindObject {
		if v.k != KindString {
			panic(r.newTypeError("value is not an object"))
		}
	}
	m := r.getMethod(v, symIterator)
	var it Value
	if m.k == KindUndefined {
		it = v
	} else {
		it = r.call(m, v)
	}
	if it.k != KindObject {
		panic(r.newTypeError("iterator is not an object"))
	}
	return &iterRecord{iter: it.obj(), next: r.get(it.obj(), atomNext, it)}
}
