package webdriver

import (
	"context"
	"errors"
	"net"
	"net/url"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/adrianliechti/scout/browser"
)

func navigateTo(_ *Server, ss *Session, r *request) (any, error) {
	raw, err := r.str("url")
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" {
		return nil, errorf(errInvalidArgument, "invalid argument: %q is not an absolute URL", raw)
	}
	w, _, err := ss.current()
	if err != nil {
		return nil, err
	}
	ss.mu.Lock()
	ss.frame = browser.Frame{}
	ss.mu.Unlock()
	t := ss.timeoutsNow()
	ctx, cancel := context.WithTimeout(context.Background(), ms(t.pageLoad))
	defer cancel()

	top := w.ps.page.TopFrame
	isTop := false
	if err := w.ps.do(func(*browser.Context) { isTop = top() == w.frame }); err != nil {
		return nil, ss.loadErr(err)
	}
	if isTop {
		committed := make(chan error, 1)
		w.ps.page.StartNavigation(u.String(), "", func(_ string, err error) { committed <- err })
		select {
		case err := <-committed:
			if err != nil {
				txt := netErrorText(err)
				if strings.HasPrefix(txt, "net::ERR_CERT") {
					return nil, errorf(errInsecureCertificate, "insecure certificate: %s", txt)
				}
				return nil, errorf(errUnknown, "unknown error: %s", txt)
			}
		case <-ctx.Done():
			return nil, errorf(errTimeout, "timeout: timed out receiving message from renderer: %.3f", float64(t.pageLoad)/1000)
		case <-w.ps.promptOpened():
			return nil, nil
		}
	} else if err := w.ps.do(func(*browser.Context) { w.frame.Navigate(u) }); err != nil {
		return nil, ss.loadErr(err)
	}
	return nil, ss.waitLoad(ctx, w, true)
}

// waitLoad waits until the window's document has loaded as the page load
// strategy says: readyState "complete" (normal) or "interactive" (eager),
// with no navigation in flight. With fail, running out of time is a timeout
// error; otherwise (waits after clicks and keys) it just stops waiting.
func (ss *Session) waitLoad(ctx context.Context, w *window, fail bool) error {
	strategy := ss.pageLoadStrategy()
	if strategy == "none" {
		return nil
	}
	for {
		done := false
		err := w.ps.do(func(*browser.Context) {
			if w.frame.Discarded() {
				done = true
				return
			}
			if w.frame.Loading() {
				return
			}
			c := w.frame.Context()
			if c == nil {
				done = true
				return
			}
			rs := c.ReadyState()
			done = rs == "complete" || (strategy == "eager" && rs == "interactive")
		})
		if err != nil {
			if errors.Is(err, errPromptOpened) {
				return nil
			}
			return ss.loadErr(err)
		}
		if done {
			return nil
		}
		select {
		case <-ctx.Done():
			if fail {
				t := ss.timeoutsNow()
				return errorf(errTimeout, "timeout: timed out receiving message from renderer: %.3f", float64(t.pageLoad)/1000)
			}
			return nil
		case <-time.After(15 * time.Millisecond):
		}
	}
}

// settleAfterInput waits for a navigation that an interaction started.
func (ss *Session) settleAfterInput() {
	w, _, err := ss.current()
	if err != nil {
		return
	}
	t := ss.timeoutsNow()
	ctx, cancel := context.WithTimeout(context.Background(), ms(t.pageLoad))
	defer cancel()
	_ = ss.waitLoad(ctx, w, false)
}

func (ss *Session) loadErr(err error) error {
	if errors.Is(err, errPromptOpened) {
		return nil
	}
	if errors.Is(err, browser.ErrPageClosed) {
		return errorf(errNoSuchWindow, "no such window: target window already closed")
	}
	return asError(err)
}

func back(_ *Server, ss *Session, _ *request) (any, error)    { return nil, ss.traverse(-1) }
func forward(_ *Server, ss *Session, _ *request) (any, error) { return nil, ss.traverse(1) }

func (ss *Session) traverse(delta int) error {
	w, _, err := ss.current()
	if err != nil {
		return err
	}
	started := false
	if err := w.ps.do(func(*browser.Context) { started = w.frame.GoHistory(delta) }); err != nil {
		return ss.loadErr(err)
	}
	ss.mu.Lock()
	ss.frame = browser.Frame{}
	ss.mu.Unlock()
	if !started {
		return nil
	}
	t := ss.timeoutsNow()
	ctx, cancel := context.WithTimeout(context.Background(), ms(t.pageLoad))
	defer cancel()
	return ss.waitLoad(ctx, w, true)
}

func refresh(_ *Server, ss *Session, _ *request) (any, error) {
	w, _, err := ss.current()
	if err != nil {
		return nil, err
	}
	t := ss.timeoutsNow()
	ctx, cancel := context.WithTimeout(context.Background(), ms(t.pageLoad))
	defer cancel()
	if err := w.ps.do(func(*browser.Context) { w.frame.Reload() }); err != nil {
		return nil, ss.loadErr(err)
	}
	ss.mu.Lock()
	ss.frame = browser.Frame{}
	ss.mu.Unlock()
	return nil, ss.waitLoad(ctx, w, true)
}

func currentURL(_ *Server, ss *Session, _ *request) (any, error) {
	var s string
	err := ss.inTop(func(c *browser.Context) error {
		s = c.URL().String()
		return nil
	})
	return s, err
}

func title(_ *Server, ss *Session, _ *request) (any, error) {
	var s string
	err := ss.inTop(func(c *browser.Context) error {
		s = c.Title()
		return nil
	})
	return s, err
}

// netErrorText maps Go network errors to Chrome's net::ERR_* names, which
// is what chromedriver reports for failed navigations.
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
	return "net::ERR_FAILED (" + s + ")"
}
