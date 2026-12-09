package server

import (
	"crypto/subtle"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

func normalizeLocalHost(h string) string {
	h = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(h), "."))
	return h
}

func validPortNumber(port string) bool {
	if port == "" || len(port) > 5 {
		return false
	}
	for _, r := range port {
		if r < '0' || r > '9' {
			return false
		}
	}
	n, err := strconv.Atoi(port)
	return err == nil && n >= 1 && n <= 65535
}

func splitReqHostPort(host string) (h, port string, hasPort, ok bool) {
	if host == "" || strings.TrimSpace(host) != host || strings.Contains(host, "@") {
		return "", "", false, false
	}
	for _, r := range host {
		if r < 0x20 || r == 0x7f {
			return "", "", false, false
		}
	}
	if hh, pp, err := net.SplitHostPort(host); err == nil {
		if !validPortNumber(pp) {
			return "", "", false, false
		}
		return hh, pp, true, true
	}
	if strings.Count(host, ":") == 0 {
		return host, "", false, true
	}
	return "", "", false, false
}

func hostIsLocal(host string) bool {
	h, _, _, ok := splitReqHostPort(host)
	if !ok {
		return false
	}
	h = normalizeLocalHost(h)
	return h == "127.0.0.1" || h == "localhost"
}

// securityMiddleware validates same-host/same-port Host and Origin headers and
// sets browser hardening response headers.
func (s *Server) securityMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'; img-src 'self' data:")
		w.Header().Set("Referrer-Policy", "no-referrer")

		reqHostRaw, reqPort, hasPort, validHost := splitReqHostPort(r.Host)
		reqHost := normalizeLocalHost(reqHostRaw)
		if !validHost || (reqHost != "127.0.0.1" && reqHost != "localhost") {
			writeJSON(w, 403, map[string]any{"error": "forbidden host"})
			return
		}
		effReqPort := reqPort
		if !hasPort {
			effReqPort = "80"
		}
		if s.port != 0 && effReqPort != strconv.Itoa(s.port) {
			writeJSON(w, 403, map[string]any{"error": "forbidden host port"})
			return
		}

		if origin := r.Header.Get("Origin"); origin != "" {
			bad := func() {
				writeJSON(w, 403, map[string]any{"error": "forbidden origin"})
			}
			if origin == "null" || strings.TrimSpace(origin) != origin || strings.ContainsAny(origin, "?#") || strings.Count(origin, "/") != 2 {
				bad()
				return
			}
			u, err := url.Parse(origin)
			if err != nil || u.Scheme != "http" || u.User != nil || u.Path != "" || u.RawPath != "" || u.RawQuery != "" || u.Fragment != "" {
				bad()
				return
			}
			if strings.HasSuffix(u.Hostname(), ".") {
				bad()
				return
			}
			origHost := normalizeLocalHost(u.Hostname())
			if origHost != reqHost {
				bad()
				return
			}
			effOrigPort := u.Port()
			if effOrigPort == "" {
				effOrigPort = "80"
			} else if !validPortNumber(effOrigPort) {
				bad()
				return
			}
			if effOrigPort != effReqPort || (s.port != 0 && effOrigPort != strconv.Itoa(s.port)) {
				bad()
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) tokenMatches(tok string) bool {
	return tok != "" && subtle.ConstantTimeCompare([]byte(tok), []byte(s.token)) == 1
}

func (s *Server) checkHeaderAuth(r *http.Request) bool {
	return s.tokenMatches(r.Header.Get("X-Swarm-Token"))
}

func (s *Server) checkSSEAuth(r *http.Request) bool {
	return s.checkHeaderAuth(r) || s.tokenMatches(r.URL.Query().Get("token"))
}

// withHeaderAuth guards mutation and state endpoints; query tokens are not accepted.
func (s *Server) withHeaderAuth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.checkHeaderAuth(r) {
			writeJSON(w, 401, map[string]any{"error": "unauthorized"})
			return
		}
		s.touch()
		h(w, r)
	}
}

// withSSEAuth guards EventSource, which cannot set custom request headers.
func (s *Server) withSSEAuth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.checkSSEAuth(r) {
			writeJSON(w, 401, map[string]any{"error": "unauthorized"})
			return
		}
		s.touch()
		h(w, r)
	}
}

// retained for older tests/internal callers
func (s *Server) withAuth(h http.HandlerFunc) http.HandlerFunc { return s.withHeaderAuth(h) }
