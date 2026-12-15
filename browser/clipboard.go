package browser

import (
	"sync"

	"github.com/dop251/goja"
)

// Browser-wide state behind the Permissions and Clipboard APIs: permission
// states set by the embedder (e.g. a test runner or CDP's
// Browser.grantPermissions) and the system clipboard's text.
type browserShared struct {
	mu        sync.Mutex
	perms     map[string]string
	clipboard string
}

var sharedState sync.Map // *Browser -> *browserShared

func (b *Browser) shared() *browserShared {
	if v, ok := sharedState.Load(b); ok {
		return v.(*browserShared)
	}
	v, _ := sharedState.LoadOrStore(b, &browserShared{perms: map[string]string{}})
	return v.(*browserShared)
}

// SetPermission sets the state ("granted", "denied" or "prompt") reported
// for the permission name (e.g. "clipboard-read") in every page.
func (b *Browser) SetPermission(name, state string) {
	s := b.shared()
	s.mu.Lock()
	s.perms[name] = state
	s.mu.Unlock()
}

// ClearPermissions resets every permission to its default ("prompt").
func (b *Browser) ClearPermissions() {
	s := b.shared()
	s.mu.Lock()
	s.perms = map[string]string{}
	s.mu.Unlock()
}

// PermissionState returns the state of the permission name.
func (b *Browser) PermissionState(name string) string {
	s := b.shared()
	s.mu.Lock()
	defer s.mu.Unlock()
	if st, ok := s.perms[name]; ok {
		return st
	}
	return "prompt"
}

// Clipboard returns the text on the browser's clipboard.
func (b *Browser) Clipboard() string {
	s := b.shared()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.clipboard
}

// SetClipboard replaces the text on the browser's clipboard.
func (b *Browser) SetClipboard(text string) {
	s := b.shared()
	s.mu.Lock()
	s.clipboard = text
	s.mu.Unlock()
}

// installClipboardNatives provides N.permissionState(name),
// N.clipboardRead() and N.clipboardWrite(text) for clipboard.js.
func (c *Context) installClipboardNatives(n *goja.Object) {
	vm := c.vm
	b := c.page.b
	_ = n.Set("permissionState", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(b.PermissionState(argString(call, 0)))
	})
	_ = n.Set("clipboardRead", func(goja.FunctionCall) goja.Value { return vm.ToValue(b.Clipboard()) })
	_ = n.Set("clipboardWrite", func(call goja.FunctionCall) goja.Value {
		b.SetClipboard(argString(call, 0))
		return goja.Undefined()
	})
}
