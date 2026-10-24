// Package auth puts the dashboard behind Neon Auth (Managed Better Auth).
//
// The firm's server is the auth client. One click on "Continue with Google"
// starts Neon's social sign-in here: Neon hands this server a short-lived
// session challenge, the browser goes through Google, and Neon sends it back
// with a verifier that the server exchanges, with the challenge, for Neon's
// session. An emailed one-time code is the fallback. Either way the server
// keeps Neon's session inside a signed cookie of its own: Neon's cookies are
// Secure and cross-site, which a plain-http dashboard on another host cannot
// hold. Every API call needs the cookie, only the allowed emails get one, and
// each session is re-checked with Neon every few minutes (which also renews
// it), so signing out or deleting the user in Neon ends it.
package auth

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	cookieName       = "firm_session"
	oauthCookie      = "firm_oauth"       // the Neon session challenge during a Google sign-in
	sessionLife      = 7 * 24 * time.Hour // renewed on use, as Neon's own session
	recheck          = 5 * time.Minute    // how long a confirmed session is trusted without asking Neon
	unreachableGrace = time.Hour          // how long a session stays valid while Neon Auth is unreachable
	verifierParam    = "neon_auth_session_verifier"
)

type Config struct {
	Name    string   // shown on the sign-in page
	BaseURL string   // NEON_AUTH_BASE_URL (includes its path)
	Origin  string   // AUTH_ORIGIN: the dashboard's address, trusted in Neon Auth
	Allowed []string // AUTH_ALLOWED_EMAILS: who may sign in
	Secret  []byte   // SESSION_SECRET: signs the cookies
}

type Auth struct {
	cfg     Config
	allowed map[string]bool
	client  *http.Client
	now     func() time.Time

	mu      sync.Mutex
	checked map[string]time.Time // Neon session cookie → when Neon last confirmed it
	tries   map[string][]time.Time
}

// New returns nil (auth off) when no Neon Auth URL is configured.
func New(cfg Config) *Auth {
	if cfg.BaseURL == "" {
		return nil
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	cfg.Origin = strings.TrimRight(cfg.Origin, "/")
	if len(cfg.Secret) < 32 {
		cfg.Secret = make([]byte, 32)
		rand.Read(cfg.Secret)
		log.Print("auth: SESSION_SECRET is unset or short; sessions end when the firm restarts")
	}
	a := &Auth{cfg: cfg, allowed: map[string]bool{}, now: time.Now, checked: map[string]time.Time{}, tries: map[string][]time.Time{},
		client: &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	for _, e := range cfg.Allowed {
		if e = strings.ToLower(strings.TrimSpace(e)); e != "" {
			a.allowed[e] = true
		}
	}
	if len(a.allowed) == 0 {
		log.Print("auth: AUTH_ALLOWED_EMAILS is empty; nobody can sign in")
	}
	return a
}

// session is the signed cookie's content.
type session struct {
	Email   string `json:"e"`
	Neon    string `json:"n"` // Neon's session cookie, name=value
	Expires int64  `json:"x"` // Unix seconds
}

// sign and open protect a cookie value with an HMAC of the payload.
func (a *Auth) sign(v any) string {
	b, _ := json.Marshal(v)
	p := base64.RawURLEncoding.EncodeToString(b)
	return p + "." + a.mac(p)
}

func (a *Auth) mac(p string) string {
	m := hmac.New(sha256.New, a.cfg.Secret)
	m.Write([]byte(p))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func (a *Auth) open(value string, v any) bool {
	p, sig, ok := strings.Cut(value, ".")
	if !ok || !hmac.Equal([]byte(sig), []byte(a.mac(p))) {
		return false
	}
	b, err := base64.RawURLEncoding.DecodeString(p)
	return err == nil && json.Unmarshal(b, v) == nil
}

func (a *Auth) parse(value string) (session, bool) {
	var s session
	if !a.open(value, &s) || a.now().Unix() >= s.Expires || !a.allowed[strings.ToLower(s.Email)] {
		return session{}, false
	}
	return s, true
}

// current returns the request's valid session, asking Neon when the last
// confirmation is older than recheck; renewed reports that Neon just
// confirmed it, so the cookie's lifetime can start again.
func (a *Auth) current(r *http.Request) (s session, ok, renewed bool) {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return session{}, false, false
	}
	if s, ok = a.parse(c.Value); !ok {
		return session{}, false, false
	}
	a.mu.Lock()
	last, seen := a.checked[s.Neon]
	a.mu.Unlock()
	if seen && a.now().Sub(last) < recheck {
		return s, true, false
	}
	email, err := a.neonSession(s.Neon)
	switch {
	case err != nil && !errors.Is(err, errSignedOut) && seen && a.now().Sub(last) < unreachableGrace:
		return s, true, false // Neon Auth unreachable: keep a recently confirmed session
	case err != nil || !strings.EqualFold(email, s.Email):
		a.forget(s.Neon)
		return session{}, false, false
	}
	a.confirm(s.Neon)
	return s, true, true
}

func (a *Auth) confirm(neon string) {
	a.mu.Lock()
	a.checked[neon] = a.now()
	a.mu.Unlock()
}

func (a *Auth) forget(neon string) {
	a.mu.Lock()
	delete(a.checked, neon)
	a.mu.Unlock()
}

var errSignedOut = errors.New("session ended")

// neonSession asks Neon Auth who a session belongs to. errSignedOut means
// Neon answered that the session is over; any other error means Neon could
// not answer.
func (a *Auth) neonSession(cookie string) (string, error) {
	var out sessionReply
	status, _, err := a.call("GET", "/get-session", nil, cookie, &out)
	switch {
	case err != nil:
		return "", err
	case status >= 500:
		return "", fmt.Errorf("neon auth: status %d", status)
	case status != 200 || out.User.Email == "" || out.User.Banned:
		return "", errSignedOut
	}
	return out.User.Email, nil
}

type sessionReply struct {
	User struct {
		Email  string `json:"email"`
		Banned bool   `json:"banned"`
	} `json:"user"`
}

// call sends a request to Neon Auth (path may carry a query) and decodes
// its JSON reply into out.
func (a *Auth) call(method, path string, body any, cookie string, out any) (int, http.Header, error) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, a.cfg.BaseURL+path, rd)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Origin", a.cfg.Origin)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Neon-Auth-Middleware", "true") // a server-side client, as Neon's SDK proxy
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if out != nil && len(raw) > 0 {
		json.Unmarshal(raw, out)
	}
	return resp.StatusCode, resp.Header, nil
}

