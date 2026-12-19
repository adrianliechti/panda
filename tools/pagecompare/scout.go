package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"sync"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/js"
)

// scoutPage is one scout page, loaded the way chrome.load loads Chrome's.
type scoutPage struct {
	b *browser.Browser
	p *browser.Page

	mu     sync.Mutex
	errors []pageError
}

func newScout(o options) *scoutPage {
	b := browser.New(browser.Options{
		ViewportWidth:     o.w,
		ViewportHeight:    o.h,
		NavigationTimeout: o.timeout,
		Logger:            slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	pp := &scoutPage{b: b, p: b.NewPage()}
	pp.p.Subscribe(func(ev browser.Event) {
		if e, ok := ev.(browser.ExceptionEvent); ok {
			stack := e.Stack
			// the stack repeats the message on its first line
			if first, rest, ok := strings.Cut(stack, "\n"); ok && strings.Contains(first, e.Message) {
				stack = rest
			} else if !ok && strings.Contains(stack, e.Message) {
				stack = ""
			}
			pp.mu.Lock()
			pp.errors = append(pp.errors, pageError{e.Message, stack})
			pp.mu.Unlock()
		}
	})
	return pp
}

func (pp *scoutPage) pageErrors() []pageError {
	pp.mu.Lock()
	defer pp.mu.Unlock()
	return append([]pageError(nil), pp.errors...)
}

func (pp *scoutPage) close() { pp.b.Close() }

func (pp *scoutPage) load(ctx context.Context, o options, url string) error {
	if o.noJS {
		pp.p.SetScriptsEnabled(false)
	}
	lctx, cancel := context.WithTimeout(ctx, o.timeout)
	err := pp.p.Navigate(lctx, url)
	cancel()
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		fmt.Fprintf(errOut, "pagecompare: scout: no load event after %s, comparing anyway\n", o.timeout)
	} else if err != nil {
		return err
	}
	return sleep(ctx, o.wait)
}

// eval evaluates an expression that returns a string. It works with the
// page's scripts disabled, like CDP's Runtime.evaluate.
func (pp *scoutPage) eval(expr string) (string, error) {
	var out string
	var evalErr error
	err := pp.p.Do(func(c *browser.Context) {
		if c == nil {
			evalErr = errors.New("scout: no document")
			return
		}
		var v js.Value
		v, evalErr = c.Evaluate(expr)
		if evalErr == nil {
			out = v.String()
		}
	})
	if err != nil {
		return "", err
	}
	return out, evalErr
}

func (pp *scoutPage) screenshot(ctx context.Context, o options) ([]byte, error) {
	return pp.p.Screenshot(ctx, browser.ScreenshotOptions{Format: "png", FullPage: o.full, MaxHeight: o.maxHeight, Scale: 1})
}

// snapshotJS turns the loaded document into static HTML both browsers can
// render from the same bytes: scripts go, a <base> keeps relative URLs
// pointing at the original page, style sheets that scripts filled through
// the CSSOM (CSS-in-JS libraries call insertRule) get their rules written
// out as text, and linked style sheets become <style> elements with the
// rules scout loaded (their url()s made absolute), so Chrome needs none
// of the site's files but images (bot protection may refuse it them).
// It is a function of scripted: whether the page was loaded with scripts,
// whose <noscript> content must then not show once both browsers render
// the copy without them.
const snapshotJS = `((scripted) => {
  const abs = (text, base) => text.replace(/url\(\s*(["']?)(.*?)\1\s*\)/g, (m, q, u) => {
    if (/^(data:|#)/i.test(u)) return m;
    try { return 'url("' + new URL(u, base).href + '")'; } catch (e) { return m; }
  });
  const sheetText = (sheet, depth) => {
    const base = sheet.href || document.baseURI;
    const out = [];
    for (const r of sheet.cssRules) {
      if (r.type === 3 && r.styleSheet && depth < 8) { // @import
        const inner = sheetText(r.styleSheet, depth + 1);
        const media = r.media && r.media.mediaText;
        out.push(media ? '@media ' + media + ' {\n' + inner + '\n}' : inner);
      } else {
        out.push(abs(r.cssText, base));
      }
    }
    return out.join('\n');
  };
  for (const l of document.querySelectorAll('link[rel~="stylesheet" i]')) {
    try {
      if (!l.sheet) continue;
      const s = document.createElement('style');
      if (l.media) s.media = l.media;
      s.textContent = sheetText(l.sheet, 0);
      l.replaceWith(s);
    } catch (e) {}
  }
  for (const s of document.querySelectorAll('style')) {
    try {
      const rules = s.sheet ? [...s.sheet.cssRules].map(r => r.cssText).join('\n') : '';
      if (rules && s.textContent.trim().length < rules.length / 2) s.textContent = rules;
    } catch (e) {}
  }
  for (const s of document.querySelectorAll(scripted ? 'script, base, noscript' : 'script, base')) s.remove();
  for (const el of document.querySelectorAll('*')) {
    for (const a of [...el.attributes]) if (/^on/i.test(a.name)) el.removeAttribute(a.name);
  }
  const head = document.head || document.documentElement;
  const base = document.createElement('base');
  base.href = document.baseURI;
  head.prepend(base);
  const dt = document.doctype ? '<!DOCTYPE ' + document.doctype.name + '>' : '';
  return dt + document.documentElement.outerHTML;
})`

// snapshot loads url in scout (scripts per o.noJS) and returns static HTML.
func snapshot(ctx context.Context, o options, url string) (string, error) {
	pp := newScout(o)
	defer pp.close()
	if err := pp.load(ctx, o, url); err != nil {
		return "", err
	}
	if !o.noJS {
		pp.p.SetScriptsEnabled(false)
	}
	return pp.eval(snapshotJS + "(" + strconv.FormatBool(!o.noJS) + ")")
}
