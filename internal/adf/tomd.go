// Package adf converts between Atlassian Document Format (ADF) and Markdown.
package adf

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// node is a generic ADF node (and mark: Type + Attrs).
type node struct {
	Type    string         `json:"type"`
	Attrs   map[string]any `json:"attrs,omitempty"`
	Content []node         `json:"content,omitempty"`
	Text    string         `json:"text,omitempty"`
	Marks   []node         `json:"marks,omitempty"`
}

func (n node) str(key string) string {
	s, _ := n.Attrs[key].(string)
	return s
}

type renderer struct {
	unsupported map[string]bool
}

// ToMarkdown converts ADF JSON to Markdown. unsupported lists node types that had no
// Markdown equivalent (deduped, sorted); their text content is kept as plain paragraphs.
func ToMarkdown(doc json.RawMessage) (md string, unsupported []string, err error) {
	if len(bytes.TrimSpace(doc)) == 0 || string(bytes.TrimSpace(doc)) == "null" {
		return "", nil, nil
	}
	var root node
	if err := json.Unmarshal(doc, &root); err != nil {
		return "", nil, fmt.Errorf("parse adf: %w", err)
	}
	r := &renderer{unsupported: map[string]bool{}}
	md = r.blocks(root.Content)
	for t := range r.unsupported {
		unsupported = append(unsupported, t)
	}
	sort.Strings(unsupported)
	return md, unsupported, nil
}

func (r *renderer) blocks(nodes []node) string {
	var parts []string
	for _, n := range nodes {
		if s, ok := r.block(n); ok {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "\n\n")
}

func (r *renderer) block(n node) (string, bool) {
	switch n.Type {
	case "paragraph":
		return r.inlines(n.Content), true
	case "heading":
		level := 1
		if f, ok := n.Attrs["level"].(float64); ok && f >= 1 && f <= 6 {
			level = int(f)
		}
		return strings.Repeat("#", level) + " " + r.inlines(n.Content), true
	case "bulletList":
		return r.list(n, false), true
	case "orderedList":
		return r.list(n, true), true
	case "codeBlock":
		var sb strings.Builder
		for _, c := range n.Content {
			sb.WriteString(c.Text)
		}
		code := strings.TrimSuffix(sb.String(), "\n")
		fence := "```"
		for strings.Contains(code, fence) {
			fence += "`"
		}
		return fence + n.str("language") + "\n" + code + "\n" + fence, true
	case "blockquote":
		return quote(r.blocks(n.Content)), true
	case "panel":
		if pt := n.str("panelType"); panelTypes[pt] {
			// Blank line after the marker so the first block can't merge into its paragraph.
			return quote("[!" + pt + "]\n\n" + r.blocks(n.Content)), true
		}
		r.unsupported[n.Type] = true
		s := r.blocks(n.Content)
		return s, s != ""
	case "rule":
		return "---", true
	case "table":
		r.unsupported[n.Type] = true
		var rows []string
		for _, row := range n.Content {
			var cells []string
			for _, cell := range row.Content {
				cells = append(cells, strings.TrimSpace(plain(cell)))
			}
			rows = append(rows, strings.Join(cells, " | "))
		}
		return strings.Join(rows, "\n\n"), len(rows) > 0
	default:
		r.unsupported[n.Type] = true
		if len(n.Content) > 0 {
			s := r.blocks(n.Content)
			return s, s != ""
		}
		if t := n.str("text"); t != "" {
			return t, true
		}
		return "", false
	}
}

// panelTypes are the ADF panelType values rendered as `> [!type]` blockquotes.
var panelTypes = map[string]bool{"info": true, "note": true, "tip": true, "success": true, "warning": true, "error": true}

// quote prefixes every line of s with "> " (">" alone on blank lines).
func quote(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if l == "" {
			lines[i] = ">"
		} else {
			lines[i] = "> " + l
		}
	}
	return strings.Join(lines, "\n")
}

