package handlers

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"golang.org/x/oauth2"
)

func serveAuthCookies(t *testing.T, mode string, method, path string) *http.Response {
	t.Helper()
	prev := gin.Mode()
	gin.SetMode(mode)
	t.Cleanup(func() { gin.SetMode(prev) })

	h := &AuthHandler{oauthConf: &oauth2.Config{}}
	r := gin.New()
	r.GET("/auth/google/login", h.GoogleLogin)
	r.POST("/auth/logout", h.Logout)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(method, path, nil))
	return w.Result()
}

func findCookie(t *testing.T, resp *http.Response, name string) *http.Cookie {
	t.Helper()
	for _, c := range resp.Cookies() {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("Set-Cookie %q not found in %v", name, resp.Header.Values("Set-Cookie"))
	return nil
}

func TestAuthCookiesSecureInRelease(t *testing.T) {
	login := serveAuthCookies(t, gin.ReleaseMode, http.MethodGet, "/auth/google/login")
	state := findCookie(t, login, "oauthstate")
	if !state.Secure || !state.HttpOnly {
		t.Errorf("oauthstate in release: Secure=%v HttpOnly=%v, want both true", state.Secure, state.HttpOnly)
	}

	logout := serveAuthCookies(t, gin.ReleaseMode, http.MethodPost, "/auth/logout")
	token := findCookie(t, logout, "auth_token")
	if !token.Secure || !token.HttpOnly {
		t.Errorf("auth_token in release: Secure=%v HttpOnly=%v, want both true", token.Secure, token.HttpOnly)
	}
}

func TestAuthCookiesNotSecureInDebugForLocalHTTP(t *testing.T) {
	login := serveAuthCookies(t, gin.DebugMode, http.MethodGet, "/auth/google/login")
	state := findCookie(t, login, "oauthstate")
	if state.Secure || !state.HttpOnly {
		t.Errorf("oauthstate in debug: Secure=%v HttpOnly=%v, want false/true", state.Secure, state.HttpOnly)
	}

	logout := serveAuthCookies(t, gin.DebugMode, http.MethodPost, "/auth/logout")
	token := findCookie(t, logout, "auth_token")
	if token.Secure || !token.HttpOnly {
		t.Errorf("auth_token in debug: Secure=%v HttpOnly=%v, want false/true", token.Secure, token.HttpOnly)
	}
}
