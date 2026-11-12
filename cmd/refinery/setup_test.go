package main

import (
	"errors"
	"fmt"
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

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func checkSetupResult(t *testing.T, p, fakeURL string) {
	t.Helper()
	body := readFile(t, p)
	if !strings.Contains(body, "jira_url: "+fakeURL) || !strings.Contains(body, "size_field: customfield_10050 # T-Shirt Size") {
		t.Errorf("config = %s", body)
	}
	if strings.Contains(body, canaryEmail) || strings.Contains(body, canaryToken) {
		t.Errorf("config contains credentials:\n%s", body)
	}
	c, _, err := credentials.Resolve(siteOf(t, p))
	if err != nil || c.Email != canaryEmail || c.Token != canaryToken {
		t.Errorf("keyring creds = %+v, err %v", c, err)
	}
}

func TestLoginNoConfigGuidedSetup(t *testing.T) {
	authSetup(t)
	u := fakeJira(t)
	p := filepath.Join(t.TempDir(), "sub", "config.yaml")
	out, errOut, err := runAuth(t, u+"\n"+canaryEmail+"\n"+canaryToken+"\n1\n", "login", "--config", p)
	if err != nil {
		t.Fatalf("err = %v\nstderr: %s", err, errOut)
	}
	checkSetupResult(t, p, u)
	if !strings.Contains(out, "Saved JIRA credentials for") {
		t.Errorf("stdout = %q", out)
	}
	for _, want := range []string{"JIRA site URL (e.g. your-company.atlassian.net): ", "Create an API token at https://id.atlassian.com/manage-profile/security/api-tokens", "Size field (number, or a field name/ID): "} {
		if !strings.Contains(errOut, want) {
			t.Errorf("stderr missing %q:\n%s", want, errOut)
		}
	}
	if strings.Contains(errOut, canaryToken) || strings.Contains(out, canaryToken) {
		t.Error("token printed")
	}
}

func TestLoginTemplateFileGuidedSetup(t *testing.T) {
	authSetup(t)
	u := fakeJira(t)
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := config.WriteTemplate(p); err != nil {
		t.Fatal(err)
	}
	_, errOut, err := runAuth(t, u+"\n"+canaryEmail+"\n"+canaryToken+"\n1\n", "login", "--config", p)
	if err != nil {
		t.Fatalf("err = %v\nstderr: %s", err, errOut)
	}
	checkSetupResult(t, p, u)
	if !strings.Contains(readFile(t, p), "# Optional: board id") {
		t.Errorf("template comments lost:\n%s", readFile(t, p))
	}
}

func TestLoginValidConfigSkipsURL(t *testing.T) {
	authSetup(t)
	p := writeCfg(t, fakeJira(t))
	before := readFile(t, p)
	_, errOut, err := runAuth(t, canaryEmail+"\n"+canaryToken+"\n", "login", "--config", p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errOut, "Logging in to") || strings.Contains(errOut, "JIRA site URL") {
		t.Errorf("stderr = %q", errOut)
	}
	if readFile(t, p) != before {
		t.Errorf("config changed:\n%s", readFile(t, p))
	}
}

func TestLoginInvalidURLReprompts(t *testing.T) {
	authSetup(t)
	u := fakeJira(t)
	p := filepath.Join(t.TempDir(), "config.yaml")
	_, errOut, err := runAuth(t, "ftp://x\n"+u+"\n"+canaryEmail+"\n"+canaryToken+"\n1\n", "login", "--config", p)
	if err != nil {
		t.Fatalf("err = %v\nstderr: %s", err, errOut)
	}
	if !strings.Contains(errOut, "jira_url must start with https://") {
		t.Errorf("stderr = %q", errOut)
	}
	checkSetupResult(t, p, u)
}

func TestLoginUnknownSizeFieldPicksCandidate(t *testing.T) {
	authSetup(t)
	u := fakeJira(t)
	p := filepath.Join(t.TempDir(), "config.yaml")
	body := "jira_url: " + u + "\n# board\ndefault_board: 7\nsize_field: Story Points\nclaude_bin: myclaude\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	_, errOut, err := runAuth(t, canaryEmail+"\n"+canaryToken+"\nnope\n1\n", "login", "--config", p)
	if err != nil {
		t.Fatalf("err = %v\nstderr: %s", err, errOut)
	}
	if !strings.Contains(errOut, "1) T-Shirt Size") || !strings.Contains(errOut, "customfield_10050") {
		t.Errorf("no candidate list:\n%s", errOut)
	}
	got := readFile(t, p)
	for _, want := range []string{"jira_url: " + u, "# board", "default_board: 7", "claude_bin: myclaude", "size_field: customfield_10050 # T-Shirt Size"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(errOut, "JIRA site URL") {
		t.Error("asked for URL on valid-URL config")
	}
}

func TestLoginMissingSizeFieldKeepsURL(t *testing.T) {
	authSetup(t)
	u := fakeJira(t)
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte("jira_url: "+u+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, errOut, err := runAuth(t, canaryEmail+"\n"+canaryToken+"\n1\n", "login", "--config", p)
	if err != nil {
		t.Fatalf("err = %v\nstderr: %s", err, errOut)
	}
	if strings.Contains(errOut, "JIRA site URL") {
		t.Error("asked for URL although jira_url is valid")
	}
	checkSetupResult(t, p, u)
}

func TestLoginRejectedCredsLeavesConfig(t *testing.T) {
	authSetup(t)
	p := writeCfg(t, rejectingJira(t))
	before := readFile(t, p)
	_, _, err := runAuth(t, canaryEmail+"\n"+canaryToken+"\n", "login", "--config", p)
	if err == nil || !strings.Contains(err.Error(), "nothing was saved") {
		t.Fatalf("err = %v", err)
	}
	if readFile(t, p) != before {
		t.Error("config changed")
	}
	if _, gerr := keyring.Get("refinery", siteOf(t, p)); !errors.Is(gerr, keyring.ErrNotFound) {
		t.Errorf("keyring entry present: %v", gerr)
	}
}

func TestLoginEOFAtURLPrompt(t *testing.T) {
	authSetup(t)
	p := filepath.Join(t.TempDir(), "config.yaml")
	if _, _, err := runAuth(t, "", "login", "--config", p); err == nil || !strings.Contains(err.Error(), "read input") {
		t.Fatalf("err = %v", err)
	}
}

func TestNeedsSetup(t *testing.T) {
	tests := []struct {
		name    string
		cfgErr  error
		credErr error
		want    bool
	}{
		{"ok", nil, nil, false},
		{"config created", &configCreatedError{path: "x"}, nil, true},
		{"incomplete", config.ErrIncomplete, nil, true},
		{"bad yaml", errors.New("parse x"), nil, false},
		{"creds missing", nil, credentials.ErrMissing, true},
		{"keyring unavailable", nil, credentials.ErrUnavailable, false},
		{"other cred error", nil, errors.New("boom"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := needsSetup(tt.cfgErr, tt.credErr); got != tt.want {
				t.Errorf("needsSetup = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestSetupRequiredErrorPointsToLogin(t *testing.T) {
	authSetup(t)
	_, _, missing := credentials.Resolve("nobody.example.test")
	if !errors.Is(missing, credentials.ErrMissing) {
		t.Fatalf("Resolve err = %v, want ErrMissing", missing)
	}
	for _, tt := range []struct {
		name    string
		cfgErr  error
		credErr error
	}{
		{"config created", &configCreatedError{path: "x"}, nil},
		{"incomplete", fmt.Errorf("config missing required fields: size_field: %w", config.ErrIncomplete), nil},
		{"creds missing", nil, missing},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := setupRequiredError(tt.cfgErr, tt.credErr)
			if err == nil || !strings.Contains(err.Error(), "refinery auth login") {
				t.Errorf("err = %v, want a pointer to refinery auth login", err)
			}
		})
	}
}

// fakeJiraBoards serves a fake with boards "Zeta board" (id 5) and "Alpha board" (id 9), listed in that order.
func fakeJiraBoards(t *testing.T) string {
	t.Helper()
	f := jiratest.New()
	f.Boards = []jiratest.FakeBoard{{ID: 5, Name: "Zeta board", Type: "scrum"}, {ID: 9, Name: "Alpha board", Type: "kanban"}}
	f.BoardProjects[5], f.BoardProjects[9] = []string{"Z"}, []string{"A"}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestSetupPicksBoardByNumber(t *testing.T) {
	authSetup(t)
	u := fakeJiraBoards(t)
	p := filepath.Join(t.TempDir(), "config.yaml")
	// url, email, token, size field "1", board "2" (sorted by name: 1) Alpha board (9), 2) Zeta board (5))
	_, errOut, err := runAuth(t, u+"\n"+canaryEmail+"\n"+canaryToken+"\n1\n2\n", "login", "--config", p)
	if err != nil {
		t.Fatalf("err = %v\nstderr: %s", err, errOut)
	}
	if body := readFile(t, p); !strings.Contains(body, "default_board: 5") {
		t.Errorf("config = %s", body)
	}
	for _, want := range []string{"  1) Alpha board (9)\n", "  2) Zeta board (5)\n", "Default board: Zeta board (5)\n", "Default board (number from the list, #<board ID>, or blank to choose in the UI): "} {
		if !strings.Contains(errOut, want) {
			t.Errorf("stderr missing %q:\n%s", want, errOut)
		}
	}
}

func TestSetupPicksBoardByID(t *testing.T) {
	authSetup(t)
	u := fakeJiraBoards(t)
	p := filepath.Join(t.TempDir(), "config.yaml")
	_, errOut, err := runAuth(t, u+"\n"+canaryEmail+"\n"+canaryToken+"\n1\n42\n9\n", "login", "--config", p)
	if err != nil {
		t.Fatalf("err = %v\nstderr: %s", err, errOut)
	}
	if !strings.Contains(errOut, "not a board: 42") {
		t.Errorf("stderr missing re-prompt:\n%s", errOut)
	}
	if body := readFile(t, p); !strings.Contains(body, "default_board: 9") {
		t.Errorf("config = %s", body)
	}
}

func TestSetupPicksHiddenBoardByHash(t *testing.T) {
	authSetup(t)
	f := jiratest.New()
	for i := 1; i <= maxCandidates; i++ {
		id := 100 + i
		f.Boards = append(f.Boards, jiratest.FakeBoard{ID: id, Name: fmt.Sprintf("Board %02d", i), Type: "scrum"})
		f.BoardProjects[id] = []string{"P"}
	}
	// sorts last, so it is not displayed
	f.Boards = append(f.Boards, jiratest.FakeBoard{ID: 5, Name: "Zzz hidden", Type: "scrum"})
	f.BoardProjects[5] = []string{"Z"}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)

	for _, tc := range []struct {
		input, echo, config string
	}{
		{"#5", "Default board: Zzz hidden (5)\n", "default_board: 5"},
		{"5", "Default board: Board 05 (105)\n", "default_board: 105"},
	} {
		p := filepath.Join(t.TempDir(), "config.yaml")
		_, errOut, err := runAuth(t, srv.URL+"\n"+canaryEmail+"\n"+canaryToken+"\n1\n"+tc.input+"\n", "login", "--config", p)
		if err != nil {
			t.Fatalf("%s: err = %v\nstderr: %s", tc.input, err, errOut)
		}
		if !strings.Contains(errOut, tc.echo) {
			t.Errorf("%s: stderr missing %q:\n%s", tc.input, tc.echo, errOut)
		}
		if body := readFile(t, p); !strings.Contains(body, tc.config) {
			t.Errorf("%s: config = %s", tc.input, body)
		}
	}
}

func TestSetupBlankBoardLeavesDefaultUnset(t *testing.T) {
	authSetup(t)
	u := fakeJiraBoards(t)
	p := filepath.Join(t.TempDir(), "config.yaml")
	_, errOut, err := runAuth(t, u+"\n"+canaryEmail+"\n"+canaryToken+"\n1\n\n", "login", "--config", p)
	if err != nil {
		t.Fatalf("err = %v\nstderr: %s", err, errOut)
	}
	if body := readFile(t, p); !strings.Contains(body, "default_board: 0") {
		t.Errorf("config = %s", body)
	}
}

func TestSetupBoardsFailureWarnsAndContinues(t *testing.T) {
	authSetup(t)
	f := jiratest.New()
	f.FailBoards = 500
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	p := filepath.Join(t.TempDir(), "config.yaml")
	out, errOut, err := runAuth(t, srv.URL+"\n"+canaryEmail+"\n"+canaryToken+"\n1\n", "login", "--config", p)
	if err != nil {
		t.Fatalf("err = %v\nstderr: %s", err, errOut)
	}
	if !strings.Contains(errOut, "could not list boards: ") || !strings.Contains(errOut, "; pick one in the UI") {
		t.Errorf("stderr missing warning:\n%s", errOut)
	}
	if !strings.Contains(out, "Saved JIRA credentials for") {
		t.Errorf("stdout = %q", out)
	}
}

func TestSetupKeepsExistingDefaultBoard(t *testing.T) {
	authSetup(t)
	u := fakeJiraBoards(t)
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte("jira_url: "+u+"\nsize_field: customfield_10050\ndefault_board: 9\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, errOut, err := runAuth(t, canaryEmail+"\n"+canaryToken+"\n", "login", "--config", p)
	if err != nil {
		t.Fatalf("err = %v\nstderr: %s", err, errOut)
	}
	if strings.Contains(errOut, "Default board (") {
		t.Errorf("board prompt shown although default_board is set:\n%s", errOut)
	}
	if body := readFile(t, p); !strings.Contains(body, "default_board: 9") {
		t.Errorf("config = %s", body)
	}
}
