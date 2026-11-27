package service

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/alcorops/alcorops/internal/server/hub"
	"github.com/alcorops/alcorops/internal/server/store"
	"github.com/alcorops/alcorops/internal/shared/protocol"
)

func generateEphemeralTestPEM(t *testing.T, passphrase string) string {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var block *pem.Block
	if passphrase != "" {
		block, err = ssh.MarshalPrivateKeyWithPassphrase(priv, "test-only", []byte(passphrase))
	} else {
		block, err = ssh.MarshalPrivateKey(priv, "test-only")
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(block))
}

func TestValidateBootstrapRequestAndSecretHygiene(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "bootstrap.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	node, rawToken, err := st.CreateNode(store.Node{
		ID:      "gpu-02",
		SSHHost: "127.0.0.1",
		SSHPort: 22,
		SSHUser: "root",
	})
	if err != nil {
		t.Fatal(err)
	}

	fakeBin := filepath.Join(t.TempDir(), "alcorops-agent")
	if err := os.WriteFile(fakeBin, []byte("ELF-MOCK-AGENT"), 0o755); err != nil {
		t.Fatal(err)
	}

	svc := New(st, hub.New())
	svc.AgentBinaryPath = fakeBin
	testPEM := generateEphemeralTestPEM(t, "should-never-appear")
	testPlainPEM := generateEphemeralTestPEM(t, "")

	// 1. Invalid auth_method
	err = svc.ValidateBootstrapRequest(node, &protocol.BootstrapNodeRequest{
		AuthMethod:  "kerberos",
		ServerWSURL: "ws://127.0.0.1:8080/api/v1/agent/connect",
		RotateToken: true,
	})
	if err == nil {
		t.Fatal("expected error for invalid auth_method")
	}

	// 2. Invalid WS URL
	err = svc.ValidateBootstrapRequest(node, &protocol.BootstrapNodeRequest{
		AuthMethod:  "password",
		Password:    "ephemeral-pass",
		ServerWSURL: "http://127.0.0.1:8080/api/v1/agent/connect",
		RotateToken: true,
	})
	if err == nil {
		t.Fatal("expected error for non-ws/wss server_ws_url")
	}

	// 3. Invalid private key
	err = svc.ValidateBootstrapRequest(node, &protocol.BootstrapNodeRequest{
		AuthMethod:  "key",
		PrivateKey:  "NOT-A-KEY",
		ServerWSURL: "ws://127.0.0.1:8080/api/v1/agent/connect",
		RotateToken: true,
	})
	if err == nil {
		t.Fatal("expected error for invalid private key")
	}

	// 4. Wrong agent_token without rotate_token
	err = svc.ValidateBootstrapRequest(node, &protocol.BootstrapNodeRequest{
		AuthMethod:  "password",
		Password:    "ephemeral-pass",
		ServerWSURL: "ws://127.0.0.1:8080/api/v1/agent/connect",
		AgentToken:  "wrong-token",
	})
	if err == nil {
		t.Fatal("expected error for mismatched agent_token")
	}

	// 5. Valid encrypted key auth + rotate_token
	reqKey := protocol.BootstrapNodeRequest{
		AuthMethod:  "key",
		PrivateKey:  testPEM,
		Passphrase:  "should-never-appear",
		ServerWSURL: "ws://127.0.0.1:8080/api/v1/agent/connect",
		RotateToken: true,
	}
	if err := svc.ValidateBootstrapRequest(node, &reqKey); err != nil {
		t.Fatalf("expected valid encrypted key bootstrap request, got: %v", err)
	}

	// 5b. Valid unencrypted key auth + rotate_token
	reqPlainKey := protocol.BootstrapNodeRequest{
		AuthMethod:  "key",
		PrivateKey:  testPlainPEM,
		ServerWSURL: "ws://127.0.0.1:8080/api/v1/agent/connect",
		RotateToken: true,
	}
	if err := svc.ValidateBootstrapRequest(node, &reqPlainKey); err != nil {
		t.Fatalf("expected valid unencrypted key bootstrap request, got: %v", err)
	}

	// 6. Valid password auth + matching existing token
	reqPass := protocol.BootstrapNodeRequest{
		AuthMethod:  "password",
		Password:    "super-secret-password-999",
		ServerWSURL: "wss://127.0.0.1:8443/api/v1/agent/connect",
		AgentToken:  rawToken,
	}
	if err := svc.ValidateBootstrapRequest(node, &reqPass); err != nil {
		t.Fatalf("expected valid password bootstrap request, got: %v", err)
	}

	// 7. Secret hygiene: sanitized payload must contain zero secrets
	for _, sanitized := range []sanitizedBootstrapPayload{
		sanitizeBootstrapPayload(reqKey),
		sanitizeBootstrapPayload(reqPass),
	} {
		b, _ := json.Marshal(sanitized)
		text := string(b)
		for _, secret := range []string{"BEGIN OPENSSH", "should-never-appear", "super-secret-password-999", rawToken} {
			if strings.Contains(text, secret) {
				t.Fatalf("sanitized payload leaked secret %q: %s", secret, text)
			}
		}
	}
}
