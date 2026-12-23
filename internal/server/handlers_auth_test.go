package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Triagearr/Triagearr/internal/config"
)

// doJSON helper: encodes body, executes, returns recorder.
func doJSON(t *testing.T, h http.Handler, method, path string, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	buf := new(bytes.Buffer)
	if body != nil {
		require.NoError(t, json.NewEncoder(buf).Encode(body))
	}
	req := httptest.NewRequestWithContext(context.Background(), method, path, buf)
	req.RemoteAddr = "10.0.0.99:1234"
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestSessionStatus_SetupRequiredByDefault(t *testing.T) {
	cfg := &config.Config{HTTP: config.HTTPConfig{Bind: "127.0.0.1:9494"}}
	h := buildSrvAuth(t, cfg, false)

	w := doJSON(t, h, http.MethodGet, "/api/v1/session", nil, nil)
	require.Equal(t, http.StatusOK, w.Code)
	var st map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &st))
	require.Equal(t, false, st["auth_enabled"])
	require.Equal(t, false, st["authenticated"])
	require.Equal(t, true, st["setup_required"])
	require.Equal(t, false, st["external_auth"])
}

func TestAuth_ClosedUntilAccountExists(t *testing.T) {
	h := buildSrvAuth(t, &config.Config{}, false)
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/summary"},
		{http.MethodGet, "/api/v1/config"},
		{http.MethodPut, "/api/v1/settings"},
		{http.MethodPost, "/api/v1/runs"},
	} {
		w := doJSON(t, h, c.method, c.path, map[string]string{}, nil)
		require.Equal(t, http.StatusUnauthorized, w.Code, c.path)
		require.Contains(t, w.Body.String(), "setup required")
	}
	// The key proves access to the data dir: scripts work before the first login.
	w := doJSON(t, h, http.MethodGet, "/api/v1/summary", nil, map[string]string{"X-API-Key": testAPIKey})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, http.StatusOK, doJSON(t, h, http.MethodGet, "/healthz", nil, nil).Code)
}

func TestAuth_ExternalAuth(t *testing.T) {
	h := buildSrvAuth(t, &config.Config{}, true)
	require.Equal(t, http.StatusOK, doJSON(t, h, http.MethodGet, "/api/v1/summary", nil, nil).Code)

	var st map[string]any
	require.NoError(t, json.Unmarshal(doJSON(t, h, http.MethodGet, "/api/v1/session", nil, nil).Body.Bytes(), &st))
	require.Equal(t, false, st["setup_required"])
	require.Equal(t, true, st["external_auth"])

	// An account can still be added on top of the proxy; it is then enforced.
	w := doJSON(t, h, http.MethodPost, "/api/v1/auth/enable", map[string]string{"username": "admin"}, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, http.StatusUnauthorized, doJSON(t, h, http.MethodGet, "/api/v1/summary", nil, nil).Code)
}

func TestAuthDisable_RefusedWhenAccountRequired(t *testing.T) {
	h := buildSrvAuth(t, &config.Config{}, false)
	enable := doJSON(t, h, http.MethodPost, "/api/v1/auth/enable",
		map[string]string{"username": "admin", "password": "supersecret123"}, nil)
	require.Equal(t, http.StatusOK, enable.Code)
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/auth/disable",
		bytes.NewBufferString(`{"password":"supersecret123"}`))
	for _, c := range enable.Result().Cookies() {
		req.AddCookie(c)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	require.Equal(t, http.StatusUnauthorized, doJSON(t, h, http.MethodGet, "/api/v1/summary", nil, nil).Code)
}

func TestAuthEnable_AutoGeneratesPassword(t *testing.T) {
	cfg := &config.Config{HTTP: config.HTTPConfig{Bind: "127.0.0.1:9494"}}
	h := buildSrvAuth(t, cfg, false)

	w := doJSON(t, h, http.MethodPost, "/api/v1/auth/enable",
		map[string]string{"username": "admin"}, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var body map[string]string
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, "admin", body["username"])
	require.GreaterOrEqual(t, len(body["password"]), 24, "auto password should be returned once")
	require.NotEmpty(t, w.Result().Cookies(), "enable should issue a session cookie")

	// auth_enabled is true now
	w2 := doJSON(t, h, http.MethodGet, "/api/v1/session", nil, nil)
	var st map[string]any
	require.NoError(t, json.Unmarshal(w2.Body.Bytes(), &st))
	require.Equal(t, true, st["auth_enabled"])
}

