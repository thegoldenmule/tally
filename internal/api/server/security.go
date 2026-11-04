package server

import (
	"net/http"
	"strconv"
	"strings"
)

// ContentSecurityPolicy is sent on every response. The UI loads nothing from
// elsewhere (PLAN.md §1: no CDN), so 'self' is enough; data: images cover
// inlined icons.
const ContentSecurityPolicy = "default-src 'self'; img-src 'self' data:; base-uri 'none'; object-src 'none'; frame-ancestors 'none'; form-action 'self'"

// securityHeaders sets the fixed response headers. It never sets any
// Access-Control-* header: there is no CORS.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", ContentSecurityPolicy)
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		if !isUIPath(r.URL.Path) {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

// canonicalHost enforces the Host allowlist (421 otherwise) and redirects
// localhost:<port> to 127.0.0.1:<port>.
func (s *Server) canonicalHost(next http.Handler) http.Handler {
	port := strconv.Itoa(s.cfg.Port)
	canonical := "127.0.0.1:" + port
	local := "localhost:" + port
	var dev []string
	if s.cfg.Dev {
		// The Vite proxy (changeOrigin: true) forwards Host 127.0.0.1:<port>;
		// a direct request through Vite's origin may carry localhost:<VITE_PORT>.
		dev = append(dev, "localhost:"+strconv.Itoa(s.cfg.VitePort))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case hostIs(r.Host, canonical):
			next.ServeHTTP(w, r)
		case hostIs(r.Host, local):
			http.Redirect(w, r, "http://"+canonical+r.URL.RequestURI(), http.StatusTemporaryRedirect)
		case hostIs(r.Host, dev...):
			next.ServeHTTP(w, r)
		default:
			http.Error(w, "misdirected request: tally only answers to http://"+canonical, http.StatusMisdirectedRequest)
		}
	})
}

// isUIPath reports whether path belongs to the embedded UI (not API,
// auth or control).
func isUIPath(path string) bool {
	return !(path == "/api" || strings.HasPrefix(path, "/api/") ||
		path == PathAuth || strings.HasPrefix(path, PathAuth+"/") ||
		strings.HasPrefix(path, "/control/"))
}

// authenticate gates every request:
//   - /auth (code exchange) is open;
//   - /auth/code and /control/* need the bearer token (never the cookie, so
//     a browser page cannot mint codes or stop the daemon);
//   - /api/* needs the bearer token or the session cookie (401 problem);
//   - the UI needs either, otherwise it gets the static "Run `tally open`"
//     page with status 401.
func (s *Server) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case p == PathAuth:
			next.ServeHTTP(w, r)
		case p == PathAuthCode || p == PathSignOutAll || strings.HasPrefix(p, "/control/"):
			if !s.bearerOK(r) {
				w.Header().Set("WWW-Authenticate", `Bearer realm="tally"`)
				problem(w, http.StatusUnauthorized, "this endpoint needs the CLI bearer token")
				return
			}
			next.ServeHTTP(w, r)
		case !isUIPath(p):
			if !s.bearerOK(r) && !s.cookieSession(w, r) {
				w.Header().Set("WWW-Authenticate", `Bearer realm="tally"`)
				problem(w, http.StatusUnauthorized, "not signed in: run `tally open` to open the UI, or send the token from auth.token as a bearer token")
				return
			}
			next.ServeHTTP(w, r)
		default:
			if !s.bearerOK(r) && !s.cookieSession(w, r) {
				signInPage(w, http.StatusUnauthorized, "")
				return
			}
			next.ServeHTTP(w, r)
		}
	})
}

// cookieSession reports whether r carries a valid session cookie and, if
// so, renews it when due ([Server.renewCookie]).
func (s *Server) cookieSession(w http.ResponseWriter, r *http.Request) bool {
	exp, ok := s.cookieExpiry(r)
	if ok {
		s.renewCookie(w, exp)
	}
	return ok
}

func (s *Server) bearerOK(r *http.Request) bool {
	auth := r.Header.Get("Authorization")
	scheme, tok, ok := strings.Cut(auth, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return false
	}
	return tokenEqual(strings.TrimSpace(tok), s.cfg.Token)
}
