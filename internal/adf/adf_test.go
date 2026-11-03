package adf

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestToMarkdownNull(t *testing.T) {
	for _, in := range []json.RawMessage{nil, []byte("null"), []byte(`{"type":"doc","version":1,"content":[]}`)} {
		md, un, err := ToMarkdown(in)
		if md != "" || len(un) != 0 || err != nil {
			t.Fatalf("%q: got %q %v %v", in, md, un, err)
		}
	}
}

func TestRoundTrip(t *testing.T) {
	cases := map[string]string{
		"h1":          "# One",
		"h2":          "## Two",
		"h3":          "### Three",
		"h4":          "#### Four",
		"h5":          "##### Five",
		"h6":          "###### Six",
		"paragraphs":  "one\n\ntwo",
		"bullets":     "- a\n- b",
		"ordered":     "1. a\n2. b",
		"nested":      "- a\n  - b\n    1. c\n    2. d\n  - e\n- f",
		"code":        "```go\nfmt.Println(1)\n\nx := 2\n```",
		"code nolang": "```\nplain\n```",
		"bold":        "a **b** c",
		"italic":      "a *b* c",
		"inline":      "a `b` c",
		"link":        "see [here](https://x.io/a) ok",
		"nested mark": "[**bold** and *it*](https://x.io)",
		"strong em":   "***both***",
		"quote":       "> q1\n>\n> q2",
		"rule":        "a\n\n---\n\nb",
		"hardbreak":   "a\\\nb",
		"mixed":       "## T\n\ntext **b**\n\n- x\n- y\n\n> q\n\n---\n\n```sh\nls\n```",
	}
	for name, md := range cases {
		t.Run(name, func(t *testing.T) {
			doc, err := FromMarkdown(md)
			if err != nil {
				t.Fatal(err)
			}
			got, un, err := ToMarkdown(doc)
			if err != nil || len(un) != 0 {
				t.Fatalf("err=%v un=%v", err, un)
			}
			if strings.TrimSpace(got) != md {
				t.Fatalf("got %q want %q\ndoc=%s", got, md, doc)
			}
		})
	}
}

func TestFromMarkdownEmpty(t *testing.T) {
	doc, err := FromMarkdown("")
	if err != nil || string(doc) != `{"type":"doc","version":1,"content":[]}` {
		t.Fatalf("%s %v", doc, err)
	}
}

