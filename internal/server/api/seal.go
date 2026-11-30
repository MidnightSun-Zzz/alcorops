package api

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"sync"
	"time"
)

// Sealed requests keep credentials out of browser DevTools payloads, HAR exports
// and proxy body logs. The browser encrypts the JSON body to an in-memory X25519
// key using a single-use server nonce; this middleware restores the plain JSON
// before routing so handlers stay unchanged. It does not replace HTTPS.
const (
	sealContentType    = "application/vnd.alcorops.sealed+json"
	sealInfo           = "alcorops-seal-v1"
	sealNonceTTL       = 60 * time.Second
	sealMaxBody        = 8 << 20
	sealMaxPending     = 20000
	sealPerIPPerMinute = 300
	sealErrCode        = "seal_invalid"
)

var errSealRejected = errors.New("请求已过期，请重试")

type Sealer struct {
	priv *ecdh.PrivateKey
	pub  []byte
	kid  string
	now  func() time.Time

	mu        sync.Mutex
	nonces    map[string]time.Time
	ipHits    map[string]*sealIPWindow
	lastSweep time.Time
}

type sealIPWindow struct {
	start time.Time
	count int
}

type sealChallenge struct {
	KID       string    `json:"kid"`
	PublicKey string    `json:"public_key"`
	Nonce     string    `json:"nonce"`
	ExpiresAt time.Time `json:"expires_at"`
}

type sealedEnvelope struct {
	V   int    `json:"v"`
	KID string `json:"kid"`
	EPK string `json:"epk"`
	IV  string `json:"iv"`
	CT  string `json:"ct"`
}

type sealedPayload struct {
	Nonce string          `json:"nonce"`
	Body  json.RawMessage `json:"body"`
}

func NewSealer() (*Sealer, error) {
	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	kid := make([]byte, 8)
	if _, err := rand.Read(kid); err != nil {
		return nil, err
	}
	return &Sealer{
		priv:   priv,
		pub:    priv.PublicKey().Bytes(),
		kid:    hex.EncodeToString(kid),
		now:    time.Now,
		nonces: make(map[string]time.Time),
		ipHits: make(map[string]*sealIPWindow),
	}, nil
}

var b64 = base64.RawURLEncoding

func (s *Sealer) Challenge(ip string) (sealChallenge, error) {
	now := s.now()
	nonceRaw := make([]byte, 16)
	if _, err := rand.Read(nonceRaw); err != nil {
		return sealChallenge{}, err
	}
	nonce := b64.EncodeToString(nonceRaw)

	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepLocked(now)
	win := s.ipHits[ip]
	if win == nil || now.Sub(win.start) >= time.Minute {
		win = &sealIPWindow{start: now}
		s.ipHits[ip] = win
	}
	if win.count >= sealPerIPPerMinute || len(s.nonces) >= sealMaxPending {
		return sealChallenge{}, errSealBusy
	}
	win.count++
	exp := now.Add(sealNonceTTL)
	s.nonces[nonce] = exp
	return sealChallenge{
		KID:       s.kid,
		PublicKey: b64.EncodeToString(s.pub),
		Nonce:     nonce,
		ExpiresAt: exp.UTC(),
	}, nil
}

var errSealBusy = errors.New("请求过于频繁，请稍后再试")

func (s *Sealer) sweepLocked(now time.Time) {
	if now.Sub(s.lastSweep) < 10*time.Second && len(s.nonces) < sealMaxPending {
		return
	}
	s.lastSweep = now
	for n, exp := range s.nonces {
		if !now.Before(exp) {
			delete(s.nonces, n)
		}
	}
	for ip, win := range s.ipHits {
		if now.Sub(win.start) >= time.Minute {
			delete(s.ipHits, ip)
		}
	}
}

func (s *Sealer) consumeNonce(nonce string) bool {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	exp, ok := s.nonces[nonce]
	if !ok {
		return false
	}
	delete(s.nonces, nonce)
	return now.Before(exp)
}

func sealAAD(kid, method, path string) []byte {
	return []byte(sealInfo + "\n" + kid + "\n" + method + "\n" + path)
}

// Open decrypts a sealed envelope addressed to method and path and returns the inner JSON body.
func (s *Sealer) Open(env sealedEnvelope, method, path string) ([]byte, error) {
	if env.V != 1 || env.KID != s.kid {
		return nil, errSealRejected
	}
	epk, err := b64.DecodeString(env.EPK)
	if err != nil {
		return nil, errSealRejected
	}
	iv, err := b64.DecodeString(env.IV)
	if err != nil || len(iv) != 12 {
		return nil, errSealRejected
	}
	ct, err := b64.DecodeString(env.CT)
	if err != nil {
		return nil, errSealRejected
	}
	peer, err := ecdh.X25519().NewPublicKey(epk)
	if err != nil {
		return nil, errSealRejected
	}
	shared, err := s.priv.ECDH(peer)
	if err != nil {
		return nil, errSealRejected
	}
	salt := append(append([]byte{}, epk...), s.pub...)
	key, err := hkdf.Key(sha256.New, shared, salt, sealInfo, 32)
	if err != nil {
		return nil, errSealRejected
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, errSealRejected
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, errSealRejected
	}
	plain, err := gcm.Open(nil, iv, ct, sealAAD(env.KID, method, path))
	if err != nil {
		return nil, errSealRejected
	}
	var payload sealedPayload
	if err := json.Unmarshal(plain, &payload); err != nil || payload.Nonce == "" {
		return nil, errSealRejected
	}
	if !s.consumeNonce(payload.Nonce) {
		return nil, errSealRejected
	}
	if len(payload.Body) == 0 {
		return []byte("null"), nil
	}
	return payload.Body, nil
}

func isSealedRequest(r *http.Request) bool {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && mt == sealContentType
}

func (s *Sealer) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isSealedRequest(r) {
			next.ServeHTTP(w, r)
			return
		}
		var env sealedEnvelope
		if err := json.NewDecoder(io.LimitReader(r.Body, sealMaxBody)).Decode(&env); err != nil {
			writeSealErr(w, errSealRejected)
			return
		}
		_ = r.Body.Close()
		plain, err := s.Open(env, r.Method, r.URL.Path)
		if err != nil {
			writeSealErr(w, err)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(plain))
		r.ContentLength = int64(len(plain))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Del("Content-Length")
		next.ServeHTTP(w, r)
	})
}

func (s *Sealer) handleChallenge(w http.ResponseWriter, r *http.Request) {
	ch, err := s.Challenge(clientIP(r))
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, errSealBusy) {
			status = http.StatusTooManyRequests
		}
		writeErr(w, status, err.Error())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, ch)
}

func writeSealErr(w http.ResponseWriter, err error) {
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error(), "code": sealErrCode})
}
