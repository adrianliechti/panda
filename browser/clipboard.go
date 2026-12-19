package browser

import (
	"sync"

	"github.com/adrianliechti/scout/js"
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
func (c *Context) installClipboardNatives(n *js.Object) {
	vm := c.realm
	b := c.page.b
	_ = n.Set("permissionState", newFn(vm, "permissionState", func(call *js.Call) (js.Value, error) {
		return js.Str(b.PermissionState(call.String(0))), nil
	}))
	_ = n.Set("clipboardRead", newFn(vm, "clipboardRead", func(*js.Call) (js.Value, error) { return js.Str(b.Clipboard()), nil }))
	_ = n.Set("clipboardWrite", newFn(vm, "clipboardWrite", func(call *js.Call) (js.Value, error) {
		b.SetClipboard(call.String(0))
		return js.Undefined, nil
	}))
}
