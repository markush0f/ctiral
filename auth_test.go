package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPasswordLoginSessionLogoutAndRateLimit(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	var out strings.Builder
	if err := runSetPassword(&out, strings.NewReader("supersecret123\n"), []string{"markus"}); err != nil {
		t.Fatalf("runSetPassword() error = %v", err)
	}
	if err := setAdminCredentials("markus", "short"); err == nil {
		t.Fatal("expected short password error")
	}

	mux := http.NewServeMux()
	newAPIServer("signing-secret-token", githubClient{}, nil, nil, nil, nil).register(mux)

	// Unauthenticated /api/auth/me reports admin_configured=true and 401.
	meReq := httptest.NewRequest("GET", "/api/auth/me", nil)
	meW := httptest.NewRecorder()
	mux.ServeHTTP(meW, meReq)
	if meW.Code != http.StatusUnauthorized || !strings.Contains(meW.Body.String(), `"admin_configured":true`) {
		t.Fatalf("/api/auth/me = %d %s", meW.Code, meW.Body.String())
	}

	// Successful login issues HttpOnly session cookie.
	loginReq := httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(`{"username":"markus","password":"supersecret123"}`))
	loginReq.Header.Set("X-Forwarded-Proto", "https")
	loginW := httptest.NewRecorder()
	mux.ServeHTTP(loginW, loginReq)
	if loginW.Code != http.StatusOK {
		t.Fatalf("login = %d %s", loginW.Code, loginW.Body.String())
	}
	cookies := loginW.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != sessionCookieName || !cookies[0].HttpOnly || !cookies[0].Secure {
		t.Fatalf("unexpected cookies: %+v", cookies)
	}
	sessionCookie := cookies[0]

	// Cookie authenticates protected /api/projects endpoint.
	projReq := httptest.NewRequest("GET", "/api/projects", nil)
	projReq.AddCookie(sessionCookie)
	projW := httptest.NewRecorder()
	mux.ServeHTTP(projW, projReq)
	if projW.Code != http.StatusOK {
		t.Fatalf("/api/projects with cookie = %d %s", projW.Code, projW.Body.String())
	}

	// Logout revokes the session token server-side.
	logoutReq := httptest.NewRequest("POST", "/api/auth/logout", nil)
	logoutReq.AddCookie(sessionCookie)
	logoutW := httptest.NewRecorder()
	mux.ServeHTTP(logoutW, logoutReq)
	if logoutW.Code != http.StatusOK {
		t.Fatalf("logout = %d", logoutW.Code)
	}

	afterReq := httptest.NewRequest("GET", "/api/projects", nil)
	afterReq.AddCookie(sessionCookie)
	afterW := httptest.NewRecorder()
	mux.ServeHTTP(afterW, afterReq)
	if afterW.Code != http.StatusUnauthorized {
		t.Fatalf("revoked cookie status = %d, want 401", afterW.Code)
	}

	// 5 failed attempts from same IP trigger 429 rate limit.
	for i := 0; i < loginMaxAttempts; i++ {
		badReq := httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(`{"username":"markus","password":"wrongpassword"}`))
		badReq.RemoteAddr = "203.0.113.9:12345"
		badW := httptest.NewRecorder()
		mux.ServeHTTP(badW, badReq)
		if badW.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d, want 401", i+1, badW.Code)
		}
	}
	blockedReq := httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(`{"username":"markus","password":"supersecret123"}`))
	blockedReq.RemoteAddr = "203.0.113.9:54321"
	blockedW := httptest.NewRecorder()
	mux.ServeHTTP(blockedW, blockedReq)
	if blockedW.Code != http.StatusTooManyRequests {
		t.Fatalf("rate-limited status = %d, want 429", blockedW.Code)
	}
}
