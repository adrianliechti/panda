package browser

import (
	"fmt"
	"strings"
	"testing"
)

func TestInspectMatchedStyles(t *testing.T) {
	b := New(Options{Transport: storageSite{}})
	defer b.Close()
	p := storagePage(t, b, "https://a.test/")
	eval(t, p, `document.head.innerHTML = '<style>body { color: red; font-size: 20px } p { margin: 0 4px; color: blue } @media (min-width: 1px) { .x { color: green !important } }</style>';
		document.body.innerHTML = '<p class="x" style="padding: 2px">hi</p>'; ''`)
	var got string
	_ = p.Do(func(c *Context) {
		el, _ := c.QuerySelector(c.Document(), "p")
		rules, inherited := c.MatchedStyles(el)
		var b strings.Builder
		for _, r := range rules {
			if r.Origin == "user-agent" {
				continue
			}
			fmt.Fprintf(&b, "%s %q %v:", r.Origin, r.Selector, r.Conditions)
			for _, d := range r.Declarations {
				fmt.Fprintf(&b, " %s=%s", d.Name, d.Value)
				if d.Important {
					b.WriteString("!")
				}
				if d.Overridden {
					b.WriteString("(x)")
				}
			}
			b.WriteString("\n")
		}
		for _, in := range inherited {
			for _, r := range in.Rules {
				if r.Origin == "user-agent" {
					continue
				}
				fmt.Fprintf(&b, "from %s %q:", in.From.Data, r.Selector)
				for _, d := range r.Declarations {
					fmt.Fprintf(&b, " %s=%s", d.Name, d.Value)
					if d.Overridden {
						b.WriteString("(x)")
					}
				}
				b.WriteString("\n")
			}
		}
		for _, kv := range c.ComputedStyle(el) {
			if kv[0] == "color" || kv[0] == "font-size" {
				fmt.Fprintf(&b, "%s: %s\n", kv[0], kv[1])
			}
		}
		got = b.String()
	})
	want := `inline "" []: padding=2px
author ".x" [@media (min-width: 1px)]: color=green!
author "p" []: margin=0px 4px color=blue(x)
from body "body": color=red(x) font-size=20px
color: rgb(0, 128, 0)
font-size: 20px
`
	if got != want {
		t.Errorf("styles:\n%s\nwant:\n%s", got, want)
	}
}

func TestInspectStorage(t *testing.T) {
	b := New(Options{Transport: storageSite{}})
	defer b.Close()
	p := storagePage(t, b, "https://a.test/")
	eval(t, p, `localStorage.setItem('a', '1'); localStorage.setItem('b', '2'); sessionStorage.setItem('s', 'x'); ''`)
	await(t, p, `(async () => {
		const root = await navigator.storage.getDirectory();
		const dir = await root.getDirectoryHandle('docs', { create: true });
		const f = await dir.getFileHandle('note.txt', { create: true });
		const w = await f.createWritable(); await w.write('hello'); await w.close();
		await root.getFileHandle('empty.bin', { create: true });
		return 'ok';
	})()`)
	await(t, p, `(async () => {`+idbHelpers+`
		const db = await open('shop');
		const tx = db.transaction('s', 'readwrite');
		tx.objectStore('s').put({ id: 2, tag: 'b', when: new Date(0), list: [1, 'two'] });
		tx.objectStore('s').put({ id: 1, tag: 'a' });
		await new Promise((ok) => tx.oncomplete = ok);
		return 'ok';
	})()`)
	_ = p.Do(func(c *Context) {
		if got := fmt.Sprint(c.StorageItems(false)); got != "[[a 1] [b 2]]" {
			t.Errorf("localStorage %s", got)
		}
		c.SetStorageItem(false, "c", "3")
		c.RemoveStorageItem(false, "a")
		if got := fmt.Sprint(c.StorageItems(false)); got != "[[b 2] [c 3]]" {
			t.Errorf("localStorage after edits %s", got)
		}
		c.ClearStorage(true)
		if got := c.StorageItems(true); len(got) != 0 {
			t.Errorf("sessionStorage after clear %v", got)
		}

		root, ok := c.OPFS()
		if !ok || len(root.Children) != 2 || root.Size != 5 || !root.Children[0].Dir || root.Children[0].Children[0].Name != "note.txt" {
			t.Errorf("OPFS %+v", root)
		}
		data, typ, err := c.ReadOPFSFile([]string{"docs", "note.txt"})
		if string(data) != "hello" || typ != "text/plain" || err != nil {
			t.Errorf("read %q %q %v", data, typ, err)
		}
		if err := c.RemoveOPFSEntry([]string{"docs"}); err != nil {
			t.Error(err)
		}
		if root, _ := c.OPFS(); len(root.Children) != 1 {
			t.Errorf("OPFS after remove %+v", root)
		}

		dbs := c.IndexedDB()
		if len(dbs) != 1 || dbs[0].Name != "shop" || len(dbs[0].Stores) != 1 || dbs[0].Stores[0].KeyPath != "id" ||
			dbs[0].Stores[0].Records != 2 || len(dbs[0].Stores[0].Indexes) != 1 {
			t.Errorf("IndexedDB %+v", dbs)
		}
		recs, total, err := c.IndexedDBRecords("shop", "s", 0, -1)
		if err != nil || total != 2 {
			t.Fatal(err, total)
		}
		want := `[{1 {id: 1, tag: "a"}} {2 {id: 2, tag: "b", when: Date(1970-01-01T00:00:00.000Z), list: [1, "two"]}}]`
		if got := fmt.Sprint(recs); got != want {
			t.Errorf("records %s\nwant %s", got, want)
		}
	})
	if got := eval(t, p, `localStorage.getItem('c') + sessionStorage.length`); got != "30" {
		t.Errorf("the page sees %s", got)
	}
}
