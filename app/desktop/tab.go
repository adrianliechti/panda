package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image/png"
	"net/http"
	"time"

	"github.com/adrianliechti/scout/app/internal/engine"
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/devtools"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// Each socket owns one tab. Switching tabs leaves the page, history and
// inspector alive. Closing the tab or losing the window closes the socket.
func serveTab(parent context.Context, b *browser.Browser, w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(2 << 20)
	ctx, cancel := context.WithCancel(parent)
	defer cancel()

	var open input
	if wsjson.Read(ctx, conn, &open) != nil || open.Type != "open" || !open.validSize() {
		return
	}
	v := &view{ctx: ctx, cancel: cancel, events: make(chan event, 64), frames: make(chan []byte), painted: make(chan struct{}, 1)}
	go v.write(conn)
	tab := engine.NewTab(b, v, open.Width, open.Height, open.Scale, open.Text)
	defer tab.Close()
	for {
		var in input
		if wsjson.Read(ctx, conn, &in) != nil {
			return
		}
		if in.Type == "painted" {
			select {
			case v.painted <- struct{}{}:
			default:
			}
			continue
		}
		in.apply(tab)
	}
}

type input struct {
	Type, Text           string
	Width, Height, Scale float64
	Mouse                browser.MouseInit
	Key                  browser.KeyInit
	Seq                  uint64
	Hidden, Scroll       bool
}

func (in input) validSize() bool {
	return in.Width >= 1 && in.Width <= 8192 && in.Height >= 1 && in.Height <= 8192 &&
		in.Scale > 0 && in.Scale <= 4 && in.Width*in.Height*in.Scale*in.Scale <= 32<<20
}

func (in input) apply(t *engine.Tab) {
	m := in.Mouse
	switch in.Type {
	case "resize":
		if in.validSize() {
			t.Resize(in.Width, in.Height, in.Scale)
		}
	case "hidden":
		t.SetHidden(in.Hidden)
	case "navigate":
		t.Navigate(in.Text)
	case "home":
		t.Home()
	case "back":
		t.Back()
	case "forward":
		t.Forward()
	case "reload":
		t.Reload()
	case "stop":
		t.Stop()
	case "move":
		t.MouseMove(m.X, m.Y, m.Buttons)
	case "down":
		t.MouseDown(m.X, m.Y, m.Button, m.ClickCount, m.Modifiers)
	case "up":
		t.MouseUp(m.X, m.Y, m.Button, m.ClickCount, m.Modifiers)
	case "wheel":
		t.Wheel(m.X, m.Y, m.DeltaX, m.DeltaY, in.Scroll)
	case "scroll":
		t.ScrollTo(m.X, m.Y, in.Seq)
	case "keydown", "keyup":
		t.Key(in.Type == "keydown", in.Key)
	case "insert":
		t.InsertText(in.Text)
	case "copy":
		t.Copy()
	case "selectAll":
		t.SelectAll()
	case "connect":
		t.DevToolsConnect()
	case "devtools":
		t.DevToolsSend(in.Text)
	case "disconnect":
		t.DevToolsDisconnect()
	}
}

type view struct {
	ctx     context.Context
	cancel  context.CancelFunc
	events  chan event
	frames  chan []byte
	painted chan struct{}
}

type event struct {
	Type string
	Data any
}

// Keep at most one frame in flight and one waiting on the painter. The
// page loop can still send events while the window applies a large frame.
// Frames are deltas, so dropping a frame would corrupt subsequent ones.
func (v *view) write(conn *websocket.Conn) {
	defer v.cancel()
	frames := v.frames
	for {
		select {
		case <-v.ctx.Done():
			return
		case <-v.painted:
			frames = v.frames
			continue
		case frame := <-frames:
			ctx, cancel := context.WithTimeout(v.ctx, 10*time.Second)
			err := conn.Write(ctx, websocket.MessageBinary, frame)
			cancel()
			if err != nil {
				return
			}
			frames = nil
		case msg := <-v.events:
			ctx, cancel := context.WithTimeout(v.ctx, 10*time.Second)
			err := wsjson.Write(ctx, conn, msg)
			cancel()
			if err != nil {
				return
			}
		}
	}
}

// Callbacks on Scout's page loop must never wait on the network.
func (v *view) send(kind string, data any) {
	select {
	case v.events <- event{kind, data}:
	default:
		v.cancel()
	}
}

func (v *view) ShowFrame(f browser.CompositorFrame, s engine.ScrollState) {
	packet, err := encodeFrame(f, s)
	if err != nil {
		v.cancel()
		return
	}
	select {
	case v.frames <- packet:
	case <-v.ctx.Done():
	}
}

func (v *view) ShowLocation(loc engine.Location) {
	var icon string
	if loc.Icon != nil {
		var buf bytes.Buffer
		if png.Encode(&buf, loc.Icon) == nil {
			icon = "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
		}
	}
	v.send("location", struct {
		URL, Title, Icon       string
		Back, Forward, Loading bool
	}{loc.URL, loc.Title, icon, loc.CanGoBack, loc.CanGoForward, loc.Loading})
}

func (v *view) ShowHover(cursor, link string) {
	v.send("hover", struct{ Cursor, Link string }{cursor, link})
}

func (v *view) OpenTab(url string)                  { v.send("open", url) }
func (v *view) SetClipboard(text string)            { v.send("clipboard", text) }
func (v *view) DevToolsMessages(batch []byte)       { v.send("devtools", json.RawMessage(batch)) }
func (v *view) ShowHighlight(h *devtools.Highlight) { v.send("highlight", h) }
func (v *view) ShowInspectMode(on bool)             { v.send("picking", on) }