func TestAuthEnable_RejectedWhenAlreadyEnabled(t *testing.T) {
	cfg := &config.Config{HTTP: config.HTTPConfig{Bind: "127.0.0.1:9494"}}
	h := buildSrvAuth(t, cfg, false)

	w1 := doJSON(t, h, http.MethodPost, "/api/v1/auth/enable",
		map[string]string{"username": "admin"}, nil)
	require.Equal(t, http.StatusOK, w1.Code)

	w2 := doJSON(t, h, http.MethodPost, "/api/v1/auth/enable",
		map[string]string{"username": "admin2"}, nil)
	require.Equal(t, http.StatusConflict, w2.Code)
}

func TestSessionLogin_HappyPath(t *testing.T) {
	cfg := &config.Config{HTTP: config.HTTPConfig{Bind: "127.0.0.1:9494"}}
	h := buildSrvAuth(t, cfg, false)

	// Enable auth with explicit password.
	enable := doJSON(t, h, http.MethodPost, "/api/v1/auth/enable",
		map[string]string{"username": "admin", "password": "supersecret123"}, nil)
	require.Equal(t, http.StatusOK, enable.Code, enable.Body.String())

	// Wrong password rejected.
	bad := doJSON(t, h, http.MethodPost, "/api/v1/session",
		map[string]string{"username": "admin", "password": "wrong"}, nil)
	require.Equal(t, http.StatusUnauthorized, bad.Code)

	// Right password sets cookie.
	good := doJSON(t, h, http.MethodPost, "/api/v1/session",
		map[string]string{"username": "admin", "password": "supersecret123"}, nil)
	require.Equal(t, http.StatusOK, good.Code, good.Body.String())
	require.NotEmpty(t, good.Result().Cookies())
}

func TestAuth_CookieGatesAPI(t *testing.T) {
	cfg := &config.Config{HTTP: config.HTTPConfig{Bind: "127.0.0.1:9494"}}
	h := buildSrvAuth(t, cfg, false)

	enable := doJSON(t, h, http.MethodPost, "/api/v1/auth/enable",
		map[string]string{"username": "admin", "password": "supersecret123"}, nil)
	require.Equal(t, http.StatusOK, enable.Code)
	cookies := enable.Result().Cookies()
	require.NotEmpty(t, cookies)

	// /api/v1/summary without cookie → 401
	w1 := doJSON(t, h, http.MethodGet, "/api/v1/summary", nil, nil)
	require.Equal(t, http.StatusUnauthorized, w1.Code)

	// With cookie → 200
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/summary", nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, req)
	require.Equal(t, http.StatusOK, w2.Code, w2.Body.String())
}

func TestAuth_APIKeyAlsoGates(t *testing.T) {
	cfg := &config.Config{HTTP: config.HTTPConfig{Bind: "127.0.0.1:9494"}}
	h := buildSrvAuth(t, cfg, false)

	_ = doJSON(t, h, http.MethodPost, "/api/v1/auth/enable",
		map[string]string{"username": "admin", "password": "supersecret123"}, nil)

	// Programmatic client uses X-API-Key — bypasses cookie.
	w := doJSON(t, h, http.MethodGet, "/api/v1/summary", nil,
		map[string]string{"X-API-Key": testAPIKey})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Wrong key → 401.
	w2 := doJSON(t, h, http.MethodGet, "/api/v1/summary", nil,
		map[string]string{"X-API-Key": "wrong"})
	require.Equal(t, http.StatusUnauthorized, w2.Code)
}

func TestSessionLogout_RevokesCookie(t *testing.T) {
	cfg := &config.Config{HTTP: config.HTTPConfig{Bind: "127.0.0.1:9494"}}
	h := buildSrvAuth(t, cfg, false)

	enable := doJSON(t, h, http.MethodPost, "/api/v1/auth/enable",
		map[string]string{"username": "admin", "password": "supersecret123"}, nil)
	cookies := enable.Result().Cookies()

	// Logout.
	req := httptest.NewRequestWithContext(context.Background(), http.MethodDelete, "/api/v1/session", nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	// Subsequent request with the same cookie → 401.
	req2 := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/summary", nil)
	for _, c := range cookies {
		req2.AddCookie(c)
	}
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, req2)
	require.Equal(t, http.StatusUnauthorized, w2.Code)
}