// Require lets a request through with a valid session and answers 401
// otherwise.
func (a *Auth) Require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s, ok, renewed := a.current(r)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "sign in required"})
			return
		}
		if renewed {
			a.startSession(w, r, s.Email, s.Neon)
		}
		next.ServeHTTP(w, r)
	})
}

// Routes registers the sign-in API: status, google and its callback,
// send-code and verify (the emailed-code fallback), and logout.
func (a *Auth) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/auth/status", func(w http.ResponseWriter, r *http.Request) {
		s, ok, renewed := a.current(r)
		if renewed {
			a.startSession(w, r, s.Email, s.Neon)
		}
		writeJSON(w, 200, map[string]any{"enabled": true, "signed_in": ok, "email": s.Email, "firm": a.cfg.Name})
	})
	mux.HandleFunc("GET /api/auth/google", a.google)
	mux.HandleFunc("GET /api/auth/callback", a.callback)
	mux.HandleFunc("POST /api/auth/send-code", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Email string }
		if !a.readJSON(w, r, &in) {
			return
		}
		if !a.allow(r, "code", 5) {
			tooMany(w)
			return
		}
		email := strings.ToLower(strings.TrimSpace(in.Email))
		// Unknown emails get the same answer and no email, so the page
		// reveals nothing about who can sign in.
		if a.allowed[email] {
			status, _, err := a.call("POST", "/email-otp/send-verification-otp", map[string]string{"email": email, "type": "sign-in"}, "", nil)
			if err != nil || status != 200 {
				log.Printf("auth: sending a sign-in code failed: status %d, %v", status, err)
				writeJSON(w, http.StatusBadGateway, map[string]any{"error": "could not send the code, try again"})
				return
			}
		}
		writeJSON(w, 200, map[string]any{"sent": true})
	})
	mux.HandleFunc("POST /api/auth/verify", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Email, Code string }
		if !a.readJSON(w, r, &in) {
			return
		}
		if !a.allow(r, "signin", 10) {
			tooMany(w)
			return
		}
		email := strings.ToLower(strings.TrimSpace(in.Email))
		if !a.allowed[email] {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "that code is not valid"})
			return
		}
		var out sessionReply
		status, hdr, err := a.call("POST", "/sign-in/email-otp", map[string]string{"email": email, "otp": strings.TrimSpace(in.Code)}, "", &out)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": "Neon Auth is unreachable, try again"})
			return
		}
		neon := neonCookies(hdr, "session_token")
		if status != 200 || neon == "" || !strings.EqualFold(out.User.Email, email) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "that code is not valid"})
			return
		}
		a.confirm(neon)
		a.startSession(w, r, email, neon)
		writeJSON(w, 200, map[string]any{"signed_in": true, "email": email})
	})
	mux.HandleFunc("POST /api/auth/logout", func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie(cookieName); err == nil {
			if s, ok := a.parse(c.Value); ok {
				a.call("POST", "/sign-out", map[string]any{}, s.Neon, nil)
				a.forget(s.Neon)
			}
		}
		a.setCookie(w, r, cookieName, "", -1)
		writeJSON(w, 200, map[string]any{"signed_out": true})
	})
}

