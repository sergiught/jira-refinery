// Package credentials resolves JIRA credentials from environment variables
// or the OS keyring.
package credentials

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/zalando/go-keyring"
)

const service = "refinery"

type Creds struct{ Email, Token string }

type Source string

const (
	SourceEnv     Source = "env"
	SourceKeyring Source = "keyring"
	SourceMissing Source = "missing"
)

type Sources struct{ Email, Token Source }

var (
	ErrMissing     = errors.New("missing JIRA credentials")
	ErrUnavailable = errors.New("no system keyring available")
)

// missingError carries the user-facing text and matches ErrMissing without
// prepending the sentinel's own text.
type missingError struct{ msg string }

func (e *missingError) Error() string        { return e.msg }
func (e *missingError) Is(target error) bool { return target == ErrMissing }

type blob struct {
	Email string `json:"email"`
	Token string `json:"token"`
}

// Resolve reads JIRA_EMAIL and JIRA_API_TOKEN, then fills any gaps from the
// keyring. Sources is always filled, even on error.
func Resolve(site string) (Creds, Sources, error) {
	c := Creds{Email: os.Getenv("JIRA_EMAIL"), Token: os.Getenv("JIRA_API_TOKEN")}
	s := Sources{Email: SourceMissing, Token: SourceMissing}
	if c.Email != "" {
		s.Email = SourceEnv
	}
	if c.Token != "" {
		s.Token = SourceEnv
	}
	if c.Email != "" && c.Token != "" {
		return c, s, nil
	}

	var keyringErr error
	raw, err := keyring.Get(service, site)
	switch {
	case err == nil:
		var b blob
		if json.Unmarshal([]byte(raw), &b) != nil || b.Email == "" || b.Token == "" {
			return c, s, fmt.Errorf("keyring entry for %s is not valid; run \"refinery auth login\" again", site)
		}
		if c.Email == "" {
			c.Email, s.Email = b.Email, SourceKeyring
		}
		if c.Token == "" {
			c.Token, s.Token = b.Token, SourceKeyring
		}
		return c, s, nil
	case errors.Is(err, keyring.ErrNotFound):
	default:
		keyringErr = err
	}

	what := "credentials"
	switch {
	case c.Email != "":
		what = "token"
	case c.Token != "":
		what = "email"
	}
	if keyringErr != nil {
		return c, s, fmt.Errorf("%w (%v): no JIRA %s for %s: set JIRA_EMAIL and JIRA_API_TOKEN", ErrUnavailable, keyringErr, what, site)
	}
	return c, s, &missingError{fmt.Sprintf("no JIRA %s for %s: run \"refinery auth login\" or set JIRA_EMAIL and JIRA_API_TOKEN", what, site)}
}

// Save stores the pair in the keyring.
func Save(site string, c Creds) error {
	data, err := json.Marshal(blob{Email: c.Email, Token: c.Token})
	if err != nil {
		return err
	}
	if err := keyring.Set(service, site, string(data)); err != nil {
		return fmt.Errorf("%w (%v); set JIRA_EMAIL and JIRA_API_TOKEN instead", ErrUnavailable, err)
	}
	return nil
}

// Delete removes the keyring entry and reports whether one existed.
func Delete(site string) (bool, error) {
	err := keyring.Delete(service, site)
	if errors.Is(err, keyring.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("%w (%v)", ErrUnavailable, err)
	}
	return true, nil
}
