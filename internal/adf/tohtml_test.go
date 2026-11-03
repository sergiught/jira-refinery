package adf

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
)

func mustHTML(t *testing.T, doc string) string {
	t.Helper()
	h, ok, err := ToHTML(json.RawMessage(doc))
	if err != nil || !ok {
		t.Fatalf("ToHTML ok=%v err=%v", ok, err)
	}
	return h
}

func TestToHTMLTLC10(t *testing.T) {
	raw, err := os.ReadFile("testdata/tlc10.json")
	if err != nil {
		t.Fatal(err)
	}
	var env struct {
		Fields struct {
			Description json.RawMessage `json:"description"`
		} `json:"fields"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatal(err)
	}
	h, ok, err := ToHTML(env.Fields.Description)
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	for _, c := range []string{"panel--info", "panel--success", "panel--note"} {
		if strings.Count(h, `<div class="panel `+c+`">`) != 1 {
			t.Errorf("want one %s in %s", c, h)
		}
	}
	if strings.Contains(h, "Unknown macro") || strings.Contains(h, "{{") {
		t.Errorf("broken wiki output: %s", h)
	}
	if !regexp.MustCompile(`<code>[^<]*\{id\}[^<]*</code>`).MatchString(h) {
		t.Errorf("{id} not inside code: %s", h)
	}
	if !strings.Contains(h, "<h2>Context</h2>") {
		t.Errorf("heading missing: %s", h)
	}
}

func TestToHTMLEscaping(t *testing.T) {
	h := mustHTML(t, `{"type":"doc","content":[{"type":"paragraph","content":[
	 {"type":"text","text":"<script>alert(1)</script>"},
	 {"type":"text","text":"<b>x</b>","marks":[{"type":"code"}]},
	 {"type":"text","text":"l","marks":[{"type":"link","attrs":{"href":"https://e.com/\"><script>"}}]}]},
	 {"type":"codeBlock","attrs":{"language":"go\"><script>"},"content":[{"type":"text","text":"<script>"}]}]}`)
	if strings.Contains(h, "<script") {
		t.Fatalf("unescaped: %s", h)
	}
	if !strings.Contains(h, "<code>&lt;b&gt;x&lt;/b&gt;</code>") {
		t.Fatalf("code: %s", h)
	}
	if strings.Contains(h, "language-") {
		t.Fatalf("bad language accepted: %s", h)
	}
}

func TestToHTMLLinks(t *testing.T) {
	h := mustHTML(t, `{"type":"doc","content":[{"type":"paragraph","content":[
	 {"type":"text","text":"bad","marks":[{"type":"link","attrs":{"href":"javascript:alert(1)"}}]},
	 {"type":"text","text":"good","marks":[{"type":"link","attrs":{"href":"https://e.com"}}]},
	 {"type":"inlineCard","attrs":{"url":"javascript:x"}},
	 {"type":"inlineCard","attrs":{"url":"https://c.io/x"}}]}]}`)
	if strings.Contains(h, `href="javascript`) || !strings.Contains(h, "bad") {
		t.Fatalf("js link: %s", h)
	}
	if !strings.Contains(h, `<a href="https://e.com">good</a>`) || !strings.Contains(h, `<a href="https://c.io/x">`) {
		t.Fatalf("links: %s", h)
	}
}

func TestToHTMLUnsupported(t *testing.T) {
	for _, d := range []string{
		`{"type":"doc","content":[{"type":"mediaSingle","content":[{"type":"media","attrs":{"id":"x"}}]}]}`,
		`{"type":"doc","content":[{"type":"paragraph","content":[{"type":"unknownInline"}]}]}`,
		`{"type":"doc","content":[{"type":"taskList"}]}`,
	} {
		_, ok, err := ToHTML(json.RawMessage(d))
		if ok || err != nil {
			t.Errorf("%s: ok=%v err=%v", d, ok, err)
		}
	}
	if _, ok, _ := ToHTML(nil); ok {
		t.Error("nil should be !ok")
	}
}

func TestToHTMLTableListsCode(t *testing.T) {
	h := mustHTML(t, `{"type":"doc","content":[
	 {"type":"table","content":[
	  {"type":"tableRow","content":[{"type":"tableHeader","attrs":{"colspan":2},"content":[{"type":"paragraph","content":[{"type":"text","text":"H"}]}]}]},
	  {"type":"tableRow","content":[{"type":"tableCell","attrs":{"rowspan":2},"content":[{"type":"paragraph","content":[{"type":"text","text":"c"}]}]}]}]},
	 {"type":"orderedList","attrs":{"order":3},"content":[{"type":"listItem","content":[
	   {"type":"paragraph","content":[{"type":"text","text":"a"}]},
	   {"type":"bulletList","content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"b"}]}]}]}]}]},
	 {"type":"codeBlock","attrs":{"language":"c++"},"content":[{"type":"text","text":"a<b"}]},
	 {"type":"panel","attrs":{"panelType":"custom"},"content":[{"type":"paragraph","content":[{"type":"text","text":"p"}]}]}]}`)
	for _, w := range []string{
		`<table>`, `<th colspan="2"><p>H</p></th>`, `<td rowspan="2"><p>c</p></td>`,
		`<ol start="3"><li><p>a</p><ul><li><p>b</p></li></ul></li></ol>`,
		`<pre><code class="language-c++">a&lt;b</code></pre>`,
		`<div class="panel panel--note"><p>p</p></div>`,
	} {
		if !strings.Contains(h, w) {
			t.Errorf("missing %q in %s", w, h)
		}
	}
}

func TestToHTMLInline(t *testing.T) {
	h := mustHTML(t, `{"type":"doc","content":[{"type":"paragraph","content":[
	 {"type":"text","text":"b","marks":[{"type":"strong"},{"type":"em"}]},
	 {"type":"text","text":"c","marks":[{"type":"textColor","attrs":{"color":"#f00"}},{"type":"strike"},{"type":"underline"},{"type":"subsup","attrs":{"type":"sup"}}]},
	 {"type":"hardBreak"},
	 {"type":"mention","attrs":{"text":"@Al"}},
	 {"type":"emoji","attrs":{"shortName":":x:"}},
	 {"type":"status","attrs":{"text":"DONE"}},
	 {"type":"date","attrs":{"timestamp":"1582152559000"}}]}]}`)
	for _, w := range []string{`<strong><em>b</em></strong>`, `<u><s>c</s></u>`, `<sup>`, `<br>`, `<span class="mention">@Al</span>`, `:x:`, `DONE`, `2020-02-19`} {
		if !strings.Contains(h, w) {
			t.Errorf("missing %q in %s", w, h)
		}
	}
}
