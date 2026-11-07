package folders

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestUnsafe(t *testing.T) {
	home := "/h/u"
	prot := []string{"/h/u/.config/refinery", "/h/u/.local/share/refinery"}
	tests := []struct {
		wd   string
		want bool
	}{
		{"/", true},
		{"/h/u", true},
		{"/h", true},
		{"/h/u/.config", true},
		{"/h/u/.config/refinery", true},
		{"/h/u/proj", false},
		{"/h/u/.config-x", false},
		{"/h/u/proj/sub", false},
		{"/tmp/x", false},
	}
	for _, tt := range tests {
		if got := Unsafe(tt.wd, home, prot); got != tt.want {
			t.Errorf("Unsafe(%q) = %v, want %v", tt.wd, got, tt.want)
		}
	}
	if Unsafe("/tmp/x", "", nil) {
		t.Error("empty home/protected must not flag")
	}
}

func mk(t *testing.T, p string) string {
	t.Helper()
	if err := os.MkdirAll(p, 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestValidate(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	home := mk(t, filepath.Join(root, "home"))
	proj := mk(t, filepath.Join(home, "proj"))
	sub := mk(t, filepath.Join(proj, "sub"))
	mk(t, filepath.Join(home, ".ssh"))
	mk(t, filepath.Join(proj, ".git"))
	data := mk(t, filepath.Join(home, "data", "refinery"))
	outside := mk(t, filepath.Join(root, "outside"))
	file := filepath.Join(proj, "f.txt")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	inlink := filepath.Join(home, "inlink")
	if err := os.Symlink(proj, inlink); err != nil {
		t.Fatal(err)
	}
	prot := []string{data}

	ok := []struct{ raw, want string }{
		{proj, proj},
		{"  " + proj + "  ", proj},
		{"~/proj", proj},
		{"file://" + proj, proj},
		{proj + "/sub/../sub/", sub},
		{inlink, proj},
	}
	for _, tt := range ok {
		got, err := Validate(tt.raw, home, prot)
		if err != nil || got != tt.want {
			t.Errorf("Validate(%q) = %q, %v; want %q", tt.raw, got, err, tt.want)
		}
	}
	got, err := Validate("file://"+filepath.Join(home, "pro%6A"), home, prot)
	if err != nil || got != proj {
		t.Errorf("url-decoded: %q %v", got, err)
	}

	missing := []string{filepath.Join(home, "nope"), file, "relative/dir", ""}
	for _, raw := range missing {
		if _, err := Validate(raw, home, prot); !errors.Is(err, ErrMissing) {
			t.Errorf("Validate(%q) err = %v, want ErrMissing", raw, err)
		}
	}
	notAllowed := []string{
		home, "~", root, "/", outside, link, filepath.Join(home, ".ssh"),
		filepath.Join(proj, ".git"), data, filepath.Join(home, "data"),
	}
	for _, raw := range notAllowed {
		_, err := Validate(raw, home, prot)
		if !errors.Is(err, ErrNotAllowed) {
			t.Errorf("Validate(%q) err = %v, want ErrNotAllowed", raw, err)
		}
	}
	if _, err := Validate(home, home, prot); !errors.Is(err, ErrNotAllowed) || !strings.Contains(err.Error(), "your whole home folder") {
		t.Errorf("home err = %v", err)
	}
	if _, err := Validate("/", home, prot); err == nil || !strings.Contains(err.Error(), ReasonOutsideHome) {
		t.Errorf("root err = %v", err)
	}
	_, err = Validate(".", home, prot)
	if err == nil {
		t.Error("relative must fail")
	}
}

func TestFindPaths(t *testing.T) {
	tests := []struct {
		msg  string
		want []string
	}{
		{"look at /a/b and ~/c, then ~ or / or file:///x/y.", []string{"/a/b", "~/c", "file:///x/y"}},
		{"~5 min and ~. also ~/", []string{"~/"}},
		{`see "/q/r" (/s/t) <~/u> and /a/b again`, []string{"/q/r", "/s/t", "~/u", "/a/b"}},
		{"not a path a/b or http://x/y or x~/z", nil},
		{"end /p/q?! and `/bt`", []string{"/p/q", "/bt"}},
		{"line\n/one\t~/two", []string{"/one", "~/two"}},
		{"", nil},
	}
	for _, tt := range tests {
		got := FindPaths(tt.msg)
		if !reflect.DeepEqual(got, tt.want) {
			t.Errorf("FindPaths(%q) = %q, want %q", tt.msg, got, tt.want)
		}
	}
}
