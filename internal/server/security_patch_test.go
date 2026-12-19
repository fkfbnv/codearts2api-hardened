package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWithAuthEmptyAPIKeyLoopbackOnly(t *testing.T) {
	h := &Handler{cfg: Config{}}
	next := h.withAuth(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	for _, tc := range []struct {
		remote string
		want   int
	}{
		{"127.0.0.1:1234", http.StatusOK},
		{"[::1]:1234", http.StatusOK},
		{"203.0.113.10:1234", http.StatusUnauthorized},
		{"", http.StatusUnauthorized},
		{"not-an-ip", http.StatusUnauthorized},
	} {
		req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		req.RemoteAddr = tc.remote
		rec := httptest.NewRecorder()
		next(rec, req)
		if rec.Code != tc.want {
			t.Errorf("RemoteAddr=%q: got %d want %d", tc.remote, rec.Code, tc.want)
		}
	}
}

func TestServePanelSecurityHeaders(t *testing.T) {
	h := &Handler{}
	req := httptest.NewRequest(http.MethodGet, "/panel", nil)
	rec := httptest.NewRecorder()
	h.servePanel(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Errorf("CSP missing frame-ancestors: %q", csp)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("nosniff=%q", got)
	}
	if got := rec.Header().Get("X-Frame-Options"); got != "DENY" {
		t.Errorf("X-Frame-Options=%q", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control=%q", got)
	}
}

// newLoopbackRequest mirrors httptest.NewRequest but with a loopback
// RemoteAddr, matching local no-APIKey deployments in existing tests.
func newLoopbackRequest(method, target string, body interface{ Read([]byte) (int, error) }) *http.Request {
	req := httptest.NewRequest(method, target, body)
	req.RemoteAddr = "127.0.0.1:1234"
	return req
}
