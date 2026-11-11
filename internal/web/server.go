// Package web serves the token-protected JSON API, SSE stream and embedded UI.
package web

import (
	"crypto/rand"
	"embed"
	"encoding/hex"
	"io/fs"
	"net"
	"net/http"
	"strconv"

	"github.com/sergiught/jira-refinery/internal/app"
	"github.com/sergiught/jira-refinery/internal/events"
)

//go:embed static
var staticFS embed.FS

const csp = "default-src 'self'; img-src 'self' data:; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"

type server struct {
	svc   *app.Service
	hub   *events.Hub
	token string
	// cookieName is per port so instances do not share cookies; cookieVal is a
	// per-run random value, distinct from the printed key.
	cookieName string
	cookieVal  string
}

// NewServer returns the full handler. Every route requires a loopback Host;
// every route except /mcp requires the auth cookie; mutating methods also
// require a same-origin (or absent) Origin. /mcp checks its own bearer token.
func NewServer(svc *app.Service, hub *events.Hub, uiToken string, port int, mcp http.Handler) http.Handler {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	s := &server{svc: svc, hub: hub, token: uiToken, cookieName: "refinery-" + strconv.Itoa(port), cookieVal: hex.EncodeToString(b)}
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		panic(err)
	}
	files := http.FileServerFS(sub)

	mux := http.NewServeMux()
	mux.Handle("/mcp", mcp)
	mux.HandleFunc("GET /{$}", s.index(files))
	mux.Handle("GET /static/", http.StripPrefix("/static/", files))
	s.routes(mux)

	return secure(s.guard(mux))
}

func secure(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

func loopbackHost(hostport string) bool {
	h, _, err := net.SplitHostPort(hostport)
	if err != nil {
		h = hostport
	}
	return h == "127.0.0.1" || h == "localhost"
}

func mutating(m string) bool {
	return m == http.MethodPost || m == http.MethodPut || m == http.MethodDelete || m == http.MethodPatch
}
