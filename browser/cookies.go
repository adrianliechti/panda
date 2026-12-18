package browser

import (
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// CookieJar wraps an http.CookieJar and remembers cookie attributes so that
// HttpOnly cookies can be hidden from document.cookie and so that cookies can
// be listed (CDP Network.getAllCookies).
type CookieJar struct {
	inner http.CookieJar
	mu    sync.Mutex
	recs  map[string]*CookieRecord // key: domain|path|name
}

// CookieRecord is a cookie with the attributes needed by automation clients.
type CookieRecord struct {
	Name, Value, Domain, Path string
	Expires                   time.Time
	HttpOnly, Secure          bool
	SameSite                  string
	HostOnly                  bool
}

func newCookieJar(inner http.CookieJar) *CookieJar {
	return &CookieJar{inner: inner, recs: map[string]*CookieRecord{}}
}

// SetCookies implements http.CookieJar.
func (j *CookieJar) SetCookies(u *url.URL, cookies []*http.Cookie) {
	j.inner.SetCookies(u, cookies)
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, c := range cookies {
		domain := strings.TrimPrefix(strings.ToLower(c.Domain), ".")
		hostOnly := domain == ""
		if hostOnly {
			domain = u.Hostname()
		}
		path := c.Path
		if path == "" || path[0] != '/' {
			path = defaultCookiePath(u.Path)
		}
		key := domain + "|" + path + "|" + c.Name
		expires := c.Expires
		if c.MaxAge > 0 {
			expires = time.Now().Add(time.Duration(c.MaxAge) * time.Second)
		}
		if c.MaxAge < 0 || (!expires.IsZero() && expires.Before(time.Now())) {
			delete(j.recs, key)
			continue
		}
		ss := ""
		switch c.SameSite {
		case http.SameSiteLaxMode:
			ss = "Lax"
		case http.SameSiteStrictMode:
			ss = "Strict"
		case http.SameSiteNoneMode:
			ss = "None"
		}
		j.recs[key] = &CookieRecord{Name: c.Name, Value: c.Value, Domain: domain, Path: path, Expires: expires,
			HttpOnly: c.HttpOnly, Secure: c.Secure, SameSite: ss, HostOnly: hostOnly}
	}
}

// Cookies implements http.CookieJar.
func (j *CookieJar) Cookies(u *url.URL) []*http.Cookie { return j.inner.Cookies(u) }

func defaultCookiePath(p string) string {
	if p == "" || p[0] != '/' {
		return "/"
	}
	i := strings.LastIndexByte(p, '/')
	if i == 0 {
		return "/"
	}
	return p[:i]
}

func (j *CookieJar) matching(u *url.URL) []*CookieRecord {
	host := strings.ToLower(u.Hostname())
	path := u.Path
	if path == "" {
		path = "/"
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	var out []*CookieRecord
	now := time.Now()
	for _, r := range j.recs {
		if !r.Expires.IsZero() && r.Expires.Before(now) {
			continue
		}
		if r.HostOnly && host != r.Domain {
			continue
		}
		if !r.HostOnly && host != r.Domain && !strings.HasSuffix(host, "."+r.Domain) {
			continue
		}
		if !strings.HasPrefix(path, r.Path) {
			continue
		}
		if r.Secure && u.Scheme != "https" && host != "localhost" && host != "127.0.0.1" {
			continue
		}
		cp := *r
		out = append(out, &cp)
	}
	return out
}

// All returns every known cookie.
func (j *CookieJar) All() []CookieRecord {
	j.mu.Lock()
	defer j.mu.Unlock()
	var out []CookieRecord
	now := time.Now()
	for _, r := range j.recs {
		if !r.Expires.IsZero() && r.Expires.Before(now) {
			continue
		}
		out = append(out, *r)
	}
	return out
}

// ForURL returns the cookies that would be sent to u.
func (j *CookieJar) ForURL(u *url.URL) []CookieRecord {
	var out []CookieRecord
	for _, r := range j.matching(u) {
		out = append(out, *r)
	}
	return out
}

// Delete removes cookies by name, optionally restricted to a domain/path.
func (j *CookieJar) Delete(name, domain, path string) {
	j.mu.Lock()
	var del []*CookieRecord
	for k, r := range j.recs {
		if r.Name == name && (domain == "" || strings.TrimPrefix(domain, ".") == r.Domain) && (path == "" || path == r.Path) {
			del = append(del, r)
			delete(j.recs, k)
		}
	}
	j.mu.Unlock()
	for _, r := range del {
		scheme := "http"
		if r.Secure {
			scheme = "https"
		}
		u := &url.URL{Scheme: scheme, Host: r.Domain, Path: r.Path}
		c := &http.Cookie{Name: r.Name, Value: "", Path: r.Path, MaxAge: -1}
		if !r.HostOnly {
			c.Domain = r.Domain
		}
		j.inner.SetCookies(u, []*http.Cookie{c})
	}
}

// Clear removes every cookie.
func (j *CookieJar) Clear() {
	for _, r := range j.All() {
		j.Delete(r.Name, r.Domain, r.Path)
	}
}

// Jar returns the browser's cookie jar (nil if a custom client without a
// scout jar was supplied).
func (b *Browser) Jar() *CookieJar {
	j, _ := b.client.Jar.(*CookieJar)
	return j
}

func (b *Browser) isHTTPOnly(u *url.URL, name string) bool {
	j := b.Jar()
	if j == nil {
		return false
	}
	for _, r := range j.matching(u) {
		if r.Name == name && r.HttpOnly {
			return true
		}
	}
	return false
}
