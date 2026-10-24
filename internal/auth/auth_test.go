package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeNeon imitates the Neon Auth endpoints the firm uses.
type fakeNeon struct {
	mu          sync.Mutex
	sent        []string // emails a code was sent to
	revoked     bool
	down        bool
	signouts    int
	origins     []string
	googleEmail string // the Google account that comes back
}

func (f *fakeNeon) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.origins = append(f.origins, r.Header.Get("Origin"))
		if f.down {
			http.Error(w, "down", 503)
			return
		}
		var in map[string]string
		json.NewDecoder(r.Body).Decode(&in)
		switch r.URL.Path {
		case "/auth/email-otp/send-verification-otp":
			f.sent = append(f.sent, in["email"])
			w.Write([]byte(`{"success":true}`))
		case "/auth/sign-in/email-otp":
			if in["otp"] != "123456" {
				w.WriteHeader(400)
				w.Write([]byte(`{"code":"INVALID_OTP"}`))
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "__Secure-neon-auth.session_token", Value: "tok1", Secure: true, HttpOnly: true})
			w.Write([]byte(`{"token":"tok1","user":{"email":"` + in["email"] + `"}}`))
		case "/auth/sign-in/social":
			if in["provider"] != "google" || in["callbackURL"] != "http://dash.example:8080/api/auth/callback" {
				w.WriteHeader(400)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "__Secure-neon-auth.session_challenge", Value: "chal1", Secure: true})
			w.Write([]byte(`{"redirect":true,"url":"https://auth.example/init?token=t1"}`))
		case "/auth/get-session":
			if v := r.URL.Query().Get("neon_auth_session_verifier"); v != "" {
				// The OAuth exchange: the verifier plus the challenge buy a session.
				if v != "ver1" || !strings.Contains(r.Header.Get("Cookie"), "session_challenge=chal1") {
					w.Write([]byte(`null`))
					return
				}
				http.SetCookie(w, &http.Cookie{Name: "__Secure-neon-auth.session_token", Value: "tok1", Secure: true})
				w.Write([]byte(`{"user":{"email":"` + f.googleEmail + `"},"session":{}}`))
				return
			}
			if f.revoked || !strings.Contains(r.Header.Get("Cookie"), "session_token=tok1") {
				w.Write([]byte(`null`))
				return
			}
			w.Write([]byte(`{"user":{"email":"owner@example.com"},"session":{}}`))
		case "/auth/sign-out":
			f.signouts++
			w.Write([]byte(`{"success":true}`))
		default:
			http.NotFound(w, r)
		}
	})
}

type harness struct {
	t    *testing.T
	a    *Auth
	neon *fakeNeon
	h    http.Handler
	now  time.Time
}

func newHarness(t *testing.T) *harness {
	neon := &fakeNeon{}
	srv := httptest.NewServer(neon.handler())
	t.Cleanup(srv.Close)
	a := New(Config{BaseURL: srv.URL + "/auth/", Origin: "http://dash.example:8080", Allowed: []string{"Owner@Example.com"}, Secret: []byte(strings.Repeat("s", 32))})
	neon.googleEmail = "owner@example.com"
	h := &harness{t: t, a: a, neon: neon, now: time.Unix(1_800_000_000, 0)}
	a.now = func() time.Time { return h.now }
	mux := http.NewServeMux()
	a.Routes(mux)
	mux.HandleFunc("GET /api/data", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("secret")) })
	protected := a.Require(mux)
	h.h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/auth/") {
			mux.ServeHTTP(w, r)
			return
		}
		protected.ServeHTTP(w, r)
	})
	return h
}

func (h *harness) do(method, path, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.RemoteAddr = "203.0.113.7:5555"
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	h.h.ServeHTTP(w, r)
	return w
}

func sessionOf(w *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range w.Result().Cookies() {
		if c.Name == cookieName {
			return c
		}
	}
	return nil
}

