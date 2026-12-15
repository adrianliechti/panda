package browser

import (
	"errors"
	"fmt"
	"regexp"
	"unicode/utf16"

	"github.com/dop251/goja"
)

func toUTF16(s string) []uint16 { return utf16.Encode([]rune(s)) }

func fromUTF16(u []uint16) string { return string(utf16.Decode(u)) }

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

func toError(r any) error {
	switch v := r.(type) {
	case error:
		return v
	case *goja.Object:
		if m := v.Get("message"); m != nil {
			return errors.New(m.String())
		}
		return errors.New(v.String())
	case goja.Value:
		return errors.New(v.String())
	}
	return fmt.Errorf("%v", r)
}

func (c *Context) resolvedPromise(v goja.Value) goja.Value {
	p, resolve, _ := c.vm.NewPromise()
	_ = resolve(v)
	return c.vm.ToValue(p)
}

func (c *Context) rejectedPromise(v goja.Value) goja.Value {
	p, _, reject := c.vm.NewPromise()
	_ = reject(v)
	return c.vm.ToValue(p)
}

func mustRe(s string) *regexp.Regexp { return regexp.MustCompile(s) }
