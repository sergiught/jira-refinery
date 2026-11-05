package main

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"

	"github.com/sergiught/jira-refinery/internal/config"
	"github.com/sergiught/jira-refinery/internal/credentials"
	"github.com/sergiught/jira-refinery/internal/jira/jiratest"
)

const (
	canaryEmail = "canary@example.test"
	canaryToken = "s3cret-canary"
)

func writeCfg(t *testing.T, jiraURL string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yaml")
	body := "jira_url: " + jiraURL + "\nsize_field: T-Shirt Size\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func authSetup(t *testing.T) {
	t.Helper()
	keyring.MockInit()
	t.Setenv("JIRA_EMAIL", "")
	t.Setenv("JIRA_API_TOKEN", "")
}

func fakeJira(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(jiratest.New())
	t.Cleanup(srv.Close)
	return srv.URL
}

func rejectingJira(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func runAuth(t *testing.T, in string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	cmd := newRootCmd()
	var out, errb bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetIn(strings.NewReader(in))
	cmd.SetArgs(append([]string{"auth"}, args...))
	err = cmd.Execute()
	return out.String(), errb.String(), err
}

func siteOf(t *testing.T, p string) string {
	t.Helper()
	cfg, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Site()
}

func TestLoginSaves(t *testing.T) {
	authSetup(t)
	p := writeCfg(t, fakeJira(t))
	out, _, err := runAuth(t, canaryEmail+"\n"+canaryToken+"\n", "login", "--config", p)
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := credentials.Resolve(siteOf(t, p))
	if err != nil || c.Email != canaryEmail || c.Token != canaryToken {
		t.Fatalf("resolve: %v err=%v", c, err)
	}
	if !strings.Contains(out, "Saved JIRA credentials for 127.0.0.1:") {
		t.Errorf("stdout = %q", out)
	}
}

func TestLoginTrimsInput(t *testing.T) {
	authSetup(t)
	p := writeCfg(t, fakeJira(t))
	if _, _, err := runAuth(t, "  "+canaryEmail+" \n\t"+canaryToken+"  \r\n", "login", "--config", p); err != nil {
		t.Fatal(err)
	}
	c, _, err := credentials.Resolve(siteOf(t, p))
	if err != nil || c.Email != canaryEmail || c.Token != canaryToken {
		t.Fatalf("resolve: %v err=%v", c, err)
	}
}

func TestLoginRejectedKeepsOldEntry(t *testing.T) {
	authSetup(t)
	p := writeCfg(t, rejectingJira(t))
	site := siteOf(t, p)
	old := credentials.Creds{Email: "old@example.test", Token: "old-token"}
	if err := credentials.Save(site, old); err != nil {
		t.Fatal(err)
	}
	_, _, err := runAuth(t, canaryEmail+"\n"+canaryToken+"\n", "login", "--config", p)
	if err == nil || !strings.Contains(err.Error(), "nothing was saved") {
		t.Fatalf("err = %v", err)
	}
	c, _, rerr := credentials.Resolve(site)
	if rerr != nil || c != old {
		t.Fatalf("entry changed: %v err=%v", c, rerr)
	}
}

func TestLoginKeyringUnavailable(t *testing.T) {
	authSetup(t)
	keyring.MockInitWithError(errors.New("no secret service"))
	p := writeCfg(t, fakeJira(t))
	_, _, err := runAuth(t, canaryEmail+"\n"+canaryToken+"\n", "login", "--config", p)
	if !errors.Is(err, credentials.ErrUnavailable) || !strings.Contains(err.Error(), "JIRA_API_TOKEN") {
		t.Fatalf("err = %v", err)
	}
}

func TestLogout(t *testing.T) {
	authSetup(t)
	p := writeCfg(t, fakeJira(t))
	if err := credentials.Save(siteOf(t, p), credentials.Creds{Email: canaryEmail, Token: canaryToken}); err != nil {
		t.Fatal(err)
	}
	out, _, err := runAuth(t, "", "logout", "--config", p)
	if err != nil || !strings.Contains(out, "Removed JIRA credentials for") {
		t.Fatalf("first: out=%q err=%v", out, err)
	}
	out, _, err = runAuth(t, "", "logout", "--config", p)
	if err != nil || !strings.Contains(out, "No saved JIRA credentials") {
		t.Fatalf("second: out=%q err=%v", out, err)
	}
}

func TestStatusNeverPrintsSecrets(t *testing.T) {
	authSetup(t)
	t.Setenv("JIRA_API_TOKEN", "env-canary")
	p := writeCfg(t, fakeJira(t))
	if err := credentials.Save(siteOf(t, p), credentials.Creds{Email: canaryEmail, Token: canaryToken}); err != nil {
		t.Fatal(err)
	}
	out, errOut, err := runAuth(t, "", "status", "--config", p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "email: keyring") || !strings.Contains(out, "token: env") {
		t.Errorf("stdout = %q", out)
	}
	for _, s := range []string{canaryEmail, canaryToken, "env-canary"} {
		if strings.Contains(out+errOut, s) {
			t.Errorf("output leaks %q", s)
		}
	}
}

func TestStatusMissing(t *testing.T) {
	authSetup(t)
	p := writeCfg(t, fakeJira(t))
	out, _, err := runAuth(t, "", "status", "--config", p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "email: missing") || !strings.Contains(out, "token: missing") {
		t.Errorf("stdout = %q", out)
	}
}

func TestLoginNotesEnvOverride(t *testing.T) {
	authSetup(t)
	t.Setenv("JIRA_API_TOKEN", "env-canary")
	p := writeCfg(t, fakeJira(t))
	_, errOut, err := runAuth(t, canaryEmail+"\n"+canaryToken+"\n", "login", "--config", p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errOut, "note: JIRA_API_TOKEN is set in your environment and overrides the saved value") {
		t.Errorf("stderr = %q", errOut)
	}
	if strings.Contains(errOut, "JIRA_EMAIL is set") || strings.Contains(errOut, "env-canary") {
		t.Errorf("unexpected stderr = %q", errOut)
	}
}

func TestLoginEmptyInputSavesNothing(t *testing.T) {
	authSetup(t)
	p := writeCfg(t, fakeJira(t))
	_, _, err := runAuth(t, "\n\n", "login", "--config", p)
	if err == nil || !strings.Contains(err.Error(), "email and token must not be empty") {
		t.Fatalf("err = %v", err)
	}
	if _, gerr := keyring.Get("refinery", siteOf(t, p)); !errors.Is(gerr, keyring.ErrNotFound) {
		t.Fatalf("keyring entry present: %v", gerr)
	}
}

func TestStatusNotesKeyringError(t *testing.T) {
	authSetup(t)
	keyring.MockInitWithError(errors.New("boom"))
	p := writeCfg(t, fakeJira(t))
	out, _, err := runAuth(t, "", "status", "--config", p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "note:  no system keyring available") {
		t.Errorf("stdout = %q", out)
	}
}
