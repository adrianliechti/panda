package browser

import "github.com/dop251/goja"

// storageQuota is the per-origin Web Storage quota, in UTF-16 code units
// of the stored values.
const storageQuota = 5 * 1024 * 1024

// storageQuotaExceeded reports whether setting k to v would take the
// area's values over the quota.
func storageQuotaExceeded(a *storageArea, k, v string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := utf16Len(v)
	if n > storageQuota {
		return true
	}
	for key, val := range a.items {
		if key != k {
			n += utf16Len(val)
			if n > storageQuota {
				return true
			}
		}
	}
	return false
}

// installNavNatives adds helpers for navapis.js.
func (c *Context) installNavNatives(n *goja.Object) {
	vm := c.vm
	// nativeFn(fn) wraps a JS function in a native one (its source text is
	// "[native code]", like the platform's own functions).
	_ = n.Set("nativeFn", func(call goja.FunctionCall) goja.Value {
		fn, ok := goja.AssertFunction(call.Argument(0))
		if !ok {
			c.throwType("nativeFn: not a function")
		}
		return vm.ToValue(func(call goja.FunctionCall) goja.Value {
			v, err := fn(call.This, call.Arguments...)
			if err != nil {
				panic(err)
			}
			return v
		})
	})
}
