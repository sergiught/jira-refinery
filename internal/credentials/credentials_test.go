package credentials

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
)

const site = "example.atlassian.net"

var pair = Creds{Email: "canary@example.test", Token: "s3cret-canary"}

func setEnv(t *testing.T, email, token string) {
	t.Helper()
	t.Setenv("JIRA_EMAIL", email)
	t.Setenv("JIRA_API_TOKEN", token)
}

func TestResolveEnvOnly(t *testing.T) {
	keyring.MockInitWithError(errors.New("boom"))
	setEnv(t, "env@example.test", "env-token")
	c, s, err := Resolve(site)
	if err != nil {
		t.Fatal(err)
	}
	if c != (Creds{"env@example.test", "env-token"}) || s != (Sources{SourceEnv, SourceEnv}) {
		t.Fatalf("got %+v %+v", c, s)
	}
}

func TestResolveKeyringOnly(t *testing.T) {
	keyring.MockInit()
	setEnv(t, "", "")
	if err := Save(site, pair); err != nil {
		t.Fatal(err)
	}
	c, s, err := Resolve(site)
	if err != nil {
		t.Fatal(err)
	}
	if c != pair || s != (Sources{SourceKeyring, SourceKeyring}) {
		t.Fatalf("got %+v %+v", c, s)
	}
}

func TestResolveMixed(t *testing.T) {
	keyring.MockInit()
	setEnv(t, "", "env-token")
	if err := Save(site, pair); err != nil {
		t.Fatal(err)
	}
	c, s, err := Resolve(site)
	if err != nil {
		t.Fatal(err)
	}
	if c != (Creds{pair.Email, "env-token"}) || s != (Sources{SourceKeyring, SourceEnv}) {
		t.Fatalf("got %+v %+v", c, s)
	}
}

func TestResolveEmptyEnvFallsThrough(t *testing.T) {
	keyring.MockInit()
	setEnv(t, "env@example.test", "")
	if err := Save(site, pair); err != nil {
		t.Fatal(err)
	}
	c, s, err := Resolve(site)
	if err != nil {
		t.Fatal(err)
	}
	if c != (Creds{"env@example.test", pair.Token}) || s != (Sources{SourceEnv, SourceKeyring}) {
		t.Fatalf("got %+v %+v", c, s)
	}
}

func TestResolveMissing(t *testing.T) {
	keyring.MockInit()
	setEnv(t, "", "")
	_, s, err := Resolve(site)
	if !errors.Is(err, ErrMissing) {
		t.Fatalf("err = %v", err)
	}
	if s != (Sources{SourceMissing, SourceMissing}) {
		t.Fatalf("sources = %+v", s)
	}
	if !strings.Contains(err.Error(), "refinery auth login") || !strings.Contains(err.Error(), site) {
		t.Fatalf("message = %q", err)
	}
}

func TestResolveUnavailable(t *testing.T) {
	keyring.MockInitWithError(errors.New("no dbus"))
	setEnv(t, "env@example.test", "")
	_, s, err := Resolve(site)
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(err.Error(), "JIRA_API_TOKEN") {
		t.Fatalf("message = %q", err)
	}
	if s != (Sources{SourceEnv, SourceMissing}) {
		t.Fatalf("sources = %+v", s)
	}
}

func TestResolveCorruptEntry(t *testing.T) {
	keyring.MockInit()
	setEnv(t, "", "")
	if err := keyring.Set("refinery", site, "not-json s3cret-canary"); err != nil {
		t.Fatal(err)
	}
	_, _, err := Resolve(site)
	if err == nil || !strings.Contains(err.Error(), "not valid") || strings.Contains(err.Error(), "s3cret-canary") {
		t.Fatalf("err = %v", err)
	}
}

func TestSaveUnavailable(t *testing.T) {
	keyring.MockInitWithError(errors.New("no dbus"))
	if err := Save(site, pair); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
}

func TestDelete(t *testing.T) {
	keyring.MockInit()
	if err := Save(site, pair); err != nil {
		t.Fatal(err)
	}
	if ok, err := Delete(site); !ok || err != nil {
		t.Fatalf("first delete = %v, %v", ok, err)
	}
	if ok, err := Delete(site); ok || err != nil {
		t.Fatalf("second delete = %v, %v", ok, err)
	}
}

func TestResolveKeyringTimeout(t *testing.T) {
	keyring.MockInit()
	setEnv(t, "", "")
	block := make(chan struct{})
	origGet, origTimeout := kGet, keyringTimeout
	kGet = func(string, string) (string, error) { <-block; return "", nil }
	keyringTimeout = 50 * time.Millisecond
	t.Cleanup(func() { close(block); kGet, keyringTimeout = origGet, origTimeout })

	done := make(chan error, 1)
	go func() { _, _, err := Resolve(site); done <- err }()
	select {
	case err := <-done:
		if !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "JIRA_API_TOKEN") {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Resolve did not return within 1s")
	}
}