// plain flattens a node to its text, joining blocks with spaces.
func plain(n node) string {
	if n.Type == "hardBreak" {
		return " "
	}
	if n.Text != "" {
		return n.Text
	}
	if t := n.str("text"); t != "" {
		return t
	}
	var parts []string
	for _, c := range n.Content {
		if s := plain(c); s != "" {
			parts = append(parts, s)
		}
	}
	sep := ""
	if len(n.Content) > 0 && n.Content[0].Type == "paragraph" || n.Type == "tableCell" || n.Type == "tableHeader" {
		sep = " "
	}
	return strings.Join(parts, sep)
}

func (r *renderer) list(n node, ordered bool) string {
	start := 1
	if f, ok := n.Attrs["order"].(float64); ok {
		start = int(f)
	}
	var items []string
	for i, item := range n.Content {
		marker := "- "
		if ordered {
			marker = fmt.Sprintf("%d. ", start+i)
		}
		var parts []string
		sep := "\n\n"
		for j, c := range item.Content {
			s, ok := r.block(c)
			if !ok {
				continue
			}
			if j > 0 {
				if c.Type == "bulletList" || c.Type == "orderedList" {
					sep = "\n"
				} else {
					sep = "\n\n"
				}
				parts = append(parts, sep)
			}
			parts = append(parts, s)
		}
		body := strings.Join(parts, "")
		pad := strings.Repeat(" ", len(marker))
		lines := strings.Split(body, "\n")
		for k := range lines {
			if k == 0 {
				lines[k] = marker + lines[k]
			} else if lines[k] != "" {
				lines[k] = pad + lines[k]
			}
		}
		items = append(items, strings.Join(lines, "\n"))
	}
	return strings.Join(items, "\n")
}

func markRank(t string) int {
	switch t {
	case "link":
		return 0
	case "strong":
		return 1
	case "em":
		return 2
	}
	return -1
}

func markOpen(m node) string {
	switch m.Type {
	case "strong":
		return "**"
	case "em":
		return "*"
	case "link":
		return "["
	}
	return ""
}

func markClose(m node) string {
	switch m.Type {
	case "strong":
		return "**"
	case "em":
		return "*"
	case "link":
		return "](" + hrefDest(m.str("href")) + ")"
	}
	return ""
}

