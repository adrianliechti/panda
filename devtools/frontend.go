package devtools

import (
	"context"
	"embed"
	"net/http"
	"strings"
	"sync"

	"github.com/coder/websocket"
)

//go:embed frontend
var files embed.FS

// The frontend's scripts, in the order they run.
var scripts = []string{"core.js", "objects.js", "elements.js", "console.js", "network.js", "application.js", "main.js"}

var (
	frontendOnce sync.Once
	frontendHTML string
)

// FrontendHTML returns the frontend: an HTML document, with its styles and
// scripts, that a web view shows. It talks to the Inspector through the
// host. In a WKWebView, it posts its messages (JSON strings) to the
// "devtools" script message handler, and the host gives it the Inspector's
// by calling DevTools.receive(messages) with the arrays Options.Send gets.
// Elsewhere it connects to the WebSocket "ws" next to its URL (Handler).
func FrontendHTML() string {
	frontendOnce.Do(func() {
		page, _ := files.ReadFile("frontend/index.html")
		css, _ := files.ReadFile("frontend/devtools.css")
		var js strings.Builder
		for _, name := range scripts {
			b, _ := files.ReadFile("frontend/" + name)
			js.WriteString("// " + name + "\n")
			js.Write(b)
			js.WriteString("\n")
		}
		frontendHTML = strings.NewReplacer(
			"<!--style-->", "<style>\n"+string(css)+"</style>",
			"<!--script-->", "<script>\n"+js.String()+"</script>",
		).Replace(string(page))
	})
	return frontendHTML
}

// Handler serves the frontend for in at its root, and its WebSocket at
// "ws". It accepts WebSocket connections from pages of its own origin
// only; serve it on a loopback address: whoever reaches it can run script
// in the page.
func Handler(in *Inspector) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" && !strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(FrontendHTML()))
	})
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		ws.SetReadLimit(64 << 20)
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		out := make(chan []byte, 64)
		f := in.Connect(func(batch []byte) {
			select {
			case out <- batch:
			case <-ctx.Done():
			}
		})
		defer f.Close()
		go func() {
			defer cancel()
			for {
				select {
				case b := <-out:
					if ws.Write(ctx, websocket.MessageText, b) != nil {
						return
					}
				case <-ctx.Done():
					return
				}
			}
		}()
		for {
			_, msg, err := ws.Read(ctx)
			if err != nil {
				break
			}
			f.Handle(msg)
		}
		_ = ws.CloseNow()
	})
	return mux
}
