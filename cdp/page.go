package cdp

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"net"
	"net/url"
	"os"
	"strings"
	"syscall"

	"github.com/dop251/goja"

	"panda/browser"
)

func init() {
	handlers["Page.enable"] = func(r *request) (any, error) { r.s.setEnabled("Page", true); return nil, nil }
	handlers["Page.disable"] = func(r *request) (any, error) { r.s.setEnabled("Page", false); return nil, nil }
	handlers["Page.navigate"] = pageNavigate
	handlers["Page.reload"] = func(r *request) (any, error) {
		r.s.target.page.Reload(func(string, error) {})
		return nil, nil
	}
	handlers["Page.stopLoading"] = func(r *request) (any, error) { return nil, nil }
	handlers["Page.getFrameTree"] = func(r *request) (any, error) {
		t := r.s.target
		var f map[string]any
		_ = t.page.Do(func(c *browser.Context) { f = t.frameInfo(c) })
		return map[string]any{"frameTree": map[string]any{"frame": f, "childFrames": []any{}}}, nil
	}
	handlers["Page.getResourceTree"] = func(r *request) (any, error) {
		t := r.s.target
		var f map[string]any
		_ = t.page.Do(func(c *browser.Context) { f = t.frameInfo(c) })
		return map[string]any{"frameTree": map[string]any{"frame": f, "childFrames": []any{}, "resources": []any{}}}, nil
	}
	handlers["Page.setLifecycleEventsEnabled"] = func(r *request) (any, error) {
		var p struct{ Enabled bool }
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		r.s.mu.Lock()
		r.s.lifecycle = p.Enabled
		r.s.mu.Unlock()
		return nil, nil
	}
	handlers["Page.addScriptToEvaluateOnNewDocument"] = pageAddScript
	handlers["Page.removeScriptToEvaluateOnNewDocument"] = func(r *request) (any, error) {
		var p struct{ Identifier string }
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		r.s.target.page.RemoveInitScript(p.Identifier)
		return nil, nil
	}
	handlers["Page.createIsolatedWorld"] = pageCreateIsolatedWorld
	handlers["Page.getNavigationHistory"] = func(r *request) (any, error) {
		urls, cur := r.s.target.page.HistoryEntries()
		entries := make([]any, 0, len(urls))
		for i, u := range urls {
			entries = append(entries, map[string]any{"id": i, "url": u, "userTypedURL": u, "title": "", "transitionType": "typed"})
		}
		return map[string]any{"currentIndex": cur, "entries": entries}, nil
	}
	handlers["Page.navigateToHistoryEntry"] = func(r *request) (any, error) {
		var p struct{ EntryID int }
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		_, cur := r.s.target.page.HistoryEntries()
		r.s.target.page.GoHistory(p.EntryID - cur)
		return nil, nil
	}
	handlers["Page.resetNavigationHistory"] = func(r *request) (any, error) { return nil, nil }
	handlers["Page.getLayoutMetrics"] = pageLayoutMetrics
	handlers["Page.captureScreenshot"] = pageScreenshot
	handlers["Page.printToPDF"] = func(r *request) (any, error) {
		return nil, serverError("PrintToPDF is not implemented: panda does not render pages")
	}
	handlers["Page.handleJavaScriptDialog"] = func(r *request) (any, error) {
		var p struct {
			Accept     bool
			PromptText string
		}
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		select {
		case r.s.target.dialogCh <- dialogAnswer{accept: p.Accept, text: p.PromptText}:
		default:
		}
		return nil, nil
	}
	handlers["Page.setDocumentContent"] = func(r *request) (any, error) {
		var p struct{ HTML string }
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		var ferr error
		err := r.s.target.page.Do(func(c *browser.Context) {
			_, ferr = c.CallFunction(`function (h) { document.open(); document.write(h); document.close(); }`, goja.Undefined(), c.VM().ToValue(p.HTML))
		})
		if err == nil {
			err = ferr
		}
		return nil, err
	}
	handlers["Page.close"] = func(r *request) (any, error) {
		go r.s.conn.srv.closeTarget(r.s.target)
		return nil, nil
	}
	handlers["Page.bringToFront"] = func(r *request) (any, error) { return nil, nil }
	handlers["Page.getAppManifest"] = func(r *request) (any, error) {
		return map[string]any{"url": "", "errors": []any{}}, nil
	}
	handlers["Page.getInstallabilityErrors"] = func(r *request) (any, error) {
		return map[string]any{"installabilityErrors": []any{}}, nil
	}

	// Emulation
	handlers["Emulation.setDeviceMetricsOverride"] = func(r *request) (any, error) {
		var p struct{ Width, Height int }
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		r.s.target.page.SetViewport(p.Width, p.Height)
		return nil, nil
	}
	handlers["Emulation.clearDeviceMetricsOverride"] = func(r *request) (any, error) {
		r.s.target.page.SetViewport(0, 0)
		return nil, nil
	}
	handlers["Emulation.setUserAgentOverride"] = setUserAgent
	handlers["Emulation.setScriptExecutionDisabled"] = func(r *request) (any, error) {
		var p struct {
			Value bool `json:"value"`
		}
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		r.s.target.page.SetScriptsEnabled(!p.Value)
		return nil, nil
	}
	handlers["Emulation.canEmulate"] = func(r *request) (any, error) { return map[string]any{"result": true}, nil }

	// Performance
	handlers["Performance.getMetrics"] = func(r *request) (any, error) {
		t := r.s.target
		m := []any{
			map[string]any{"name": "Timestamp", "value": t.srv.monotonic()},
			map[string]any{"name": "Documents", "value": 1},
			map[string]any{"name": "Frames", "value": 1},
			map[string]any{"name": "JSEventListeners", "value": 0},
			map[string]any{"name": "Nodes", "value": 0},
			map[string]any{"name": "LayoutCount", "value": 0},
			map[string]any{"name": "RecalcStyleCount", "value": 0},
			map[string]any{"name": "JSHeapUsedSize", "value": 8 << 20},
			map[string]any{"name": "JSHeapTotalSize", "value": 16 << 20},
		}
		return map[string]any{"metrics": m}, nil
	}

	// Debugger (enough for coverage tools to not fail)
	handlers["Debugger.enable"] = func(r *request) (any, error) {
		return map[string]any{"debuggerId": "panda-" + r.s.target.id}, nil
	}
}