func TestToMarkdownUnsupported(t *testing.T) {
	doc := `{"type":"doc","version":1,"content":[
	 {"type":"table","content":[{"type":"tableRow","content":[
	   {"type":"tableCell","content":[{"type":"paragraph","content":[{"type":"text","text":"c1"}]}]},
	   {"type":"tableCell","content":[{"type":"paragraph","content":[{"type":"text","text":"c2"}]}]}]}]},
	 {"type":"panel","attrs":{"panelType":"info"},"content":[{"type":"paragraph","content":[{"type":"text","text":"careful"}]}]},
	 {"type":"panel","content":[{"type":"paragraph","content":[{"type":"text","text":"again"}]}]}
	]}`
	md, un, err := ToMarkdown([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(un, []string{"panel", "table"}) {
		t.Fatalf("un=%v", un)
	}
	for _, s := range []string{"c1", "c2", "careful", "again"} {
		if !strings.Contains(md, s) {
			t.Fatalf("missing %q in %q", s, md)
		}
	}
}

func TestToMarkdownInline(t *testing.T) {
	doc := `{"type":"doc","version":1,"content":[{"type":"paragraph","content":[
	 {"type":"mention","attrs":{"id":"1","text":"@Dana"}},{"type":"text","text":" "},
	 {"type":"mention","attrs":{"id":"2","text":"Bo"}},{"type":"text","text":" "},
	 {"type":"inlineCard","attrs":{"url":"https://j/x"}},{"type":"text","text":" "},
	 {"type":"emoji","attrs":{"shortName":":smile:","text":"😄"}},
	 {"type":"emoji","attrs":{"shortName":":x:"}}]}]}`
	md, un, err := ToMarkdown([]byte(doc))
	if err != nil || !reflect.DeepEqual(un, []string{"emoji", "mention"}) {
		t.Fatal(err, un)
	}
	if want := "@Dana @Bo <https://j/x> 😄:x:"; strings.TrimSpace(md) != want {
		t.Fatalf("got %q want %q", md, want)
	}
}

func TestToMarkdownMention(t *testing.T) {
	doc := `{"type":"doc","version":1,"content":[{"type":"paragraph","content":[{"type":"mention","attrs":{"id":"1","text":"@Dana"}}]}]}`
	md, _, _ := ToMarkdown([]byte(doc))
	if strings.TrimSpace(md) != "@Dana" {
		t.Fatalf("%q", md)
	}
}

func TestTemplateHeadings(t *testing.T) {
	raw, err := FromMarkdown("## Context\nx\n## Ask\ny\n## Acceptance criteria\n- a\n")
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		Content []struct {
			Type  string
			Attrs struct{ Level int }
		}
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatal(err)
	}
	var types []string
	for _, n := range d.Content {
		types = append(types, n.Type)
		if n.Type == "heading" && n.Attrs.Level != 2 {
			t.Fatalf("level %d", n.Attrs.Level)
		}
	}
	want := []string{"heading", "paragraph", "heading", "paragraph", "heading", "bulletList"}
	if !reflect.DeepEqual(types, want) {
		t.Fatalf("%v", types)
	}
}

func paraDoc(inline string) []byte {
	return []byte(`{"type":"doc","version":1,"content":[{"type":"paragraph","content":[` + inline + `]}]}`)
}

func canon(t *testing.T, b []byte) string {
	t.Helper()
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	out, _ := json.Marshal(v)
	return string(out)
}

func TestLiteralRoundTrip(t *testing.T) {
	tokens := []string{"*", "_", "[", "]", `\`, "`", "#", "-", "+", ">", "1.", "1)", "&", "~", "&amp;", "<b>", "![](x)", "_foo_"}
	var texts []string
	for _, tok := range tokens {
		texts = append(texts, tok+" x", "x "+tok+" y", "x"+tok+"y", "x "+tok)
	}
	for _, text := range texts {
		t.Run(text, func(t *testing.T) {
			tj, _ := json.Marshal(text)
			in := paraDoc(`{"type":"text","text":` + string(tj) + `}`)
			md, un, err := ToMarkdown(in)
			if err != nil || len(un) != 0 {
				t.Fatal(err, un)
			}
			out, err := FromMarkdown(md)
			if err != nil {
				t.Fatal(err)
			}
			if canon(t, in) != canon(t, out) {
				t.Fatalf("md=%q\nin =%s\nout=%s", md, in, out)
			}
		})
	}
}

func TestLinkHrefAndEdgeWhitespace(t *testing.T) {
	href := "https://en.wikipedia.org/wiki/A_(b) c"
	in := paraDoc(`{"type":"text","text":"w","marks":[{"type":"link","attrs":{"href":"` + href + `"}}]}`)
	md, _, _ := ToMarkdown(in)
	out, _ := FromMarkdown(md)
	if canon(t, in) != canon(t, out) {
		t.Fatalf("md=%q out=%s", md, out)
	}

	in = paraDoc(`{"type":"text","text":"bold ","marks":[{"type":"strong"}]},{"type":"text","text":"x"}`)
	md, _, _ = ToMarkdown(in)
	if strings.TrimSpace(md) != "**bold** x" {
		t.Fatalf("%q", md)
	}
}

func TestUnknownMarkAndMisc(t *testing.T) {
	in := paraDoc(`{"type":"text","text":"gone","marks":[{"type":"strike"}]},{"type":"hardBreak"}`)
	md, un, _ := ToMarkdown(in)
	if !reflect.DeepEqual(un, []string{"mark:strike"}) || strings.TrimSpace(md) != "gone" {
		t.Fatalf("%q %v", md, un)
	}
	out, _ := FromMarkdown("![](http://i/x.png)")
	if !strings.Contains(string(out), `"text":"http://i/x.png"`) {
		t.Fatalf("%s", out)
	}
	for _, md := range []string{"a ![](x) b", "**\\*\\***", "`` ``"} {
		out, _ := FromMarkdown(md)
		if strings.Contains(string(out), `"text":""`) {
			t.Fatalf("%q: %s", md, out)
		}
	}
}

func checkCodeExclusive(t *testing.T, doc json.RawMessage) {
	t.Helper()
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if x["type"] == "text" {
				ms, _ := x["marks"].([]any)
				hasCode, other := false, false
				for _, m := range ms {
					switch m.(map[string]any)["type"] {
					case "code":
						hasCode = true
					case "link":
					default:
						other = true
					}
				}
				if hasCode && other {
					t.Errorf("code combined with other mark: %v", x)
				}
			}
			for _, c := range x {
				walk(c)
			}
		case []any:
			for _, c := range x {
				walk(c)
			}
		}
	}
	var v any
	if err := json.Unmarshal(doc, &v); err != nil {
		t.Fatal(err)
	}
	walk(v)
}

