package adf

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

type doc struct {
	Type    string `json:"type"`
	Version int    `json:"version"`
	Content []node `json:"content"`
}

// FromMarkdown converts Markdown (CommonMark via goldmark) to an ADF doc.
func FromMarkdown(md string) (json.RawMessage, error) {
	src := []byte(md)
	root := goldmark.New().Parser().Parse(text.NewReader(src))
	c := &converter{src: src}
	d := doc{Type: "doc", Version: 1, Content: c.blocks(root)}
	if d.Content == nil {
		d.Content = []node{}
	}
	return json.Marshal(d)
}

type converter struct{ src []byte }

func (c *converter) blocks(parent ast.Node) []node {
	var out []node
	for ch := parent.FirstChild(); ch != nil; ch = ch.NextSibling() {
		if n, ok := c.block(ch); ok {
			out = append(out, n)
		}
	}
	return out
}

func (c *converter) block(n ast.Node) (node, bool) {
	switch v := n.(type) {
	case *ast.Paragraph, *ast.TextBlock:
		return node{Type: "paragraph", Content: c.inlines(n, nil)}, true
	case *ast.Heading:
		return node{Type: "heading", Attrs: map[string]any{"level": v.Level}, Content: c.inlines(n, nil)}, true
	case *ast.List:
		t := "bulletList"
		var attrs map[string]any
		if v.IsOrdered() {
			t = "orderedList"
			if v.Start != 1 {
				attrs = map[string]any{"order": v.Start}
			}
		}
		var items []node
		for it := v.FirstChild(); it != nil; it = it.NextSibling() {
			content := c.blocks(it)
			if len(content) == 0 {
				content = []node{{Type: "paragraph"}}
			}
			items = append(items, node{Type: "listItem", Content: content})
		}
		return node{Type: t, Attrs: attrs, Content: items}, true
	case *ast.FencedCodeBlock:
		var attrs map[string]any
		if lang := string(v.Language(c.src)); lang != "" {
			attrs = map[string]any{"language": lang}
		}
		return c.code(n, attrs), true
	case *ast.CodeBlock:
		return c.code(n, nil), true
	case *ast.Blockquote:
		// ADF allows panels only at the top level of the doc.
		if _, top := v.Parent().(*ast.Document); top {
			if pt := c.panelType(v); pt != "" {
				content := c.panelBlocks(v)
				if len(content) == 0 {
					content = []node{{Type: "paragraph"}}
				}
				return node{Type: "panel", Attrs: map[string]any{"panelType": pt}, Content: content}, true
			}
		}
		content := c.blocks(n)
		if len(content) == 0 {
			content = []node{{Type: "paragraph"}}
		}
		return node{Type: "blockquote", Content: content}, true
	case *ast.ThematicBreak:
		return node{Type: "rule"}, true
	case *ast.HTMLBlock:
		var sb strings.Builder
		for i := 0; i < v.Lines().Len(); i++ {
			l := v.Lines().At(i)
			sb.Write(l.Value(c.src))
		}
		return node{Type: "paragraph", Content: []node{{Type: "text", Text: strings.TrimSpace(sb.String())}}}, true
	}
	return node{}, false
}

// panelType returns the lowercase panel type if the blockquote's first line is
// exactly a `[!type]` marker, and strips that line from the AST.
func (c *converter) panelType(q *ast.Blockquote) string {
	p, ok := q.FirstChild().(*ast.Paragraph)
	if !ok || p.Lines().Len() == 0 {
		return ""
	}
	l := p.Lines().At(0)
	line := strings.ToLower(strings.TrimSpace(string(l.Value(c.src))))
	if !strings.HasPrefix(line, "[!") || !strings.HasSuffix(line, "]") {
		return ""
	}
	pt := line[2 : len(line)-1]
	if !panelTypes[pt] {
		return ""
	}
	for ch := p.FirstChild(); ch != nil; {
		next := ch.NextSibling()
		t, isText := ch.(*ast.Text)
		p.RemoveChild(p, ch)
		if isText && (t.SoftLineBreak() || t.HardLineBreak()) {
			break
		}
		ch = next
	}
	if p.FirstChild() == nil {
		q.RemoveChild(q, p)
	}
	return pt
}

// panelBlocks converts a panel's children, hoisting nested blockquotes
// (ADF panels cannot contain them).
func (c *converter) panelBlocks(parent ast.Node) []node {
	var out []node
	for ch := parent.FirstChild(); ch != nil; ch = ch.NextSibling() {
		if q, ok := ch.(*ast.Blockquote); ok {
			out = append(out, c.panelBlocks(q)...)
		} else if n, ok := c.block(ch); ok {
			out = append(out, n)
		}
	}
	return out
}

