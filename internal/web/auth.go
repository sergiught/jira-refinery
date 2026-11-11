package web

import (
	"crypto/subtle"
	"net/http"
)

func (s *server) keyOK(v string) bool {
	return s.token != "" && subtle.ConstantTimeCompare([]byte(v), []byte(s.token)) == 1
}

func (s *server) hasCookie(r *http.Request) bool {
	c, err := r.Cookie(s.cookieName)
	return err == nil && subtle.ConstantTimeCompare([]byte(c.Value), []byte(s.cookieVal)) == 1
}

// guard applies the DNS-rebinding, cross-origin and cookie checks.
func (s *server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !loopbackHost(r.Host) {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		if mutating(r.Method) {
			if o := r.Header.Get("Origin"); o != "" && o != "http://"+r.Host {
				http.Error(w, "forbidden origin", http.StatusForbidden)
				return
			}
		}
		// "/" authenticates itself (it may exchange ?key= for the cookie).
		if r.URL.Path != "/mcp" && r.URL.Path != "/" && !s.hasCookie(r) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *server) index(files http.Handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// A key in the URL is always exchanged for the cookie and stripped.
		if k := r.URL.Query().Get("key"); k != "" || !s.hasCookie(r) {
			if !s.keyOK(k) {
				http.Error(w, "Open refinery from the browser it launched, or restart with --no-open to print a sign-in link.", http.StatusUnauthorized)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: s.cookieName, Value: s.cookieVal, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
			http.Redirect(w, r, "/", http.StatusFound)
			return
		}
		files.ServeHTTP(w, r)
	}
}
