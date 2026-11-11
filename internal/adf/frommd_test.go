package adf

import (
	"strings"
	"testing"
)

func TestFromMDDropsUnsafeHrefs(t *testing.T) {
	for _, md := range []string{"[x](javascript:alert(1))", "[y](data:text/html,hi)", "<javascript:x>", "![z](JavaScript:x)"} {
		b, err := FromMarkdown(md)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), `"link"`) {
			t.Errorf("%q kept a link mark: %s", md, b)
		}
	}
	b, err := FromMarkdown("[ok](https://a.b)")
	if err != nil || !strings.Contains(string(b), `"link"`) {
		t.Errorf("safe link lost: %s %v", b, err)
	}
}