var escaper = strings.NewReplacer(`\`, `\\`, `*`, `\*`, "`", "\\`", `[`, `\[`, `]`, `\]`, `_`, `\_`, `~`, `\~`, `<`, `\<`)

var (
	entityRe  = regexp.MustCompile(`&(#?[A-Za-z0-9]+;)`)
	listNumRe = regexp.MustCompile(`^(\d+)([.)])`)
)

// escapeText escapes Markdown literals; lineStart also escapes block markers.
func escapeText(s string, lineStart bool) string {
	s = entityRe.ReplaceAllString(escaper.Replace(s), `\&$1`)
	if lineStart && s != "" {
		switch s[0] {
		case '#', '-', '+', '>':
			s = `\` + s
		default:
			if m := listNumRe.FindStringSubmatchIndex(s); m != nil {
				s = s[:m[4]] + `\` + s[m[4]:]
			}
		}
	}
	return s
}

func hrefDest(h string) string {
	if h == "" || strings.ContainsAny(h, " ()<>\n") {
		h = strings.NewReplacer("<", "%3C", ">", "%3E", "\n", "%0A").Replace(h)
		return "<" + h + ">"
	}
	return h
}

// prepInlines merges adjacent same-mark text nodes and moves edge whitespace
// of marked text outside the marks.
func prepInlines(nodes []node) []node {
	for len(nodes) > 0 && nodes[len(nodes)-1].Type == "hardBreak" {
		nodes = nodes[:len(nodes)-1]
	}
	var merged []node
	for _, n := range nodes {
		if n.Type == "text" && len(merged) > 0 {
			l := &merged[len(merged)-1]
			if l.Type == "text" && marksEqual(l.Marks, n.Marks) {
				l.Text += n.Text
				continue
			}
		}
		merged = append(merged, n)
	}
	var out []node
	for i, n := range merged {
		if n.Type != "text" || len(n.Marks) == 0 {
			out = append(out, n)
			continue
		}
		var prev, next []node
		if i > 0 && merged[i-1].Type == "text" {
			prev = merged[i-1].Marks
		}
		if i+1 < len(merged) && merged[i+1].Type == "text" {
			next = merged[i+1].Marks
		}
		lead, trail := "", ""
		text := n.Text
		if !marksWithin(n.Marks, prev) {
			t := strings.TrimLeft(text, " \t\n")
			lead, text = text[:len(text)-len(t)], t
		}
		if !marksWithin(n.Marks, next) {
			t := strings.TrimRight(text, " \t\n")
			trail, text = text[len(t):], t
		}
		if lead != "" {
			out = append(out, node{Type: "text", Text: lead})
		}
		if text != "" {
			out = append(out, node{Type: "text", Text: text, Marks: n.Marks})
		}
		if trail != "" {
			out = append(out, node{Type: "text", Text: trail})
		}
	}
	return out
}

func marksEqual(a, b []node) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Type != b[i].Type || a[i].str("href") != b[i].str("href") {
			return false
		}
	}
	return true
}

func (r *renderer) inlines(nodes []node) string {
	var sb strings.Builder
	var stack []node
	closeTo := func(n int) {
		for len(stack) > n {
			sb.WriteString(markClose(stack[len(stack)-1]))
			stack = stack[:len(stack)-1]
		}
	}
	for _, n := range prepInlines(nodes) {
		var text string
		var marks []node
		code := false
		switch n.Type {
		case "text":
			text = n.Text
			for _, m := range n.Marks {
				if m.Type == "code" {
					code = true
				} else if markRank(m.Type) >= 0 {
					marks = append(marks, m)
				} else {
					r.unsupported["mark:"+m.Type] = true
				}
			}
			sort.SliceStable(marks, func(i, j int) bool { return markRank(marks[i].Type) < markRank(marks[j].Type) })
		case "hardBreak":
			text = "\\\n"
			closeTo(0)
			sb.WriteString(text)
			continue
		case "mention":
			r.unsupported[n.Type] = true
			t := n.str("text")
			if !strings.HasPrefix(t, "@") {
				t = "@" + t
			}
			text = t
		case "inlineCard":
			text = "<" + n.str("url") + ">"
		case "emoji":
			r.unsupported[n.Type] = true
			text = n.str("text")
			if text == "" {
				text = n.str("shortName")
			}
		default:
			r.unsupported[n.Type] = true
			text = n.Text
			if text == "" {
				text = n.str("text")
			}
		}
		if n.Type != "text" {
			closeTo(0)
			sb.WriteString(text)
			continue
		}
		common := 0
		for common < len(stack) && common < len(marks) && sameMark(stack[common], marks[common]) {
			common++
		}
		closeTo(common)
		for _, m := range marks[common:] {
			sb.WriteString(markOpen(m))
			stack = append(stack, m)
		}
		if code {
			sb.WriteString(codeSpan(text))
		} else {
			s := sb.String()
			sb.WriteString(escapeText(text, s == "" || strings.HasSuffix(s, "\n")))
		}
	}
	closeTo(0)
	return sb.String()
}

func sameMark(a, b node) bool {
	return a.Type == b.Type && a.str("href") == b.str("href")
}

func codeSpan(s string) string {
	fence := "`"
	for strings.Contains(s, fence) {
		fence += "`"
	}
	if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") {
		s = " " + s + " "
	}
	return fence + s + fence
}

// marksWithin reports whether every mark of a also appears in b.
func marksWithin(a, b []node) bool {
	for _, m := range a {
		found := false
		for _, o := range b {
			if sameMark(m, o) {
				found = true
			}
		}
		if !found {
			return false
		}
	}
	return true
}
