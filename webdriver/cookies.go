package webdriver

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/wire"
)

// cookieURL is the address of the current document, if it can have cookies.
func (ss *Session) cookieURL() (*url.URL, error) {
	var u *url.URL
	err := ss.inContext(func(c *browser.Context) error {
		cu := *c.URL()
		u = &cu
		return nil
	})
	if err != nil {
		return nil, err
	}
	return u, nil
}

func cookieAverse(u *url.URL) bool { return u.Scheme != "http" && u.Scheme != "https" }

func cookieJSON(r browser.CookieRecord) map[string]any {
	domain := r.Domain
	if !r.HostOnly {
		domain = "." + domain
	}
	ss := r.SameSite
	if ss == "" {
		ss = "Lax"
	}
	m := map[string]any{
		"name": r.Name, "value": r.Value, "path": r.Path, "domain": domain,
		"secure": r.Secure, "httpOnly": r.HttpOnly, "sameSite": ss,
	}
	if !r.Expires.IsZero() {
		m["expiry"] = r.Expires.Unix()
	}
	return m
}

func (ss *Session) cookies() ([]browser.CookieRecord, *url.URL, error) {
	u, err := ss.cookieURL()
	if err != nil {
		return nil, nil, err
	}
	j := ss.b.Jar()
	if j == nil || cookieAverse(u) {
		return nil, u, nil
	}
	return j.ForURL(u), u, nil
}

func allCookies(_ *Server, ss *Session, _ *request) (any, error) {
	recs, _, err := ss.cookies()
	if err != nil {
		return nil, err
	}
	out := []any{}
	for _, r := range recs {
		out = append(out, cookieJSON(r))
	}
	return out, nil
}

func namedCookie(_ *Server, ss *Session, r *request) (any, error) {
	recs, _, err := ss.cookies()
	if err != nil {
		return nil, err
	}
	for _, c := range recs {
		if c.Name == r.params["name"] {
			return cookieJSON(c), nil
		}
	}
	return nil, errorf(errNoSuchCookie, "no such cookie: %s", r.params["name"])
}

func addCookie(_ *Server, ss *Session, r *request) (any, error) {
	var ck map[string]jsontext.Value
	if err := r.decode("cookie", &ck); err != nil || ck == nil {
		return nil, errorf(errInvalidArgument, "invalid argument: 'cookie' must be an object")
	}
	str := func(k string, required bool) (string, bool, error) {
		raw, ok := ck[k]
		if !ok || string(raw) == "null" {
			if required {
				return "", false, errorf(errInvalidArgument, "invalid argument: cookie %s is required", k)
			}
			return "", false, nil
		}
		var s string
		if err := json.Unmarshal(raw, &s, wire.Decode); err != nil {
			return "", false, errorf(errInvalidArgument, "invalid argument: cookie %s must be a string", k)
		}
		return s, true, nil
	}
	boolean := func(k string) (bool, error) {
		raw, ok := ck[k]
		if !ok || string(raw) == "null" {
			return false, nil
		}
		var b bool
		if err := json.Unmarshal(raw, &b, wire.Decode); err != nil {
			return false, errorf(errInvalidArgument, "invalid argument: cookie %s must be a boolean", k)
		}
		return b, nil
	}
	name, _, err := str("name", true)
	if err != nil {
		return nil, err
	}
	value, _, err := str("value", true)
	if err != nil {
		return nil, err
	}
	path, _, err := str("path", false)
	if err != nil {
		return nil, err
	}
	domain, _, err := str("domain", false)
	if err != nil {
		return nil, err
	}
	secure, err := boolean("secure")
	if err != nil {
		return nil, err
	}
	httpOnly, err := boolean("httpOnly")
	if err != nil {
		return nil, err
	}
	sameSite, hasSS, err := str("sameSite", false)
	if err != nil {
		return nil, err
	}
	var expiry *time.Time
	if raw, ok := ck["expiry"]; ok && string(raw) != "null" {
		var e float64
		if err := json.Unmarshal(raw, &e, wire.Decode); err != nil || e < 0 || e != math.Trunc(e) || e > 1<<53-1 {
			return nil, errorf(errInvalidArgument, "invalid argument: cookie expiry must be a non-negative integer")
		}
		t := time.Unix(int64(e), 0)
		expiry = &t
	}

	u, err := ss.cookieURL()
	if err != nil {
		return nil, err
	}
	if cookieAverse(u) {
		return nil, errorf(errInvalidCookieDomain, "invalid cookie domain: the document at %s cannot have cookies", u)
	}
	host := strings.ToLower(u.Hostname())
	c := &http.Cookie{Name: name, Value: value, Path: path, Secure: secure, HttpOnly: httpOnly}
	if d := strings.TrimPrefix(strings.ToLower(domain), "."); d != "" {
		if host != d && !strings.HasSuffix(host, "."+d) {
			return nil, errorf(errInvalidCookieDomain, "invalid cookie domain: %s does not match %s", domain, host)
		}
		if d != host {
			c.Domain = d
		}
	}
	if c.Path == "" {
		c.Path = "/"
	}
	if expiry != nil {
		c.Expires = *expiry
	}
	if hasSS {
		switch sameSite {
		case "Lax":
			c.SameSite = http.SameSiteLaxMode
		case "Strict":
			c.SameSite = http.SameSiteStrictMode
		case "None":
			c.SameSite = http.SameSiteNoneMode
		default:
			return nil, errorf(errInvalidArgument, "invalid argument: sameSite must be Lax, Strict or None")
		}
	}
	if name == "" && strings.Contains(value, "=") {
		return nil, errorf(errUnableToSetCookie, "unable to set cookie")
	}
	j := ss.b.Client().Jar
	if j == nil {
		return nil, errorf(errUnableToSetCookie, "unable to set cookie: the browser has no cookie jar")
	}
	j.SetCookies(u, []*http.Cookie{c})
	return nil, nil
}

func deleteCookie(_ *Server, ss *Session, r *request) (any, error) {
	recs, _, err := ss.cookies()
	if err != nil {
		return nil, err
	}
	for _, c := range recs {
		if c.Name == r.params["name"] {
			ss.b.Jar().Delete(c.Name, c.Domain, c.Path)
		}
	}
	return nil, nil
}

func deleteAllCookies(_ *Server, ss *Session, _ *request) (any, error) {
	recs, _, err := ss.cookies()
	if err != nil {
		return nil, err
	}
	for _, c := range recs {
		ss.b.Jar().Delete(c.Name, c.Domain, c.Path)
	}
	return nil, nil
}