func pageNavigate(r *request) (any, error) {
	var p struct {
		URL      string
		Referrer string
	}
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	t := r.s.target
	if p.URL == "" {
		return nil, invalidParams("Invalid parameters: url")
	}
	if _, err := url.Parse(p.URL); err != nil {
		return map[string]any{"frameId": t.id, "errorText": "Cannot navigate to invalid URL"}, nil
	}
	t.page.StartNavigation(p.URL, p.Referrer, func(loaderID string, err error) {
		if err != nil {
			r.reply(map[string]any{"frameId": t.id, "loaderId": loaderID, "errorText": netErrorText(err)}, nil)
			return
		}
		r.reply(map[string]any{"frameId": t.id, "loaderId": loaderID}, nil)
	})
	return nil, errAsync
}

// netErrorText maps Go network errors to Chrome's net::ERR_* names.
func netErrorText(err error) string {
	var dns *net.DNSError
	var op *net.OpError
	s := err.Error()
	switch {
	case errors.As(err, &dns):
		return "net::ERR_NAME_NOT_RESOLVED"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "net::ERR_CONNECTION_REFUSED"
	case errors.Is(err, syscall.ECONNRESET):
		return "net::ERR_CONNECTION_RESET"
	case errors.Is(err, os.ErrDeadlineExceeded) || strings.Contains(s, "deadline exceeded") || strings.Contains(s, "Timeout"):
		return "net::ERR_TIMED_OUT"
	case strings.Contains(s, "x509") || strings.Contains(s, "certificate"):
		return "net::ERR_CERT_AUTHORITY_INVALID"
	case strings.Contains(s, "unsupported protocol scheme"):
		return "net::ERR_ABORTED"
	case errors.As(err, &op):
		return "net::ERR_CONNECTION_FAILED"
	case strings.Contains(s, "redirect"):
		return "net::ERR_TOO_MANY_REDIRECTS"
	}
	return "net::ERR_FAILED"
}