func markTypes(t *testing.T, doc json.RawMessage, text string) []string {
	t.Helper()
	var d struct {
		Content []struct {
			Content []struct {
				Text  string `json:"text"`
				Marks []struct {
					Type  string         `json:"type"`
					Attrs map[string]any `json:"attrs"`
				} `json:"marks"`
			} `json:"content"`
		} `json:"content"`
	}
	if err := json.Unmarshal(doc, &d); err != nil {
		t.Fatal(err)
	}
	for _, p := range d.Content {
		for _, n := range p.Content {
			if n.Text == text {
				var out []string
				for _, m := range n.Marks {
					out = append(out, m.Type)
					if m.Type == "link" && m.Attrs["href"] != "https://example.com" {
						t.Errorf("href = %v", m.Attrs["href"])
					}
				}
				return out
			}
		}
	}
	t.Fatalf("text %q not found in %s", text, doc)
	return nil
}

func TestCodeMarkExclusive(t *testing.T) {
	cases := []struct {
		md, text string
		want     []string
	}{
		{"**Backend (`x.go`):** y", "x.go", []string{"code"}},
		{"**Backend (`x.go`):** y", "Backend (", []string{"strong"}},
		{"**Backend (`x.go`):** y", "):", []string{"strong"}},
		{"*a `b` c*", "b", []string{"code"}},
		{"[`pkg`](https://example.com)", "pkg", []string{"link", "code"}},
		{"**[`pkg`](https://example.com)**", "pkg", []string{"link", "code"}},
	}
	for _, c := range cases {
		doc, err := FromMarkdown(c.md)
		if err != nil {
			t.Fatal(err)
		}
		checkCodeExclusive(t, doc)
		if got := markTypes(t, doc, c.text); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q %q: marks = %v, want %v", c.md, c.text, got, c.want)
		}
	}
	multi := "1. **Backend (`internal/app/assess.go`):** replace the flag\n\n*a `b` c* and ***`z` bold***\n\n- [`pkg`](https://example.com) ~~x~~ `q`\n"
	doc, err := FromMarkdown(multi)
	if err != nil {
		t.Fatal(err)
	}
	checkCodeExclusive(t, doc)
}

func TestInlineNodesFlaggedAndCardRoundTrips(t *testing.T) {
	doc := `{"type":"doc","version":1,"content":[{"type":"paragraph","content":[
	 {"type":"mention","attrs":{"id":"1","text":"@Dana"}},{"type":"text","text":" see "},
	 {"type":"inlineCard","attrs":{"url":"https://example.com/x"}},{"type":"text","text":" "},
	 {"type":"emoji","attrs":{"shortName":":smile:","text":"😄"}}]}]}`
	md, un, err := ToMarkdown([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(un, []string{"emoji", "mention"}) {
		t.Fatalf("un=%v", un)
	}
	if !strings.Contains(md, "<https://example.com/x>") {
		t.Fatalf("md=%q", md)
	}
	back, err := FromMarkdown(md)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(back), `"type":"link","attrs":{"href":"https://example.com/x"}`) {
		t.Fatalf("back=%s", back)
	}
}

const panelMD = "> [!info]\n>\n> ## Context\n>\n> Finance cannot see fees.\n>\n> - a\n> - b\n\n> [!success]\n>\n> ## Acceptance criteria\n>\n> - CSV has a fee column\n> - Totals match"

func TestPanelRoundTrip(t *testing.T) {
	doc, err := FromMarkdown(panelMD)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(doc), `"type":"panel","attrs":{"panelType":"info"}`) || !strings.Contains(string(doc), `"panelType":"success"`) {
		t.Fatalf("doc=%s", doc)
	}
	got, un, err := ToMarkdown(doc)
	if err != nil || len(un) != 0 {
		t.Fatalf("err=%v un=%v", err, un)
	}
	if got != panelMD {
		t.Fatalf("got %q want %q", got, panelMD)
	}
}