func (c *converter) code(n ast.Node, attrs map[string]any) node {
	var sb strings.Builder
	lines := n.Lines()
	for i := 0; i < lines.Len(); i++ {
		l := lines.At(i)
		sb.Write(l.Value(c.src))
	}
	out := node{Type: "codeBlock", Attrs: attrs}
	if s := strings.TrimSuffix(sb.String(), "\n"); s != "" {
		out.Content = []node{{Type: "text", Text: s}}
	}
	return out
}

func (c *converter) inlines(parent ast.Node, marks []node) []node {
	var out []node
	add := func(n node) {
		if n.Type == "text" {
			if n.Text == "" {
				return
			}
			n.Marks = codeExclusive(n.Marks)
		}
		if n.Type == "text" && len(out) > 0 {
			last := &out[len(out)-1]
			if last.Type == "text" && sameMarks(last.Marks, n.Marks) {
				last.Text += n.Text
				return
			}
		}
		out = append(out, n)
	}
	with := func(m node) []node {
		return append(append([]node{}, marks...), m)
	}
	for ch := parent.FirstChild(); ch != nil; ch = ch.NextSibling() {
		switch v := ch.(type) {
		case *ast.Text:
			add(node{Type: "text", Text: decode(v.Segment.Value(c.src)), Marks: marks})
			if v.HardLineBreak() {
				out = append(out, node{Type: "hardBreak"})
			} else if v.SoftLineBreak() {
				add(node{Type: "text", Text: " ", Marks: marks})
			}
		case *ast.String:
			add(node{Type: "text", Text: decode(v.Value), Marks: marks})
		case *ast.CodeSpan:
			var sb strings.Builder
			for t := v.FirstChild(); t != nil; t = t.NextSibling() {
				if tt, ok := t.(*ast.Text); ok {
					sb.Write(tt.Segment.Value(c.src))
				}
			}
			add(node{Type: "text", Text: strings.ReplaceAll(sb.String(), "\n", " "), Marks: with(node{Type: "code"})})
		case *ast.Emphasis:
			t := "em"
			if v.Level >= 2 {
				t = "strong"
			}
			for _, n := range c.inlines(ch, with(node{Type: t})) {
				add(n)
			}
		case *ast.Link:
			lm := linkMarks(string(v.Destination), with, marks)
			for _, n := range c.inlines(ch, lm) {
				add(n)
			}
		case *ast.Image:
			lm := linkMarks(string(v.Destination), with, marks)
			kids := c.inlines(ch, lm)
			if len(kids) == 0 {
				kids = []node{{Type: "text", Text: string(v.Destination), Marks: lm}}
			}
			for _, n := range kids {
				add(n)
			}
		case *ast.AutoLink:
			u := string(v.URL(c.src))
			add(node{Type: "text", Text: string(v.Label(c.src)), Marks: linkMarks(u, with, marks)})
		case *ast.RawHTML:
			var sb strings.Builder
			for i := 0; i < v.Segments.Len(); i++ {
				s := v.Segments.At(i)
				sb.Write(s.Value(c.src))
			}
			add(node{Type: "text", Text: sb.String(), Marks: marks})
		}
	}
	return out
}

// codeExclusive drops every mark but link from a code-marked run, as JIRA
// rejects code combined with any other mark.
func codeExclusive(marks []node) []node {
	hasCode := false
	for _, m := range marks {
		if m.Type == "code" {
			hasCode = true
		}
	}
	if !hasCode {
		return marks
	}
	var out []node
	for _, m := range marks {
		if m.Type == "code" || m.Type == "link" {
			out = append(out, m)
		}
	}
	return out
}

func sameMarks(a, b []node) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !sameMark(a[i], b[i]) {
			return false
		}
	}
	return true
}

// decode resolves backslash escapes and character references in a text segment.
func decode(b []byte) string {
	var sb strings.Builder
	for i := 0; i < len(b); i++ {
		switch {
		case b[i] == '\\' && i+1 < len(b) && isPunct(b[i+1]):
			sb.WriteByte(b[i+1])
			i++
		case b[i] == '&':
			if j := bytes.IndexByte(b[i:], ';'); j > 0 && j <= 32 {
				ref := b[i : i+j+1]
				if dec := util.ResolveNumericReferences(util.ResolveEntityNames(ref)); !bytes.Equal(dec, ref) {
					sb.Write(dec)
					i += j
					continue
				}
			}
			sb.WriteByte('&')
		default:
			sb.WriteByte(b[i])
		}
	}
	return sb.String()
}

func isPunct(c byte) bool {
	return c > 32 && c < 127 && (c < '0' || c > '9') && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z')
}

// safeHref reports whether u uses a scheme that is safe to store as a link.
func safeHref(u string) bool {
	u = strings.ToLower(strings.TrimSpace(u))
	return strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "mailto:")
}

// linkMarks adds a link mark for href, or none when the scheme is unsafe.
func linkMarks(href string, with func(node) []node, marks []node) []node {
	if !safeHref(href) {
		return marks
	}
	return with(node{Type: "link", Attrs: map[string]any{"href": href}})
}