func TestSignInWithCode(t *testing.T) {
	h := newHarness(t)
	if w := h.do("GET", "/api/data", "", nil); w.Code != 401 {
		t.Fatalf("data without a session: %d", w.Code)
	}
	// An unknown email gets the same answer, and Neon is not asked to send anything.
	if w := h.do("POST", "/api/auth/send-code", `{"email":"stranger@example.com"}`, nil); w.Code != 200 || len(h.neon.sent) != 0 {
		t.Fatalf("unknown email: %d, sent %v", w.Code, h.neon.sent)
	}
	if w := h.do("POST", "/api/auth/send-code", `{"email":" Owner@Example.com "}`, nil); w.Code != 200 || len(h.neon.sent) != 1 || h.neon.sent[0] != "owner@example.com" {
		t.Fatalf("allowed email: %d, sent %v", w.Code, h.neon.sent)
	}
	if h.neon.origins[0] != "http://dash.example:8080" {
		t.Fatalf("Neon must get the trusted origin, got %q", h.neon.origins[0])
	}
	if w := h.do("POST", "/api/auth/verify", `{"email":"owner@example.com","code":"999999"}`, nil); w.Code != 401 || sessionOf(w) != nil {
		t.Fatalf("a wrong code must not sign in: %d", w.Code)
	}
	w := h.do("POST", "/api/auth/verify", `{"email":"owner@example.com","code":"123456"}`, nil)
	c := sessionOf(w)
	if w.Code != 200 || c == nil || !c.HttpOnly || c.MaxAge != int(sessionLife.Seconds()) {
		t.Fatalf("the right code must sign in: %d %+v", w.Code, c)
	}
	if w := h.do("GET", "/api/data", "", c); w.Code != 200 || w.Body.String() != "secret" {
		t.Fatalf("data with a session: %d", w.Code)
	}
	var st map[string]any
	json.Unmarshal(h.do("GET", "/api/auth/status", "", c).Body.Bytes(), &st)
	if st["signed_in"] != true || st["email"] != "owner@example.com" {
		t.Fatalf("status: %v", st)
	}

	// A changed cookie is refused.
	bad := *c
	bad.Value = strings.Replace(c.Value, ".", "x.", 1)
	if w := h.do("GET", "/api/data", "", &bad); w.Code != 401 {
		t.Fatalf("tampered cookie: %d", w.Code)
	}

	// Neon is unreachable: a session it confirmed recently stays valid for
	// the grace period, then ends.
	h.neon.down = true
	h.now = h.now.Add(recheck + time.Second)
	if w := h.do("GET", "/api/data", "", c); w.Code != 200 {
		t.Fatalf("Neon down within the grace period: %d", w.Code)
	}
	h.now = h.now.Add(unreachableGrace)
	if w := h.do("GET", "/api/data", "", c); w.Code != 401 {
		t.Fatalf("Neon down past the grace period: %d", w.Code)
	}

	// Revoked in Neon: the next check ends the session.
	h.neon.down = false
	w = h.do("POST", "/api/auth/verify", `{"email":"owner@example.com","code":"123456"}`, nil)
	c = sessionOf(w)
	h.neon.revoked = true
	if w := h.do("GET", "/api/data", "", c); w.Code != 200 {
		t.Fatalf("within the recheck interval the session holds: %d", w.Code)
	}
	h.now = h.now.Add(recheck + time.Second)
	if w := h.do("GET", "/api/data", "", c); w.Code != 401 {
		t.Fatalf("a session revoked in Neon must end: %d", w.Code)
	}
}

func TestLogoutAndExpiry(t *testing.T) {
	h := newHarness(t)
	c := sessionOf(h.do("POST", "/api/auth/verify", `{"email":"owner@example.com","code":"123456"}`, nil))
	w := h.do("POST", "/api/auth/logout", "", c)
	if out := sessionOf(w); w.Code != 200 || out == nil || out.MaxAge >= 0 || h.neon.signouts != 1 {
		t.Fatalf("logout must clear the cookie and sign out of Neon: %d %+v %d", w.Code, out, h.neon.signouts)
	}
	c = sessionOf(h.do("POST", "/api/auth/verify", `{"email":"owner@example.com","code":"123456"}`, nil))
	h.now = h.now.Add(sessionLife)
	if w := h.do("GET", "/api/data", "", c); w.Code != 401 {
		t.Fatalf("an expired session must be refused: %d", w.Code)
	}
}

func TestRateLimitAndOff(t *testing.T) {
	h := newHarness(t)
	for i := 0; i < 5; i++ {
		h.do("POST", "/api/auth/send-code", `{"email":"owner@example.com"}`, nil)
	}
	if w := h.do("POST", "/api/auth/send-code", `{"email":"owner@example.com"}`, nil); w.Code != 429 {
		t.Fatalf("a sixth code in ten minutes must wait: %d", w.Code)
	}
	h.now = h.now.Add(11 * time.Minute)
	if w := h.do("POST", "/api/auth/send-code", `{"email":"owner@example.com"}`, nil); w.Code != 200 {
		t.Fatalf("after ten minutes codes flow again: %d", w.Code)
	}
	if New(Config{}) != nil {
		t.Fatal("no Neon Auth URL means sign-in is off")
	}
}