func TestAuthDisable_RequiresPasswordAndSession(t *testing.T) {
	cfg := &config.Config{HTTP: config.HTTPConfig{Bind: "127.0.0.1:9494"}}
	h := buildSrvAuth(t, cfg, true)

	enable := doJSON(t, h, http.MethodPost, "/api/v1/auth/enable",
		map[string]string{"username": "admin", "password": "supersecret123"}, nil)
	cookies := enable.Result().Cookies()

	// Disable with wrong password → 401.
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/auth/disable",
		bytes.NewBufferString(`{"password":"wrong"}`))
	for _, c := range cookies {
		req.AddCookie(c)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	require.Equal(t, http.StatusUnauthorized, w.Code)

	// Disable with X-API-Key only (no cookie) → forbidden.
	req2 := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/auth/disable",
		bytes.NewBufferString(`{"password":"supersecret123"}`))
	req2.Header.Set("X-API-Key", testAPIKey)
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, req2)
	require.Equal(t, http.StatusForbidden, w2.Code)

	// Disable with valid cookie + password → ok, auth becomes disabled.
	req3 := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/auth/disable",
		bytes.NewBufferString(`{"password":"supersecret123"}`))
	for _, c := range cookies {
		req3.AddCookie(c)
	}
	w3 := httptest.NewRecorder()
	h.ServeHTTP(w3, req3)
	require.Equal(t, http.StatusOK, w3.Code, w3.Body.String())

	// /api/v1/summary now open again.
	w4 := doJSON(t, h, http.MethodGet, "/api/v1/summary", nil, nil)
	require.Equal(t, http.StatusOK, w4.Code)
}

func TestAuthChangePassword_RotatesAndRejectsOld(t *testing.T) {
	cfg := &config.Config{HTTP: config.HTTPConfig{Bind: "127.0.0.1:9494"}}
	h := buildSrvAuth(t, cfg, false)

	enable := doJSON(t, h, http.MethodPost, "/api/v1/auth/enable",
		map[string]string{"username": "admin", "password": "supersecret123"}, nil)
	cookies := enable.Result().Cookies()
	// From another IP, so it doesn't eat this one's auth rate budget.
	login := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/session",
		bytes.NewBufferString(`{"username":"admin","password":"supersecret123"}`))
	login.RemoteAddr = "10.0.0.2:1234"
	other := httptest.NewRecorder()
	h.ServeHTTP(other, login)
	require.Equal(t, http.StatusOK, other.Code)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/auth/password",
		bytes.NewBufferString(`{"current":"supersecret123","new":"newsupersecret456"}`))
	for _, c := range cookies {
		req.AddCookie(c)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// The session that rotated the password survives, any other is revoked.
	summary := func(cookies []*http.Cookie) int {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/summary", nil)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	require.Equal(t, http.StatusOK, summary(cookies))
	require.Equal(t, http.StatusUnauthorized, summary(other.Result().Cookies()))

	// Old password no longer works.
	bad := doJSON(t, h, http.MethodPost, "/api/v1/session",
		map[string]string{"username": "admin", "password": "supersecret123"}, nil)
	require.Equal(t, http.StatusUnauthorized, bad.Code)

	good := doJSON(t, h, http.MethodPost, "/api/v1/session",
		map[string]string{"username": "admin", "password": "newsupersecret456"}, nil)
	require.Equal(t, http.StatusOK, good.Code)
}

func TestAuthRateLimit_Sessions(t *testing.T) {
	cfg := &config.Config{HTTP: config.HTTPConfig{Bind: "127.0.0.1:9494"}}
	h := buildSrvAuth(t, cfg, false)

	// Enable from a different IP so the auth-rate bucket for the test IP starts full.
	enable := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/auth/enable",
		bytes.NewBufferString(`{"username":"admin","password":"supersecret123"}`))
	enable.RemoteAddr = "10.0.0.1:1234"
	wE := httptest.NewRecorder()
	h.ServeHTTP(wE, enable)
	require.Equal(t, http.StatusOK, wE.Code, wE.Body.String())

	// From a fresh IP: the limiter should 429 at some point within a small
	// number of rapid attempts. Don't hardcode the exact attempt index —
	// bcrypt is slow enough on cold CI runners that tokens may refill mid-test.
	got429 := false
	for i := 0; i < 30; i++ {
		w := doJSON(t, h, http.MethodPost, "/api/v1/session",
			map[string]string{"username": "admin", "password": "wrong"}, nil)
		if w.Code == http.StatusTooManyRequests {
			got429 = true
			break
		}
		require.Equal(t, http.StatusUnauthorized, w.Code, "attempt %d: %s", i+1, w.Body.String())
	}
	require.True(t, got429, "rate limiter never engaged after 30 rapid attempts")
}
