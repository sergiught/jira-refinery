package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/sergiught/jira-refinery/internal/build"
)

func TestWriteStartupNoKey(t *testing.T) {
	var b bytes.Buffer
	writeStartup(&b, startupInfo{Version: "1.2.3", Addr: "http://127.0.0.1:7812/"})
	out := b.String()
	for _, want := range []string{"http://127.0.0.1:7812/", "1.2.3", "Ctrl-C"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %q", want, out)
		}
	}
	for _, bad := range []string{"key=", "sign"} {
		if strings.Contains(out, bad) {
			t.Errorf("unexpected %q in %q", bad, out)
		}
	}
	if strings.Contains(out, "\x1b[") {
		t.Errorf("ANSI escape in buffer output: %q", out)
	}
}

func TestWriteStartupShowKey(t *testing.T) {
	var b bytes.Buffer
	writeStartup(&b, startupInfo{Version: "v", Addr: "http://127.0.0.1:1/?key=abc", ShowKey: true})
	out := b.String()
	for _, want := range []string{"?key=abc", "don't share"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %q", want, out)
		}
	}
	if strings.Contains(out, "\x1b[") {
		t.Errorf("ANSI escape in buffer output: %q", out)
	}
}

func TestStartupAddr(t *testing.T) {
	addr, show := startupAddr(7812, "tok", true)
	if addr != "http://127.0.0.1:7812/" || show {
		t.Errorf("opened: got %q %v", addr, show)
	}
	addr, show = startupAddr(7812, "tok", false)
	if addr != "http://127.0.0.1:7812/?key=tok" || !show {
		t.Errorf("not opened: got %q %v", addr, show)
	}
}

func TestShortVersion(t *testing.T) {
	oldV, oldC := build.Version, build.Commit
	t.Cleanup(func() { build.Version, build.Commit = oldV, oldC })
	build.Version, build.Commit = "v1.2.3", "abcdef0"
	if got := shortVersion(); got != "v1.2.3" {
		t.Fatalf("release: got %q", got)
	}
	build.Version, build.Commit = "dev", "50bd8ce6d8dc"
	if got := shortVersion(); got != "dev 50bd8ce" {
		t.Fatalf("dev: got %q", got)
	}
}