func cookieNamed(w *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range w.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// One click: the dashboard sends the browser to Google through Neon, and on
// the way back exchanges Neon's verifier, with the challenge it kept, for a
// session.
func TestGoogleSignIn(t *testing.T) {
	h := newHarness(t)
	w := h.do("GET", "/api/auth/google", "", nil)
	kept := cookieNamed(w, oauthCookie)
	if w.Code != 302 || w.Header().Get("Location") != "https://auth.example/init?token=t1" || kept == nil || !kept.HttpOnly {
		t.Fatalf("start: %d %q %+v", w.Code, w.Header().Get("Location"), kept)
	}
	w = h.do("GET", "/api/auth/callback?neon_auth_session_verifier=ver1", "", kept)
	c := sessionOf(w)
	if w.Code != 302 || w.Header().Get("Location") != "/" || c == nil || c.Value == "" {
		t.Fatalf("callback: %d %q %+v", w.Code, w.Header().Get("Location"), c)
	}
	if out := cookieNamed(w, oauthCookie); out == nil || out.MaxAge >= 0 {
		t.Fatal("the challenge cookie must be cleared")
	}
	if w := h.do("GET", "/api/data", "", c); w.Code != 200 {
		t.Fatalf("data after Google sign-in: %d", w.Code)
	}

	// Coming back without the kept challenge, with a forged one, after it
	// expired, or with Google's refusal, the browser lands on the sign-in
	// page with a message and no session.
	forged := *kept
	forged.Value = strings.Replace(kept.Value, ".", "x.", 1)
	for name, tc := range map[string]struct {
		path   string
		cookie *http.Cookie
	}{
		"no challenge": {"/api/auth/callback?neon_auth_session_verifier=ver1", nil},
		"forged":       {"/api/auth/callback?neon_auth_session_verifier=ver1", &forged},
		"bad verifier": {"/api/auth/callback?neon_auth_session_verifier=nope", kept},
		"refused":      {"/api/auth/callback?error=access_denied", kept},
	} {
		w := h.do("GET", tc.path, "", tc.cookie)
		if w.Code != 302 || !strings.HasPrefix(w.Header().Get("Location"), "/?login_error=") || sessionOf(w) != nil && sessionOf(w).Value != "" {
			t.Errorf("%s: %d %q", name, w.Code, w.Header().Get("Location"))
		}
	}
	h.now = h.now.Add(11 * time.Minute)
	if w := h.do("GET", "/api/auth/callback?neon_auth_session_verifier=ver1", "", kept); !strings.Contains(w.Header().Get("Location"), "expired") {
		t.Errorf("an expired challenge: %q", w.Header().Get("Location"))
	}
}

// A Google account that is not allowed gets no session, and its Neon
// session is closed.
func TestGoogleAccountNotAllowed(t *testing.T) {
	h := newHarness(t)
	h.neon.googleEmail = "someone.else@gmail.com"
	kept := cookieNamed(h.do("GET", "/api/auth/google", "", nil), oauthCookie)
	w := h.do("GET", "/api/auth/callback?neon_auth_session_verifier=ver1", "", kept)
	if c := sessionOf(w); w.Code != 302 || !strings.Contains(w.Header().Get("Location"), "not+allowed") || c != nil && c.Value != "" || h.neon.signouts != 1 {
		t.Fatalf("not allowed: %d %q signouts %d", w.Code, w.Header().Get("Location"), h.neon.signouts)
	}
}

// Each confirmation by Neon renews the cookie, so a dashboard in use stays
// signed in.
func TestSessionRenews(t *testing.T) {
	h := newHarness(t)
	c := sessionOf(h.do("POST", "/api/auth/verify", `{"email":"owner@example.com","code":"123456"}`, nil))
	if w := h.do("GET", "/api/data", "", c); sessionOf(w) != nil {
		t.Fatal("no renewal while the last confirmation is fresh")
	}
	h.now = h.now.Add(6 * 24 * time.Hour)
	w := h.do("GET", "/api/data", "", c)
	renewed := sessionOf(w)
	if w.Code != 200 || renewed == nil || renewed.MaxAge != int(sessionLife.Seconds()) {
		t.Fatalf("renewal after a confirmation: %d %+v", w.Code, renewed)
	}
	h.now = h.now.Add(2 * 24 * time.Hour) // past the first cookie's 7 days
	if w := h.do("GET", "/api/data", "", renewed); w.Code != 200 {
		t.Fatalf("the renewed cookie must still work: %d", w.Code)
	}
}
