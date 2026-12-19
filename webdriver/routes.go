package webdriver

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"net/http"
	"strings"

	"github.com/adrianliechti/scout/internal/wire"
)

type handler func(s *Server, ss *Session, r *request) (any, error)

const (
	noSession = 1 << iota // the command needs no session
	noPrompt              // the command does not handle open user prompts first
)

type route struct {
	method string
	parts  []string
	h      handler
	flags  int
}

type request struct {
	params map[string]string
	body   map[string]jsontext.Value
	http   *http.Request
}

// has reports whether the body has key (with any value, null included).
func (r *request) has(key string) bool {
	_, ok := r.body[key]
	return ok
}

// decode decodes the body's key into v (no-op when the key is absent or null).
func (r *request) decode(key string, v any) error {
	raw, ok := r.body[key]
	if !ok || string(raw) == "null" {
		return nil
	}
	if err := json.Unmarshal(raw, v, wire.Decode); err != nil {
		return errorf(errInvalidArgument, "%s: %v", key, err)
	}
	return nil
}

// str returns a required string property.
func (r *request) str(key string) (string, error) {
	raw, ok := r.body[key]
	if !ok {
		return "", errorf(errInvalidArgument, "missing %q", key)
	}
	var s string
	if err := json.Unmarshal(raw, &s, wire.Decode); err != nil {
		return "", errorf(errInvalidArgument, "%q must be a string", key)
	}
	return s, nil
}

var routes []*route

func handle(method, pattern string, h handler, flags ...int) {
	f := 0
	for _, x := range flags {
		f |= x
	}
	routes = append(routes, &route{method: method, parts: splitPath(pattern), h: h, flags: f})
}

func splitPath(p string) []string {
	p = strings.Trim(p, "/")
	if p == "" {
		return nil
	}
	return strings.Split(p, "/")
}

