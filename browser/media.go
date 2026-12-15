package browser

import (
	"github.com/dop251/goja"
	"golang.org/x/net/html"
)

// mediaTrackMutation runs the <track> insertion steps: when a track element
// becomes a child of a media element, media.js (N.trackInserted) honors the
// automatic text track selection and starts the track processing model, in
// a task as the HTML Standard's "await a stable state" allows.
func (c *Context) mediaTrackMutation(rec *mutationRecord) {
	t := rec.target
	if t == nil || t.Type != html.ElementNode || t.Namespace != "" || (t.Data != "video" && t.Data != "audio") {
		return
	}
	for _, n := range rec.added {
		if n.Type != html.ElementNode || n.Namespace != "" || n.Data != "track" {
			continue
		}
		media, track := t, n
		c.addTimer(c.vm.ToValue(func(goja.FunctionCall) goja.Value {
			if fn, ok := goja.AssertFunction(c.native.Get("trackInserted")); ok {
				if _, err := fn(goja.Undefined(), c.wrap(media), c.wrap(track)); err != nil {
					c.reportException(err)
				}
			}
			return goja.Undefined()
		}), 0, false, nil)
	}
}
