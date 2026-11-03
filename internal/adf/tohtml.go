package adf

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	langRe         = regexp.MustCompile(`^[A-Za-z0-9_+-]+$`)
	htmlPanelTypes = map[string]bool{"info": true, "note": true, "tip": true, "success": true, "warning": true, "error": true}
	errUnsupped    = fmt.Errorf("unsupported adf node")
)

// ToHTML renders ADF as HTML. ok is false when the document contains a node
// type with no HTML rendering here (media, extensions, task lists, ...), so the
// caller can fall back to another rendering. All text and attributes are
// escaped; the caller should still sanitise the result.
func ToHTML(doc json.RawMessage) (out string, ok bool, err error) {
	if t := bytes.TrimSpace(doc); len(t) == 0 || string(t) == "null" {
		return "", false, nil
	}
	var root node
	if err := json.Unmarshal(doc, &root); err != nil {
		return "", false, fmt.Errorf("parse adf: %w", err)
	}
	if root.Type != "doc" {
		return "", false, nil
	}
	var b strings.Builder
	if err := htmlBlocks(&b, root.Content); err != nil {
		return "", false, nil
	}
	return b.String(), true, nil
}

func htmlBlocks(b *strings.Builder, nodes []node) error {
	for _, n := range nodes {
		if err := htmlBlock(b, n); err != nil {
			return err
		}
	}
	return nil
}

func wrap(b *strings.Builder, open string, children []node, closeTag string, inline bool) error {
	b.WriteString(open)
	var err error
	if inline {
		err = htmlInlines(b, children)
	} else {
		err = htmlBlocks(b, children)
	}
	b.WriteString(closeTag)
	return err
}

func intAttr(n node, key string) int {
	switch v := n.Attrs[key].(type) {
	case float64:
		return int(v)
	case string:
		i, _ := strconv.Atoi(v)
		return i
	}
	return 0
}

func htmlBlock(b *strings.Builder, n node) error {
	switch n.Type {
	case "paragraph":
		return wrap(b, "<p>", n.Content, "</p>", true)
	case "heading":
		l := intAttr(n, "level")
		if l < 1 || l > 6 {
			l = 1
		}
		tag := "h" + strconv.Itoa(l)
		return wrap(b, "<"+tag+">", n.Content, "</"+tag+">", true)
	case "bulletList":
		return wrap(b, "<ul>", n.Content, "</ul>", false)
	case "orderedList":
		open := "<ol>"
		if o := intAttr(n, "order"); o > 1 {
			open = `<ol start="` + strconv.Itoa(o) + `">`
		}
		return wrap(b, open, n.Content, "</ol>", false)
	case "listItem":
		return wrap(b, "<li>", n.Content, "</li>", false)
	case "codeBlock":
		open := "<pre><code>"
		if l := n.str("language"); langRe.MatchString(l) {
			open = `<pre><code class="language-` + l + `">`
		}
		var t strings.Builder
		for _, c := range n.Content {
			if c.Type != "text" {
				return errUnsupped
			}
			t.WriteString(c.Text)
		}
		b.WriteString(open + html.EscapeString(t.String()) + "</code></pre>")
		return nil
	case "blockquote":
		return wrap(b, "<blockquote>", n.Content, "</blockquote>", false)
	case "rule":
		b.WriteString("<hr>")
		return nil
	case "table":
		return wrap(b, "<table>", n.Content, "</table>", false)
	case "tableRow":
		return wrap(b, "<tr>", n.Content, "</tr>", false)
	case "tableHeader", "tableCell":
		tag := "td"
		if n.Type == "tableHeader" {
			tag = "th"
		}
		open := "<" + tag
		if c := intAttr(n, "colspan"); c > 1 {
			open += ` colspan="` + strconv.Itoa(c) + `"`
		}
		if r := intAttr(n, "rowspan"); r > 1 {
			open += ` rowspan="` + strconv.Itoa(r) + `"`
		}
		return wrap(b, open+">", n.Content, "</"+tag+">", false)
	case "panel":
		pt := n.str("panelType")
		if !htmlPanelTypes[pt] {
			pt = "note"
		}
		return wrap(b, `<div class="panel panel--`+pt+`">`, n.Content, "</div>", false)
	}
	return errUnsupped
}

func htmlInlines(b *strings.Builder, nodes []node) error {
	for _, n := range nodes {
		if err := htmlInline(b, n); err != nil {
			return err
		}
	}
	return nil
}

func safeURL(u string, mailto bool) bool {
	l := strings.ToLower(strings.TrimSpace(u))
	return strings.HasPrefix(l, "http://") || strings.HasPrefix(l, "https://") || (mailto && strings.HasPrefix(l, "mailto:"))
}

func htmlInline(b *strings.Builder, n node) error {
	switch n.Type {
	case "text":
		var open, closeTag string
		has := map[string]node{}
		for _, m := range n.Marks {
			has[m.Type] = m
		}
		add := func(o, c string) { open += o; closeTag = c + closeTag }
		// outermost first
		if m, ok := has["link"]; ok && safeURL(m.str("href"), true) {
			add(`<a href="`+html.EscapeString(strings.TrimSpace(m.str("href")))+`">`, "</a>")
		}
		if m, ok := has["subsup"]; ok {
			if m.str("type") == "sub" {
				add("<sub>", "</sub>")
			} else {
				add("<sup>", "</sup>")
			}
		}
		if _, ok := has["underline"]; ok {
			add("<u>", "</u>")
		}
		if _, ok := has["strike"]; ok {
			add("<s>", "</s>")
		}
		if _, ok := has["strong"]; ok {
			add("<strong>", "</strong>")
		}
		if _, ok := has["em"]; ok {
			add("<em>", "</em>")
		}
		if _, ok := has["code"]; ok {
			add("<code>", "</code>")
		}
		b.WriteString(open + html.EscapeString(n.Text) + closeTag)
	case "hardBreak":
		b.WriteString("<br>")
	case "mention":
		b.WriteString(`<span class="mention">` + html.EscapeString(n.str("text")) + "</span>")
	case "emoji":
		t := n.str("text")
		if t == "" {
			t = n.str("shortName")
		}
		b.WriteString(html.EscapeString(t))
	case "inlineCard":
		u := n.str("url")
		if safeURL(u, false) {
			eu := html.EscapeString(strings.TrimSpace(u))
			b.WriteString(`<a href="` + eu + `">` + eu + "</a>")
		} else {
			b.WriteString(html.EscapeString(u))
		}
	case "status":
		b.WriteString(html.EscapeString(n.str("text")))
	case "date":
		var ms int64
		switch v := n.Attrs["timestamp"].(type) {
		case string:
			ms, _ = strconv.ParseInt(v, 10, 64)
		case float64:
			ms = int64(v)
		}
		b.WriteString(time.UnixMilli(ms).UTC().Format("2006-01-02"))
	default:
		return errUnsupped
	}
	return nil
}