// google starts a Google sign-in: Neon returns the address that sends the
// browser to Google, and a session challenge that this server keeps (in a
// short-lived signed cookie) to complete the sign-in on the way back.
func (a *Auth) google(w http.ResponseWriter, r *http.Request) {
	if !a.allow(r, "signin", 10) {
		back(w, r, "Too many sign-in attempts, wait a few minutes")
		return
	}
	var out struct {
		URL string `json:"url"`
	}
	status, hdr, err := a.call("POST", "/sign-in/social", map[string]string{"provider": "google", "callbackURL": a.cfg.Origin + "/api/auth/callback"}, "", &out)
	challenge := neonCookies(hdr, "session_challenge", "session_challange")
	if err != nil || status != 200 || challenge == "" || !strings.HasPrefix(out.URL, "https://") {
		log.Printf("auth: starting Google sign-in failed: status %d, %v", status, err)
		back(w, r, "Google sign-in is unavailable right now, try again")
		return
	}
	a.setCookie(w, r, oauthCookie, a.sign(map[string]any{"c": challenge, "x": a.now().Add(10 * time.Minute).Unix()}), 600)
	http.Redirect(w, r, out.URL, http.StatusFound)
}

// callback finishes a Google sign-in: Neon sends the browser back with a
// verifier, which with the kept challenge buys Neon's session.
func (a *Auth) callback(w http.ResponseWriter, r *http.Request) {
	a.setCookie(w, r, oauthCookie, "", -1)
	verifier := r.URL.Query().Get(verifierParam)
	var kept struct {
		C string `json:"c"`
		X int64  `json:"x"`
	}
	c, err := r.Cookie(oauthCookie)
	switch {
	case r.URL.Query().Get("error") != "":
		e := r.URL.Query().Get("error")
		log.Printf("auth: Google sign-in returned error %q", e)
		back(w, r, "Google sign-in did not complete ("+e+")")
		return
	case verifier == "" || err != nil || !a.open(c.Value, &kept) || a.now().Unix() > kept.X:
		back(w, r, "That sign-in expired, try again")
		return
	}
	var out sessionReply
	status, hdr, err := a.call("GET", "/get-session?"+url.Values{verifierParam: {verifier}}.Encode(), nil, kept.C, &out)
	neon := neonCookies(hdr, "session_token")
	email := strings.ToLower(out.User.Email)
	switch {
	case err != nil || status != 200 || neon == "" || email == "":
		log.Printf("auth: finishing Google sign-in failed: status %d, %v", status, err)
		back(w, r, "Google sign-in did not complete, try again")
		return
	case !a.allowed[email]:
		a.call("POST", "/sign-out", map[string]any{}, neon, nil)
		back(w, r, email+" is not allowed to use this dashboard")
		return
	}
	a.confirm(neon)
	a.startSession(w, r, email, neon)
	http.Redirect(w, r, "/", http.StatusFound)
}

// back returns the browser to the sign-in page with a message.
func back(w http.ResponseWriter, r *http.Request, msg string) {
	http.Redirect(w, r, "/?"+url.Values{"login_error": {msg}}.Encode(), http.StatusFound)
}

func (a *Auth) startSession(w http.ResponseWriter, r *http.Request, email, neon string) {
	a.setCookie(w, r, cookieName, a.sign(session{Email: email, Neon: neon, Expires: a.now().Add(sessionLife).Unix()}), int(sessionLife.Seconds()))
}

// neonCookies picks Neon's cookies whose names end in one of the suffixes
// out of a reply, as a Cookie header value.
func neonCookies(h http.Header, suffixes ...string) string {
	var out []string
	for _, c := range (&http.Response{Header: h}).Cookies() {
		for _, s := range suffixes {
			if strings.HasSuffix(c.Name, s) && c.Value != "" {
				out = append(out, c.Name+"="+c.Value)
				break
			}
		}
	}
	return strings.Join(out, "; ")
}

func (a *Auth) setCookie(w http.ResponseWriter, r *http.Request, name, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: "/", MaxAge: maxAge, HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"})
}

// allow rate-limits sign-in requests per client address: at most n in ten
// minutes for each kind.
func (a *Auth) allow(r *http.Request, kind string, n int) bool {
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		ip = r.RemoteAddr
	}
	key, now := kind+" "+ip, a.now()
	a.mu.Lock()
	defer a.mu.Unlock()
	var recent []time.Time
	for _, t := range a.tries[key] {
		if now.Sub(t) < 10*time.Minute {
			recent = append(recent, t)
		}
	}
	if len(recent) >= n {
		a.tries[key] = recent
		return false
	}
	a.tries[key] = append(recent, now)
	return true
}

func tooMany(w http.ResponseWriter) {
	writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "too many attempts, wait a few minutes"})
}

func (a *Auth) readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(v); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "bad request"})
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