func TestPanelToMarkdownExact(t *testing.T) {
	doc := `{"type":"doc","version":1,"content":[{"type":"panel","attrs":{"panelType":"warning"},"content":[
	 {"type":"heading","attrs":{"level":2},"content":[{"type":"text","text":"Risks"}]},
	 {"type":"paragraph","content":[{"type":"text","text":"careful"}]}]}]}`
	md, un, err := ToMarkdown([]byte(doc))
	if err != nil || len(un) != 0 {
		t.Fatal(err, un)
	}
	if want := "> [!warning]\n>\n> ## Risks\n>\n> careful"; md != want {
		t.Fatalf("got %q want %q", md, want)
	}
}

func TestPanelCustomUnsupported(t *testing.T) {
	doc := `{"type":"doc","version":1,"content":[{"type":"panel","attrs":{"panelType":"custom"},"content":[{"type":"paragraph","content":[{"type":"text","text":"x"}]}]}]}`
	md, un, _ := ToMarkdown([]byte(doc))
	if !reflect.DeepEqual(un, []string{"panel"}) || md != "x" {
		t.Fatalf("%q %v", md, un)
	}
}

func TestPanelNestedBlockquoteHoisted(t *testing.T) {
	doc, _ := FromMarkdown("> [!note]\n> > inner\n>\n> after")
	want := `{"type":"doc","version":1,"content":[{"type":"panel","attrs":{"panelType":"note"},"content":[{"type":"paragraph","content":[{"type":"text","text":"inner"}]},{"type":"paragraph","content":[{"type":"text","text":"after"}]}]}]}`
	if string(doc) != want {
		t.Fatalf("got %s", doc)
	}
}

func TestPanelMarkerSharesParagraph(t *testing.T) {
	doc, _ := FromMarkdown("> [!INFO]\n> same para\n> more")
	want := `{"type":"doc","version":1,"content":[{"type":"panel","attrs":{"panelType":"info"},"content":[{"type":"paragraph","content":[{"type":"text","text":"same para more"}]}]}]}`
	if string(doc) != want {
		t.Fatalf("got %s", doc)
	}
}

func TestPanelEmptyAndPlainQuote(t *testing.T) {
	doc, _ := FromMarkdown("> [!tip]")
	want := `{"type":"doc","version":1,"content":[{"type":"panel","attrs":{"panelType":"tip"},"content":[{"type":"paragraph"}]}]}`
	if string(doc) != want {
		t.Fatalf("got %s", doc)
	}
	doc, _ = FromMarkdown("> [!bogus]\n> x")
	if !strings.Contains(string(doc), `"type":"blockquote"`) {
		t.Fatalf("got %s", doc)
	}
}

func TestQuoteStartingWithMarkerStaysQuote(t *testing.T) {
	in := `{"type":"doc","version":1,"content":[{"type":"blockquote","content":[{"type":"paragraph","content":[{"type":"text","text":"[!info]"}]}]}]}`
	md, un, err := ToMarkdown([]byte(in))
	if err != nil || len(un) != 0 {
		t.Fatal(err, un)
	}
	if md != `> \[!info\]` {
		t.Fatalf("md=%q", md)
	}
	out, _ := FromMarkdown(md)
	if canon(t, []byte(in)) != canon(t, out) {
		t.Fatalf("out=%s", out)
	}
}

// Panels are only valid at the top level of an ADF doc.
func TestPanelOnlyTopLevel(t *testing.T) {
	for _, in := range []string{"> quote\n>\n> > [!info]\n> > x", "- > [!info]\n  > x"} {
		doc, err := FromMarkdown(in)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(doc), `"type":"panel"`) {
			t.Fatalf("%q produced a nested panel: %s", in, doc)
		}
	}
}

// The marker must not merge with a first block that cannot interrupt a paragraph.
func TestPanelFirstBlockRoundTrip(t *testing.T) {
	for _, first := range []string{
		`{"type":"orderedList","attrs":{"order":2},"content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}]}`,
		`{"type":"rule"}`,
	} {
		in := `{"type":"doc","version":1,"content":[{"type":"panel","attrs":{"panelType":"info"},"content":[` + first +
			`,{"type":"paragraph","content":[{"type":"text","text":"x"}]}]}]}`
		md, un, err := ToMarkdown([]byte(in))
		if err != nil || len(un) != 0 {
			t.Fatal(err, un)
		}
		out, err := FromMarkdown(md)
		if err != nil {
			t.Fatal(err)
		}
		if canon(t, []byte(in)) != canon(t, out) {
			t.Fatalf("md=%q\nout=%s", md, out)
		}
	}
}