// match finds the route for method and path parts. methodOK reports a path
// that exists with other methods.
func match(method string, parts []string) (rt *route, params map[string]string, pathExists bool) {
	for _, r := range routes {
		if len(r.parts) != len(parts) {
			continue
		}
		p := map[string]string{}
		ok := true
		for i, seg := range r.parts {
			if strings.HasPrefix(seg, "{") {
				p[strings.Trim(seg, "{}")] = parts[i]
				continue
			}
			if seg != parts[i] {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		if r.method != method {
			pathExists = true
			continue
		}
		return r, p, false
	}
	return nil, nil, pathExists
}

func init() {
	const (
		GET    = http.MethodGet
		POST   = http.MethodPost
		DELETE = http.MethodDelete
	)
	handle(GET, "/status", status, noSession)
	handle(POST, "/session", newSession, noSession)
	handle(DELETE, "/session/{sessionId}", deleteSession, noPrompt)
	handle(GET, "/session/{sessionId}/timeouts", getTimeouts, noPrompt)
	handle(POST, "/session/{sessionId}/timeouts", setTimeouts, noPrompt)

	// navigation
	handle(POST, "/session/{sessionId}/url", navigateTo)
	handle(GET, "/session/{sessionId}/url", currentURL)
	handle(POST, "/session/{sessionId}/back", back)
	handle(POST, "/session/{sessionId}/forward", forward)
	handle(POST, "/session/{sessionId}/refresh", refresh)
	handle(GET, "/session/{sessionId}/title", title)

	// windows and frames
	handle(GET, "/session/{sessionId}/window", windowHandle, noPrompt)
	handle(DELETE, "/session/{sessionId}/window", closeWindow)
	handle(POST, "/session/{sessionId}/window", switchToWindow, noPrompt)
	handle(GET, "/session/{sessionId}/window/handles", windowHandles, noPrompt)
	handle(POST, "/session/{sessionId}/window/new", newWindow)
	handle(POST, "/session/{sessionId}/frame", switchToFrame)
	handle(POST, "/session/{sessionId}/frame/parent", switchToParentFrame)
	handle(GET, "/session/{sessionId}/window/rect", getWindowRect)
	handle(POST, "/session/{sessionId}/window/rect", setWindowRect)
	handle(POST, "/session/{sessionId}/window/maximize", maximizeWindow)
	handle(POST, "/session/{sessionId}/window/minimize", minimizeWindow)
	handle(POST, "/session/{sessionId}/window/fullscreen", maximizeWindow)

	// elements
	handle(GET, "/session/{sessionId}/element/active", activeElement)
	handle(GET, "/session/{sessionId}/element/{elementId}/shadow", elementShadowRoot)
	handle(POST, "/session/{sessionId}/element", findElement)
	handle(POST, "/session/{sessionId}/elements", findElements)
	handle(POST, "/session/{sessionId}/element/{elementId}/element", findElementFromElement)
	handle(POST, "/session/{sessionId}/element/{elementId}/elements", findElementsFromElement)
	handle(POST, "/session/{sessionId}/shadow/{shadowId}/element", findElementFromShadow)
	handle(POST, "/session/{sessionId}/shadow/{shadowId}/elements", findElementsFromShadow)
	handle(GET, "/session/{sessionId}/element/{elementId}/selected", elementSelected)
	handle(GET, "/session/{sessionId}/element/{elementId}/attribute/{name}", elementAttribute)
	handle(GET, "/session/{sessionId}/element/{elementId}/property/{name}", elementProperty)
	handle(GET, "/session/{sessionId}/element/{elementId}/css/{name}", elementCSS)
	handle(GET, "/session/{sessionId}/element/{elementId}/text", elementText)
	handle(GET, "/session/{sessionId}/element/{elementId}/name", elementTagName)
	handle(GET, "/session/{sessionId}/element/{elementId}/rect", elementRect)
	handle(GET, "/session/{sessionId}/element/{elementId}/enabled", elementEnabled)
	handle(GET, "/session/{sessionId}/element/{elementId}/displayed", elementDisplayed)
	handle(GET, "/session/{sessionId}/element/{elementId}/computedrole", elementRole)
	handle(GET, "/session/{sessionId}/element/{elementId}/computedlabel", elementLabel)
	handle(POST, "/session/{sessionId}/element/{elementId}/click", elementClick)
	handle(POST, "/session/{sessionId}/element/{elementId}/clear", elementClear)
	handle(POST, "/session/{sessionId}/element/{elementId}/value", elementSendKeys)

	// document
	handle(GET, "/session/{sessionId}/source", pageSource)
	handle(POST, "/session/{sessionId}/execute/sync", executeSync)
	handle(POST, "/session/{sessionId}/execute/async", executeAsync)

	// cookies
	handle(GET, "/session/{sessionId}/cookie", allCookies)
	handle(GET, "/session/{sessionId}/cookie/{name}", namedCookie)
	handle(POST, "/session/{sessionId}/cookie", addCookie)
	handle(DELETE, "/session/{sessionId}/cookie/{name}", deleteCookie)
	handle(DELETE, "/session/{sessionId}/cookie", deleteAllCookies)

	// actions
	handle(POST, "/session/{sessionId}/actions", performActions)
	handle(DELETE, "/session/{sessionId}/actions", releaseActions)

	// user prompts
	handle(POST, "/session/{sessionId}/alert/dismiss", dismissAlert, noPrompt)
	handle(POST, "/session/{sessionId}/alert/accept", acceptAlert, noPrompt)
	handle(GET, "/session/{sessionId}/alert/text", alertText, noPrompt)
	handle(POST, "/session/{sessionId}/alert/text", sendAlertText, noPrompt)

	// screen capture and print
	handle(GET, "/session/{sessionId}/screenshot", screenshot)
	handle(GET, "/session/{sessionId}/element/{elementId}/screenshot", elementScreenshot)
	handle(POST, "/session/{sessionId}/print", printPage)
}