func pageAddScript(r *request) (any, error) {
	var p struct {
		Source         string
		WorldName      string
		RunImmediately bool
	}
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	t := r.s.target
	id := t.page.AddInitScript(p.Source)
	if p.WorldName != "" {
		t.addWorld(p.WorldName)
	}
	if p.RunImmediately && strings.TrimSpace(p.Source) != "" {
		_ = t.page.Do(func(c *browser.Context) { _, _ = c.Evaluate(p.Source) })
	}
	return map[string]any{"identifier": id}, nil
}

func pageCreateIsolatedWorld(r *request) (any, error) {
	var p struct {
		FrameID   string
		WorldName string
	}
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	t := r.s.target
	if p.FrameID != "" && p.FrameID != t.id {
		return nil, serverError("No frame for given id found")
	}
	t.addWorld(p.WorldName)
	var id int64
	err := t.page.Do(func(c *browser.Context) {
		t.mu.Lock()
		for _, ec := range t.byCtx[c] {
			if ec.world == p.WorldName {
				id = ec.id
			}
		}
		t.mu.Unlock()
		if id == 0 {
			ec := t.newExec(c, p.WorldName)
			id = ec.id
			t.announceExec(ec)
		}
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"executionContextId": id}, nil
}

func pageLayoutMetrics(r *request) (any, error) {
	w, h := viewportOf(r.s.target)
	lv := map[string]any{"pageX": 0, "pageY": 0, "clientWidth": w, "clientHeight": h}
	vv := map[string]any{"offsetX": 0, "offsetY": 0, "pageX": 0, "pageY": 0, "clientWidth": w, "clientHeight": h, "scale": 1, "zoom": 1}
	cs := map[string]any{"x": 0, "y": 0, "width": w, "height": h}
	return map[string]any{
		"layoutViewport": lv, "visualViewport": vv, "contentSize": cs,
		"cssLayoutViewport": lv, "cssVisualViewport": vv, "cssContentSize": cs,
	}, nil
}

func viewportOf(t *target) (int, int) {
	var w, h float64
	_ = t.page.Do(func(c *browser.Context) {
		if c == nil {
			return
		}
		v, err := c.Evaluate("[innerWidth, innerHeight]")
		if err == nil {
			if o, ok := v.(*goja.Object); ok {
				w = o.Get("0").ToFloat()
				h = o.Get("1").ToFloat()
			}
		}
	})
	if w <= 0 || h <= 0 {
		o := t.srv.b.Options()
		return o.ViewportWidth, o.ViewportHeight
	}
	return int(w), int(h)
}

// pageScreenshot returns a blank image: panda has no renderer, but clients
// that take screenshots as part of their flow keep working.
func pageScreenshot(r *request) (any, error) {
	var p struct {
		Format  string
		Quality int
		Clip    *struct{ Width, Height float64 }
	}
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	w, h := viewportOf(r.s.target)
	if p.Clip != nil && p.Clip.Width > 0 && p.Clip.Height > 0 {
		w, h = int(p.Clip.Width), int(p.Clip.Height)
	}
	w, h = min(max(w, 1), 8192), min(max(h, 1), 8192)
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), &image.Uniform{color.White}, image.Point{}, draw.Src)
	var buf bytes.Buffer
	if p.Format == "jpeg" {
		q := p.Quality
		if q <= 0 {
			q = 80
		}
		_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: q})
	} else {
		_ = png.Encode(&buf, img)
	}
	return map[string]any{"data": base64.StdEncoding.EncodeToString(buf.Bytes())}, nil
}

func setUserAgent(r *request) (any, error) {
	var p struct{ UserAgent string }
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	r.s.target.page.SetUserAgent(p.UserAgent)
	return nil, nil
}
