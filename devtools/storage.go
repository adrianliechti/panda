package devtools

import (
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/adrianliechti/scout/browser"
)

// The Application panel's storage: the cookies of the page's site, and the
// localStorage, sessionStorage, IndexedDB databases and origin private file
// system of its document's origin.

type cookie struct {
	Name     string  `json:"name"`
	Value    string  `json:"value"`
	Domain   string  `json:"domain"` // with a leading dot unless host-only
	Path     string  `json:"path"`
	Expires  float64 `json:"expires"` // ms since the epoch; 0: a session cookie
	Size     int     `json:"size"`
	HttpOnly bool    `json:"httpOnly"`
	Secure   bool    `json:"secure"`
	SameSite string  `json:"sameSite,omitzero"`
}

// pageURL is the URL of the page's document.
func pageURL(c *browser.Context) *url.URL { return c.URL() }

// siteCookies are the cookies a document's host may be sent, whatever
// their paths.
func siteCookies(b *browser.Browser, u *url.URL) []browser.CookieRecord {
	j := b.Jar()
	if j == nil || u == nil {
		return nil
	}
	host := strings.ToLower(u.Hostname())
	var out []browser.CookieRecord
	for _, r := range j.All() {
		if host == r.Domain || !r.HostOnly && strings.HasSuffix(host, "."+r.Domain) {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Domain+out[i].Path < out[j].Domain+out[j].Path
	})
	return out
}

