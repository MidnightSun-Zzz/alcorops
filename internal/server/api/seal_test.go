package api

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alcorops/alcorops/internal/server/hub"
	"github.com/alcorops/alcorops/internal/server/service"
	"github.com/alcorops/alcorops/internal/server/store"
)

// sealForTest mirrors web/src/api/seal.ts.
func sealForTest(t *testing.T, ch sealChallenge, method, path string, body any) []byte {
	t.Helper()
	serverPub, err := b64.DecodeString(ch.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	peer, err := ecdh.X25519().NewPublicKey(serverPub)
	if err != nil {
		t.Fatal(err)
	}
	eph, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := eph.ECDH(peer)
	if err != nil {
		t.Fatal(err)
	}
	epk := eph.PublicKey().Bytes()
	key, err := hkdf.Key(sha256.New, shared, append(append([]byte{}, epk...), serverPub...), sealInfo, 32)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := aes.NewCipher(key)
	gcm, _ := cipher.NewGCM(block)
	iv := make([]byte, 12)
	_, _ = rand.Read(iv)
	inner, _ := json.Marshal(map[string]any{"nonce": ch.Nonce, "body": body})
	ct := gcm.Seal(nil, iv, inner, sealAAD(ch.KID, method, path))
	out, _ := json.Marshal(sealedEnvelope{V: 1, KID: ch.KID, EPK: b64.EncodeToString(epk), IV: b64.EncodeToString(iv), CT: b64.EncodeToString(ct)})
	return out
}

func TestSealerRejectsTamperReplayPathAndExpiry(t *testing.T) {
	s, err := NewSealer()
	if err != nil {
		t.Fatal(err)
	}
	open := func(raw []byte, method, path string) ([]byte, error) {
		var env sealedEnvelope
		if err := json.Unmarshal(raw, &env); err != nil {
			t.Fatal(err)
		}
		return s.Open(env, method, path)
	}

	ch, _ := s.Challenge("1.1.1.1")
	raw := sealForTest(t, ch, http.MethodPost, "/api/v1/auth/password", map[string]string{"new_password": "x"})
	plain, err := open(raw, http.MethodPost, "/api/v1/auth/password")
	if err != nil || string(plain) != `{"new_password":"x"}` {
		t.Fatalf("round trip failed: %s %v", plain, err)
	}
	if _, err := open(raw, http.MethodPost, "/api/v1/auth/password"); err == nil {
		t.Fatal("replayed envelope must be rejected")
	}

	ch, _ = s.Challenge("1.1.1.1")
	raw = sealForTest(t, ch, http.MethodPost, "/api/v1/users", map[string]string{"password": "x"})
	if _, err := open(raw, http.MethodPatch, "/api/v1/users"); err == nil {
		t.Fatal("method mismatch must be rejected")
	}
	if _, err := open(raw, http.MethodPost, "/api/v1/nodes"); err == nil {
		t.Fatal("path mismatch must be rejected")
	}

	ch, _ = s.Challenge("1.1.1.1")
	raw = sealForTest(t, ch, http.MethodPost, "/x", "v")
	var env sealedEnvelope
	_ = json.Unmarshal(raw, &env)
	ctBytes, _ := b64.DecodeString(env.CT)
	ctBytes[0] ^= 1
	env.CT = b64.EncodeToString(ctBytes)
	if _, err := s.Open(env, http.MethodPost, "/x"); err == nil {
		t.Fatal("tampered ciphertext must be rejected")
	}

	base := time.Now()
	s.now = func() time.Time { return base }
	ch, _ = s.Challenge("1.1.1.1")
	raw = sealForTest(t, ch, http.MethodPost, "/x", "v")
	s.now = func() time.Time { return base.Add(sealNonceTTL + time.Second) }
	if _, err := open(raw, http.MethodPost, "/x"); err == nil {
		t.Fatal("expired nonce must be rejected")
	}
}

func TestSealedLoginAndPasswordChangeThroughRouter(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "seal.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.EnsureAdminUser("admin", "admin-pass-123"); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(NewRouter(service.New(st, hub.New()), NewAuthManager("test-jwt-secret", time.Hour, st)))
	defer ts.Close()

	challenge := func() sealChallenge {
		resp, err := http.Post(ts.URL+"/api/v1/seal/challenge", "application/json", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var ch sealChallenge
		if err := json.NewDecoder(resp.Body).Decode(&ch); err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("challenge failed: %d %v", resp.StatusCode, err)
		}
		return ch
	}
	sealedDo := func(method, path, tok string, raw []byte) *http.Response {
		req, _ := http.NewRequest(method, ts.URL+path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", sealContentType)
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	loginBody := sealForTest(t, challenge(), http.MethodPost, "/api/v1/auth/login", map[string]string{"username": "admin", "password": "admin-pass-123"})
	if strings.Contains(string(loginBody), "admin-pass-123") {
		t.Fatal("sealed body leaks the password")
	}
	resp := sealedDo(http.MethodPost, "/api/v1/auth/login", "", loginBody)
	var doc struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&doc)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || doc.Token == "" {
		t.Fatalf("sealed login failed: %d", resp.StatusCode)
	}

	replay := sealedDo(http.MethodPost, "/api/v1/auth/login", "", loginBody)
	var errDoc struct {
		Code string `json:"code"`
	}
	_ = json.NewDecoder(replay.Body).Decode(&errDoc)
	_ = replay.Body.Close()
	if replay.StatusCode != http.StatusBadRequest || errDoc.Code != sealErrCode {
		t.Fatalf("replayed login must fail with seal code, got %d %q", replay.StatusCode, errDoc.Code)
	}

	pwd := sealForTest(t, challenge(), http.MethodPost, "/api/v1/auth/password", map[string]string{"old_password": "admin-pass-123", "new_password": "admin-pass-456"})
	pwdResp := sealedDo(http.MethodPost, "/api/v1/auth/password", doc.Token, pwd)
	_ = pwdResp.Body.Close()
	if pwdResp.StatusCode != http.StatusOK {
		t.Fatalf("sealed password change failed: %d", pwdResp.StatusCode)
	}

	plainResp, err := http.Post(ts.URL+"/api/v1/auth/login", "application/json", strings.NewReader(`{"username":"admin","password":"admin-pass-456"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = plainResp.Body.Close()
	if plainResp.StatusCode != http.StatusOK {
		t.Fatalf("plain JSON login must keep working, got %d", plainResp.StatusCode)
	}
}
