package web

import (
	"regexp"
	"strings"
	"testing"
)

func TestStaticEmbedded(t *testing.T) {
	e := setup(t)
	files := map[string][]string{
		"/":                  {"text/html"},
		"/static/styles.css": {"text/css"},
		"/static/api.js":     {"text/javascript", "application/javascript"},
		"/static/state.js":   {"text/javascript", "application/javascript"},
		"/static/app.js":     {"text/javascript", "application/javascript"},
		"/static/epics.js":   {"text/javascript", "application/javascript"},
		"/static/tickets.js": {"text/javascript", "application/javascript"},
		"/static/dom.js":     {"text/javascript", "application/javascript"},
		"/static/drafts.js":  {"text/javascript", "application/javascript"},
		"/static/detail.js":  {"text/javascript", "application/javascript"},
	}
	for path, types := range files {
		resp, body := e.do(t, "GET", path, "")
		if resp.StatusCode != 200 {
			t.Errorf("%s: status %d", path, resp.StatusCode)
			continue
		}
		ct := resp.Header.Get("Content-Type")
		ok := false
		for _, want := range types {
			if strings.HasPrefix(ct, want) {
				ok = true
			}
		}
		if !ok {
			t.Errorf("%s: content type %q, want one of %v", path, ct, types)
		}
		if len(body) == 0 {
			t.Errorf("%s: empty body", path)
		}
	}
	_, idx := e.do(t, "GET", "/", "")
	if !regexp.MustCompile(`<script[^>]*type="module"[^>]*src="/static/app\.js"`).MatchString(idx) {
		t.Errorf("index.html does not load app.js as a module:\n%s", idx)
	}
	if regexp.MustCompile(`(?i)\son[a-z]+=`).MatchString(idx) {
		t.Error("index.html has inline event handlers")
	}
}
