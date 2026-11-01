package adf

import (
	"encoding/json"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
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
			add(node{Type: "text", Text: string(v.Segment.Value(c.src)), Marks: marks})
			if v.HardLineBreak() {
				out = append(out, node{Type: "hardBreak"})
			} else if v.SoftLineBreak() {
				add(node{Type: "text", Text: " ", Marks: marks})
			}
		case *ast.String:
			add(node{Type: "text", Text: string(v.Value), Marks: marks})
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
			m := node{Type: "link", Attrs: map[string]any{"href": string(v.Destination)}}
			for _, n := range c.inlines(ch, with(m)) {
				add(n)
			}
		case *ast.Image:
			m := node{Type: "link", Attrs: map[string]any{"href": string(v.Destination)}}
			for _, n := range c.inlines(ch, with(m)) {
				add(n)
			}
		case *ast.AutoLink:
			u := string(v.URL(c.src))
			add(node{Type: "text", Text: string(v.Label(c.src)), Marks: with(node{Type: "link", Attrs: map[string]any{"href": u}})})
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