func init() {
	methods["Storage.getOrigin"] = func(f *Frontend, r *request) (any, error) {
		var res map[string]any
		err := f.in.onPage(func(c *browser.Context) error {
			u := pageURL(c)
			res = map[string]any{"origin": c.Origin(), "url": u.String(), "host": u.Hostname()}
			return nil
		})
		return res, err
	}

	// cookies
	methods["Storage.getCookies"] = func(f *Frontend, r *request) (any, error) {
		var u *url.URL
		if err := f.in.onPage(func(c *browser.Context) error { u = pageURL(c); return nil }); err != nil {
			return nil, err
		}
		out := []cookie{}
		for _, r := range siteCookies(f.in.page.Browser(), u) {
			c := cookie{Name: r.Name, Value: r.Value, Domain: r.Domain, Path: r.Path, Size: len(r.Name) + len(r.Value),
				HttpOnly: r.HttpOnly, Secure: r.Secure, SameSite: r.SameSite}
			if !r.HostOnly {
				c.Domain = "." + r.Domain
			}
			if !r.Expires.IsZero() {
				c.Expires = ms(r.Expires)
			}
			out = append(out, c)
		}
		return map[string]any{"cookies": out}, nil
	}
	// Storage.setCookie sets a cookie, replacing the one named by old
	// (when it was renamed or moved).
	methods["Storage.setCookie"] = func(f *Frontend, r *request) (any, error) {
		p, err := decode[struct {
			Name, Value, Domain, Path, SameSite string
			Expires                             float64
			HttpOnly, Secure                    bool
			Old                                 *struct{ Name, Domain, Path string }
		}](r)
		if err != nil {
			return nil, err
		}
		j := f.in.page.Browser().Jar()
		if j == nil {
			return nil, errors.New("the browser has no cookie jar")
		}
		if p.Name == "" {
			return nil, errors.New("a cookie needs a name")
		}
		var u *url.URL
		if err := f.in.onPage(func(c *browser.Context) error { u = pageURL(c); return nil }); err != nil {
			return nil, err
		}
		if p.Old != nil {
			j.Delete(p.Old.Name, p.Old.Domain, p.Old.Path)
		}
		hc := &http.Cookie{Name: p.Name, Value: p.Value, Path: p.Path, HttpOnly: p.HttpOnly, Secure: p.Secure}
		if hc.Path == "" {
			hc.Path = "/"
		}
		host := u.Hostname()
		if d := strings.TrimPrefix(p.Domain, "."); d != "" && d != host {
			hc.Domain, host = d, d
		} else if strings.HasPrefix(p.Domain, ".") {
			hc.Domain = d
		}
		if p.Expires > 0 {
			hc.Expires = time.UnixMilli(int64(p.Expires))
		}
		switch strings.ToLower(p.SameSite) {
		case "lax":
			hc.SameSite = http.SameSiteLaxMode
		case "strict":
			hc.SameSite = http.SameSiteStrictMode
		case "none":
			hc.SameSite = http.SameSiteNoneMode
		}
		scheme := u.Scheme
		if p.Secure || scheme != "http" {
			scheme = "https"
		}
		j.SetCookies(&url.URL{Scheme: scheme, Host: host, Path: hc.Path}, []*http.Cookie{hc})
		return nil, nil
	}
	methods["Storage.deleteCookie"] = func(f *Frontend, r *request) (any, error) {
		p, err := decode[struct{ Name, Domain, Path string }](r)
		if err != nil {
			return nil, err
		}
		if j := f.in.page.Browser().Jar(); j != nil {
			j.Delete(p.Name, p.Domain, p.Path)
		}
		return nil, nil
	}
	methods["Storage.clearCookies"] = func(f *Frontend, r *request) (any, error) {
		var u *url.URL
		if err := f.in.onPage(func(c *browser.Context) error { u = pageURL(c); return nil }); err != nil {
			return nil, err
		}
		b := f.in.page.Browser()
		if j := b.Jar(); j != nil {
			for _, c := range siteCookies(b, u) {
				j.Delete(c.Name, c.Domain, c.Path)
			}
		}
		return nil, nil
	}

	// localStorage and sessionStorage (session)
	type itemParams struct {
		Session            bool
		Key, Value, OldKey string
	}
	storage := func(fn func(c *browser.Context, p itemParams) any) handler {
		return func(f *Frontend, r *request) (any, error) {
			p, err := decode[itemParams](r)
			if err != nil {
				return nil, err
			}
			var res any
			err = f.in.onPage(func(c *browser.Context) error { res = fn(c, p); return nil })
			return res, err
		}
	}
	methods["Storage.getItems"] = storage(func(c *browser.Context, p itemParams) any {
		items := c.StorageItems(p.Session)
		if items == nil {
			items = [][2]string{}
		}
		return map[string]any{"origin": c.Origin(), "items": items}
	})
	methods["Storage.setItem"] = storage(func(c *browser.Context, p itemParams) any {
		if p.OldKey != "" && p.OldKey != p.Key {
			c.RemoveStorageItem(p.Session, p.OldKey)
		}
		c.SetStorageItem(p.Session, p.Key, p.Value)
		return nil
	})
	methods["Storage.removeItem"] = storage(func(c *browser.Context, p itemParams) any {
		c.RemoveStorageItem(p.Session, p.Key)
		return nil
	})
	methods["Storage.clearItems"] = storage(func(c *browser.Context, p itemParams) any {
		c.ClearStorage(p.Session)
		return nil
	})

	// IndexedDB
	methods["Storage.getIndexedDB"] = func(f *Frontend, r *request) (any, error) {
		dbs := []idbDatabase{}
		err := f.in.onPage(func(c *browser.Context) error {
			for _, d := range c.IndexedDB() {
				db := idbDatabase{Name: d.Name, Version: d.Version, Stores: []idbStore{}}
				for _, s := range d.Stores {
					st := idbStore{Name: s.Name, KeyPath: s.KeyPath, AutoIncrement: s.AutoIncrement, Records: s.Records, Indexes: []idbIndex{}}
					for _, ix := range s.Indexes {
						st.Indexes = append(st.Indexes, idbIndex(ix))
					}
					db.Stores = append(db.Stores, st)
				}
				dbs = append(dbs, db)
			}
			return nil
		})
		return map[string]any{"databases": dbs}, err
	}
	methods["Storage.getIndexedDBRecords"] = func(f *Frontend, r *request) (any, error) {
		p, err := decode[struct {
			DB, Store   string
			Skip, Count int
		}](r)
		if err != nil {
			return nil, err
		}
		if p.Count <= 0 {
			p.Count = 100
		}
		var res map[string]any
		err = f.in.onPage(func(c *browser.Context) error {
			recs, total, err := c.IndexedDBRecords(p.DB, p.Store, p.Skip, p.Count)
			out := make([]idbRecord, len(recs))
			for i, rec := range recs {
				out[i] = idbRecord(rec)
			}
			res = map[string]any{"records": out, "total": total}
			return err
		})
		return res, err
	}
	methods["Storage.deleteIndexedDB"] = func(f *Frontend, r *request) (any, error) {
		p, err := decode[struct{ DB string }](r)
		if err != nil {
			return nil, err
		}
		return nil, f.in.onPage(func(c *browser.Context) error { c.DeleteIndexedDB(p.DB); return nil })
	}

	// the origin private file system
	methods["Storage.getFileSystem"] = func(f *Frontend, r *request) (any, error) {
		var root *fsEntry
		err := f.in.onPage(func(c *browser.Context) error {
			if e, ok := c.OPFS(); ok {
				root = fsEntryOf(e)
			}
			return nil
		})
		return map[string]any{"root": root}, err
	}
	methods["Storage.readFile"] = func(f *Frontend, r *request) (any, error) {
		p, err := decode[struct{ Path []string }](r)
		if err != nil {
			return nil, err
		}
		var res map[string]any
		err = f.in.onPage(func(c *browser.Context) error {
			data, typ, err := c.ReadOPFSFile(p.Path)
			if err != nil {
				return err
			}
			const limit = 4 << 20
			size := len(data)
			if len(data) > limit {
				data = data[:limit]
			}
			res = bodyResult(data, typ)
			res["size"], res["truncated"] = size, size > limit
			return nil
		})
		return res, err
	}
	methods["Storage.removeFile"] = func(f *Frontend, r *request) (any, error) {
		p, err := decode[struct{ Path []string }](r)
		if err != nil {
			return nil, err
		}
		return nil, f.in.onPage(func(c *browser.Context) error { return c.RemoveOPFSEntry(p.Path) })
	}
}

// IndexedDB databases, as the frontend sees them (browser.IndexedDBDatabase)
type idbDatabase struct {
	Name    string     `json:"name"`
	Version float64    `json:"version"`
	Stores  []idbStore `json:"stores"`
}

type idbStore struct {
	Name          string     `json:"name"`
	KeyPath       string     `json:"keyPath"`
	AutoIncrement bool       `json:"autoIncrement"`
	Indexes       []idbIndex `json:"indexes"`
	Records       int        `json:"records"`
}

type idbIndex struct {
	Name       string `json:"name"`
	KeyPath    string `json:"keyPath"`
	Unique     bool   `json:"unique"`
	MultiEntry bool   `json:"multiEntry"`
}

type idbRecord struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type fsEntry struct {
	Name     string     `json:"name"`
	Kind     string     `json:"kind"` // file or directory
	Size     int64      `json:"size"`
	Modified float64    `json:"modified"`
	Children []*fsEntry `json:"children,omitzero"`
}

func fsEntryOf(e browser.OPFSEntry) *fsEntry {
	fe := &fsEntry{Name: e.Name, Kind: "file", Size: e.Size, Modified: ms(e.Modified)}
	if e.Dir {
		fe.Kind = "directory"
		fe.Children = []*fsEntry{}
	}
	for _, k := range e.Children {
		fe.Children = append(fe.Children, fsEntryOf(k))
	}
	return fe
}
