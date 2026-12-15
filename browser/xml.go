package browser

import (
	"encoding/xml"
	"errors"
	"io"
	"strings"

	"golang.org/x/net/html"
)

type xmlBuilder struct{ doc *html.Node }

func newXMLBuilder(doc *html.Node) *xmlBuilder { return &xmlBuilder{doc: doc} }

func (b *xmlBuilder) parse(src string) error {
	dec := xml.NewDecoder(strings.NewReader(src))
	dec.Strict = true
	dec.AutoClose = nil
	dec.Entity = xml.HTMLEntity
	cur := b.doc
	sawRoot := false
	for {
		tok, err := dec.RawToken()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if cur == b.doc && sawRoot {
				return errors.New("junk after document element")
			}
			sawRoot = true
			name := t.Name.Local
			if t.Name.Space != "" {
				name = t.Name.Space + ":" + name
			}
			ns := "\x00none"
			for _, a := range t.Attr {
				if a.Name.Space == "" && a.Name.Local == "xmlns" {
					ns = nsFromURI(a.Value)
				}
			}
			if ns == "" {
				ns = "\x00xhtml"
			}
			n := &html.Node{Type: html.ElementNode, Data: name, Namespace: ns}
			if ns == "\x00xhtml" {
				n.Namespace = ""
			}
			for _, a := range t.Attr {
				key := a.Name.Local
				if a.Name.Space != "" {
					key = a.Name.Space + ":" + key
				}
				n.Attr = append(n.Attr, html.Attribute{Key: key, Val: a.Value})
			}
			cur.AppendChild(n)
			cur = n
		case xml.EndElement:
			if cur.Parent == nil {
				return errors.New("unexpected end element")
			}
			cur = cur.Parent
		case xml.CharData:
			if cur == b.doc {
				continue
			}
			cur.AppendChild(newText(string(t)))
		case xml.Comment:
			cur.AppendChild(&html.Node{Type: html.CommentNode, Data: string(t)})
		case xml.ProcInst:
		case xml.Directive:
		}
	}
	if !sawRoot {
		return errors.New("no root element")
	}
	return nil
}
