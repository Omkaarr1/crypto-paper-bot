// Package realtime seals live SQL queries for Neon Realtime. The dashboard
// subscribes to a sealed query over the Live SQL API (a WebSocket) and
// receives its rows, then every committed change to them. A sealed query is
// an encrypted, short-lived capability: the browser can use it but cannot
// read or change its SQL.
//
// Sealing follows @neon/realtime's server SDK and its public contract
// (schema realtime-query-capability-v1): a compact JWE with "dir" key
// management and A256GCM, keyed by NEON_REALTIME_SECRET. It is local
// cryptography with no network call.
package realtime

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const (
	secretPrefix = "nrt_live_1"
	lifetime     = 60 // seconds a sealed query stays valid, as in the SDK
	maxToken     = 262144
)

// The fingerprint domain the SDK and the proxy use.
var fingerprintDomain = []byte("neon-live-query-fingerprint-v1\x00")

// Sealed is the SDK's SealedLiveQuery: what the browser client subscribes with.
type Sealed struct {
	Capability       string `json:"capability"`
	QueryFingerprint string `json:"queryFingerprint"`
	ExpiresAt        int64  `json:"expiresAt"` // Unix milliseconds
}

type Sealer struct {
	URL      string // the Live SQL API URL the browser connects to
	key      []byte
	database string
	now      func() time.Time
}

// New returns a sealer for the database named in databaseURL. secret is
// NEON_REALTIME_SECRET and realtimeURL is NEON_REALTIME_URL.
func New(secret, realtimeURL, databaseURL string) (*Sealer, error) {
	key, err := parseSecret(secret)
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("database URL: %w", err)
	}
	db := strings.TrimPrefix(u.Path, "/")
	if db == "" || len(db) > 63 || strings.ContainsRune(db, 0) {
		return nil, errors.New("database URL names no valid database")
	}
	if realtimeURL == "" {
		return nil, errors.New("no Realtime URL")
	}
	return &Sealer{URL: realtimeURL, key: key, database: db, now: time.Now}, nil
}

func parseSecret(secret string) ([]byte, error) {
	enc, ok := strings.CutPrefix(secret, secretPrefix)
	if !ok {
		return nil, errors.New("invalid Realtime secret")
	}
	key, err := base64.RawURLEncoding.DecodeString(enc)
	if err != nil || len(key) != 32 || base64.RawURLEncoding.EncodeToString(key) != enc {
		return nil, errors.New("invalid Realtime secret")
	}
	return key, nil
}

type param struct {
	TypeOID uint32  `json:"type_oid"`
	Value   *string `json:"value"`
}

// Seal seals a read-only, deterministic SELECT with $1, $2, … placeholders.
// Each parameter is sent as text with type OID 0, so Postgres infers its
// type from the SQL (the SDK's handling of bare strings and numbers).
func (s *Sealer) Seal(sql string, params ...string) (Sealed, error) {
	ps := make([]param, len(params))
	for i, p := range params {
		v := base64.StdEncoding.EncodeToString([]byte(p))
		ps[i] = param{Value: &v}
	}
	fp := fingerprint(sql, ps)
	iat := s.now().Unix()
	claims, err := marshal(struct {
		V            int     `json:"v"`
		Aud          string  `json:"aud"`
		Database     string  `json:"database"`
		ErrorDetails string  `json:"error_details"`
		Fingerprint  string  `json:"query_fingerprint"`
		SQL          string  `json:"sql"`
		Parameters   []param `json:"parameters"`
		Iat          int64   `json:"iat"`
		Exp          int64   `json:"exp"`
	}{1, "realtime-proxy", s.database, "safe", fp, sql, ps, iat, iat + lifetime})
	if err != nil {
		return Sealed{}, err
	}
	token, err := s.encrypt(claims)
	if err != nil {
		return Sealed{}, err
	}
	return Sealed{Capability: token, QueryFingerprint: fp, ExpiresAt: (iat + lifetime) * 1000}, nil
}

// fingerprint is the query's stable identity: SHA-256 over the domain and the
// canonical JSON of the SQL and parameters, exactly as JSON.stringify writes it.
func fingerprint(sql string, ps []param) string {
	if ps == nil {
		ps = []param{}
	}
	canon, _ := marshal(struct {
		SQL        string  `json:"sql"`
		Parameters []param `json:"parameters"`
	}{sql, ps})
	sum := sha256.Sum256(append(append([]byte{}, fingerprintDomain...), canon...))
	return hex.EncodeToString(sum[:])
}

// marshal encodes like JSON.stringify: no HTML escaping, no trailing newline.
func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

// The protected header: {"alg":"dir","enc":"A256GCM","v":1}.
var header = base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"dir","enc":"A256GCM","v":1}`))

func (s *Sealer) encrypt(claims []byte) (string, error) {
	block, err := aes.NewCipher(s.key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	iv := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(iv); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nil, iv, claims, []byte(header))
	ct, tag := sealed[:len(sealed)-gcm.Overhead()], sealed[len(sealed)-gcm.Overhead():]
	b64 := base64.RawURLEncoding.EncodeToString
	token := header + ".." + b64(iv) + "." + b64(ct) + "." + b64(tag)
	if len(token) > maxToken {
		return "", errors.New("live-query capability exceeds the size limit")
	}
	return token, nil
}

// open decrypts a capability (tests use it to compare with the SDK's).
func (s *Sealer) open(token string) ([]byte, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 5 || parts[1] != "" {
		return nil, errors.New("not a compact JWE")
	}
	d := base64.RawURLEncoding.DecodeString
	iv, err1 := d(parts[2])
	ct, err2 := d(parts[3])
	tag, err3 := d(parts[4])
	if err := errors.Join(err1, err2, err3); err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(s.key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return gcm.Open(nil, iv, append(ct, tag...), []byte(parts[0]))
}
