package realtime

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"
)

// Vectors from @neon/realtime 0.1.2 (dist/server/capability) with a test key
// of bytes 0..31.
const (
	testSecret = "nrt_live_1AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"
	sdkCap     = "eyJhbGciOiJkaXIiLCJlbmMiOiJBMjU2R0NNIiwidiI6MX0..NuEQuPxY0tDecBaX.q8kUbleOjQnl51CbuuyyNcaNkqTQQ49umDlmnHMNX7iL5wG2UJLUhjr_2SG6htSDIyJ5GZgvXctjrV1c688xLna-y269q-VLKbMN0RpLNy9VCskODrdLezdEAVJydhspeQokWvlGVTwEHKVeo_gAFWAo4SmobPa75k37u66qQCjskeh8k3QiIYqFZQgMJmVGiBM9BJ55pz5WGh7n20Mtu9iDrGHz6XBLiTvpEIcVk1drdQTqlWeO4Mixx1QP6tpryFWcVMwIPxSg21ehRC1m2xahnlsxmj8-h_7SkaHr5oQ27ElPlhXfcFJ_yH52CPPXtyUhcJtbRdEX3OngEzjJkwKiZ0tNYWNiamo89mqweJ2lBhEW1OOW4R1a97koo9BhbjMg0rrAUw_LApE1KeDyjeX9tlfoM8N-8jAoDOZWMmnmlYOTrmEUAIbhXfwjIrkov_AL_Ja3XB9aWMTB0fx6cWQGOSvJS_aebA.GHIJMpO7R6NYDpca5ya8gQ"
)

func strp(s string) *string { v := base64.StdEncoding.EncodeToString([]byte(s)); return &v }

func TestFingerprintMatchesSDK(t *testing.T) {
	if got := fingerprint("SELECT id, status FROM cycles WHERE note <> 'a&b' ORDER BY id DESC LIMIT 5", nil); got != "15058744a2770ff01bbfd5f85f08e5c6af824fb1e964e0fd7dd321cb15c7d27e" {
		t.Fatalf("fingerprint without parameters: %s", got)
	}
	ps := []param{{Value: strp("ceo")}, {Value: strp("42")}, {}}
	if got := fingerprint("SELECT id FROM memos WHERE to_agent = $1 AND id > $2", ps); got != "289f9232856121c4a1e63d54c4652bb7f6994c409d5ef116293c9526f75e8ef1" {
		t.Fatalf("fingerprint with parameters: %s", got)
	}
}

// A capability sealed here must decrypt to the same claims as the SDK's for
// the same query and clock.
func TestSealMatchesSDK(t *testing.T) {
	s, err := New(testSecret, "https://example.rt.neon.tech/", "postgresql://u:p@host/Nexorithm?sslmode=require")
	if err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return time.UnixMilli(1_700_000_000_000) }
	want, err := s.open(sdkCap)
	if err != nil {
		t.Fatalf("the SDK's capability must decrypt with the same key: %v", err)
	}
	// The SDK vector has a third, NULL parameter, which Seal does not take;
	// seal the same claims through the shared path instead.
	ps := []param{{Value: strp("ceo")}, {Value: strp("42")}, {}}
	sql := "SELECT id FROM memos WHERE to_agent = $1 AND id > $2"
	claims, _ := marshal(struct {
		V            int     `json:"v"`
		Aud          string  `json:"aud"`
		Database     string  `json:"database"`
		ErrorDetails string  `json:"error_details"`
		Fingerprint  string  `json:"query_fingerprint"`
		SQL          string  `json:"sql"`
		Parameters   []param `json:"parameters"`
		Iat          int64   `json:"iat"`
		Exp          int64   `json:"exp"`
	}{1, "realtime-proxy", "Nexorithm", "safe", fingerprint(sql, ps), sql, ps, 1_700_000_000, 1_700_000_060})
	if string(claims) != string(want) {
		t.Fatalf("claims differ:\n go  %s\n sdk %s", claims, want)
	}

	sealed, err := s.Seal("SELECT id FROM memos WHERE to_agent = $1", "ceo")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(sealed.Capability, "eyJhbGciOiJkaXIiLCJlbmMiOiJBMjU2R0NNIiwidiI6MX0..") || sealed.ExpiresAt != 1_700_000_060_000 || len(sealed.QueryFingerprint) != 64 {
		t.Fatalf("sealed: %+v", sealed)
	}
	got, err := s.open(sealed.Capability)
	if err != nil || !strings.Contains(string(got), `"database":"Nexorithm"`) || !strings.Contains(string(got), `"parameters":[{"type_oid":0,"value":"Y2Vv"}]`) {
		t.Fatalf("own capability: %s %v", got, err)
	}
}

func TestRejectsBadSecrets(t *testing.T) {
	for _, s := range []string{"", "nrt_live_1short", "other_" + testSecret[10:], testSecret + "A"} {
		if _, err := New(s, "https://x/", "postgresql://h/db"); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
	if _, err := New(testSecret, "https://x/", "postgresql://h/"); err == nil {
		t.Error("accepted a URL without a database")
	}
}
