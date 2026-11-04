package web

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// foldersEnv builds a temp home with a few folders and returns the env.
func foldersEnv(t *testing.T) (*env, string) {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"code/api", "code/web", ".hidden", "other"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(home, "other"), filepath.Join(home, "code", "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "code", "file.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return setupHome(t, home), home
}

func jstr(v string) string { b, _ := json.Marshal(v); return string(b) }

func TestInfoHome(t *testing.T) {
	e, home := foldersEnv(t)
	_, body := e.do(t, "GET", "/api/info", "")
	if !strings.Contains(body, `"home":`+jstr(home)) {
		t.Fatalf("info: %s", body)
	}
}

func TestFoldersAddListRemove(t *testing.T) {
	e, home := foldersEnv(t)
	e.open(t)
	api := filepath.Join(home, "code", "api")
	resp, body := e.do(t, "POST", "/api/folders", `{"path":`+jstr(api)+`}`)
	if resp.StatusCode != 200 || !strings.Contains(body, `"path":`+jstr(api)) {
		t.Fatalf("add: %d %s", resp.StatusCode, body)
	}
	_, body = e.do(t, "GET", "/api/folders?selection=", "")
	var fs struct {
		Launch struct{ Path string }
		Board  []struct {
			Path string
			OK   bool
		}
		Chat []struct{ Path string }
	}
	if err := json.Unmarshal([]byte(body), &fs); err != nil || fs.Launch.Path != "/tmp/folder" || len(fs.Board) != 1 || fs.Board[0].Path != api || !fs.Board[0].OK || fs.Chat == nil {
		t.Fatalf("list: %s", body)
	}
	if resp, body := e.do(t, "DELETE", "/api/folders", `{"path":`+jstr(api)+`}`); resp.StatusCode != 200 {
		t.Fatalf("remove: %d %s", resp.StatusCode, body)
	}
	_, body = e.do(t, "GET", "/api/folders", "")
	if !strings.Contains(body, `"board":[]`) {
		t.Fatalf("after remove: %s", body)
	}
}

func TestFoldersAddErrors(t *testing.T) {
	e, home := foldersEnv(t)
	e.open(t)
	for name, c := range map[string]struct{ path, want string }{
		"missing": {filepath.Join(home, "nope"), "does not exist"},
		"hidden":  {filepath.Join(home, ".hidden"), "hidden folder"},
		"home":    {home, "your whole home folder"},
		"outside": {"/usr", "not inside your home folder"},
	} {
		resp, body := e.do(t, "POST", "/api/folders", `{"path":`+jstr(c.path)+`}`)
		if resp.StatusCode != 400 || !strings.Contains(body, c.want) {
			t.Errorf("%s: %d %s", name, resp.StatusCode, body)
		}
	}
}

func TestFoldersAddNoBoard(t *testing.T) {
	e, home := foldersEnv(t)
	resp, body := e.do(t, "POST", "/api/folders", `{"path":`+jstr(filepath.Join(home, "other"))+`}`)
	if resp.StatusCode != 409 {
		t.Fatalf("no board: %d %s", resp.StatusCode, body)
	}
}

func TestFsDirs(t *testing.T) {
	e, home := foldersEnv(t)
	get := func(p string) (int, string) {
		resp, body := e.do(t, "GET", "/api/fs/dirs?path="+url.QueryEscape(p), "")
		return resp.StatusCode, body
	}
	type dirs struct {
		Path, Reason string
		Allowed      bool
		Dirs         []struct{ Name, Path string }
	}
	parse := func(body string) dirs {
		var d dirs
		if err := json.Unmarshal([]byte(body), &d); err != nil {
			t.Fatalf("%v: %s", err, body)
		}
		return d
	}

	code, body := get(filepath.Join(home, "code"))
	d := parse(body)
	if code != 200 || !d.Allowed || len(d.Dirs) != 2 || d.Dirs[0].Name != "api" || d.Dirs[1].Path != filepath.Join(home, "code", "web") {
		t.Fatalf("code: %d %s", code, body)
	}

	// home itself: listed (hidden and files skipped) but not allowed.
	code, body = get(home)
	d = parse(body)
	if code != 200 || d.Allowed || d.Reason == "" || len(d.Dirs) != 2 {
		t.Fatalf("home: %d %s", code, body)
	}
	// empty path defaults to home.
	if code, body = get(""); code != 200 || parse(body).Path != home {
		t.Fatalf("default: %d %s", code, body)
	}
	// a symlink pointing outside home is rejected after resolution.
	out := t.TempDir()
	if err := os.Symlink(out, filepath.Join(home, "escape")); err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string]string{
		"outside": "/usr", "hidden": filepath.Join(home, ".hidden"), "escape": filepath.Join(home, "escape"),
		"missing": filepath.Join(home, "nope"), "relative": "code", "file": filepath.Join(home, "code", "file.txt"),
	} {
		if code, body := get(p); code != 400 {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
}

func TestChatReturnsAddedAndRejected(t *testing.T) {
	e, home := foldersEnv(t)
	e.open(t)
	e.svc.SetRunner(&blockRunner{release: make(chan struct{})})
	api := filepath.Join(home, "code", "api")
	msg := "look at " + api + " and " + filepath.Join(home, ".hidden")
	resp, body := e.do(t, "POST", "/api/chat", `{"selection":"epic:PAY-1","message":`+jstr(msg)+`}`)
	var out struct {
		Added    []string
		Rejected []struct{ Path, Reason string }
	}
	if resp.StatusCode != 202 || json.Unmarshal([]byte(body), &out) != nil || len(out.Added) != 1 || out.Added[0] != api ||
		len(out.Rejected) != 1 || out.Rejected[0].Reason != "hidden folder" || !strings.Contains(body, `"added"`) || !strings.Contains(body, `"rejected"`) {
		t.Fatalf("chat: %d %s", resp.StatusCode, body)
	}
}
