package browser

import (
	"context"
	"testing"
	"time"
)

// A pointer drag from a draggable element to one that accepts the drop runs
// the drag-and-drop events, with the data set in dragstart, and suppresses
// the pointer events after the drag starts.
func TestDragAndDrop(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := p.SetContent(ctx, `<body style="margin:0">
<div id=src draggable=true style="width:50px;height:50px">drag</div>
<div id=dst style="width:50px;height:50px">drop</div>
<script>
window.log = [];
const rec = (e) => {
  const dt = e.dataTransfer;
  let s = e.type + '@' + e.target.id;
  if (dt) s += ':' + dt.dropEffect + '/' + dt.effectAllowed + '/' + dt.getData('text');
  if (e.type === 'dragenter' || e.type === 'dragleave') s += '<' + (e.relatedTarget ? e.relatedTarget.id : 'null');
  log.push(s);
};
for (const t of ['dragstart', 'dragenter', 'dragleave', 'drop', 'dragend', 'pointercancel', 'mouseup', 'click']) document.addEventListener(t, rec);
src.addEventListener('dragstart', (e) => { e.dataTransfer.setData('text', 'hello'); e.dataTransfer.effectAllowed = 'copyMove'; });
dst.addEventListener('dragover', (e) => { e.preventDefault(); e.dataTransfer.dropEffect = 'move'; });
</script>`)
	if err != nil {
		t.Fatal(err)
	}
	_ = p.Do(func(c *Context) {
		c.MouseEvent("mouseMoved", MouseInit{X: 25, Y: 25})
		c.MouseEvent("mousePressed", MouseInit{X: 25, Y: 25, Button: 0, Buttons: 1, ClickCount: 1})
		c.MouseEvent("mouseMoved", MouseInit{X: 25, Y: 29, Buttons: 1}) // within the threshold
		c.MouseEvent("mouseMoved", MouseInit{X: 25, Y: 75, Buttons: 1})
		c.MouseEvent("mouseReleased", MouseInit{X: 25, Y: 75, Button: 0, ClickCount: 1})
	})
	// The data set in dragstart is protected in later events, but readable
	// in drop; dropEffect starts from effectAllowed in dragenter, and is the
	// drag operation in drop and dragend. The pointer stream ends with
	// pointercancel at the target of its last event.
	want := "dragstart@src:none/copyMove/hello|pointercancel@dst|dragenter@dst:copy/copyMove/<null|" +
		"drop@dst:move/copyMove/hello|dragend@src:move/copyMove/"
	if got := eval(t, p, `log.join('|')`); got != want {
		t.Errorf("events:\n got %s\nwant %s", got, want)
	}
}
