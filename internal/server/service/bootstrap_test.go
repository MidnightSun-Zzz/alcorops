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

func TestNormalizeLinuxArch(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{in: "x86_64\n", want: "amd64"},
		{in: "  AMD64  ", want: "amd64"},
		{in: "aarch64\n", want: "arm64"},
		{in: "arm64", want: "arm64"},
		{in: "riscv64", wantErr: true},
		{in: "   ", wantErr: true},
	}
	for _, tc := range cases {
		got, err := normalizeLinuxArch(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("normalizeLinuxArch(%q): expected error, got %q", tc.in, got)
			}
			continue
		}
		if err != nil {
			t.Fatalf("normalizeLinuxArch(%q): unexpected error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("normalizeLinuxArch(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestResolveAgentBinaryForArch(t *testing.T) {
	t.Run("docker layout resolves both amd64 and arm64 from symlinked path", func(t *testing.T) {
		dir := t.TempDir()
		amdPath := filepath.Join(dir, "alcorops-agent-linux-amd64")
		armPath := filepath.Join(dir, "alcorops-agent-linux-arm64")
		linkPath := filepath.Join(dir, "alcorops-agent")
		if err := os.WriteFile(amdPath, []byte("ELF-AMD64"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(armPath, []byte("ELF-ARM64"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(amdPath, linkPath); err != nil {
			t.Fatal(err)
		}

		svc := &Service{AgentBinaryPath: linkPath}
		gotAMD, err := svc.resolveAgentBinaryForArch("x86_64")
		if err != nil || gotAMD != amdPath {
			t.Fatalf("amd64 resolve = (%q, %v), want (%q, nil)", gotAMD, err, amdPath)
		}
		gotARM, err := svc.resolveAgentBinaryForArch("aarch64")
		if err != nil || gotARM != armPath {
			t.Fatalf("arm64 resolve = (%q, %v), want (%q, nil)", gotARM, err, armPath)
		}
	})

	t.Run("missing arm64 never falls back to amd64 symlink", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		amdPath := filepath.Join(dir, "alcorops-agent-linux-amd64")
		linkPath := filepath.Join(dir, "alcorops-agent")
		if err := os.WriteFile(amdPath, []byte("ELF-AMD64"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(amdPath, linkPath); err != nil {
			t.Fatal(err)
		}

		svc := &Service{AgentBinaryPath: linkPath}
		if _, err := svc.resolveAgentBinaryForArch("arm64"); err == nil {
			t.Fatal("expected error when arm64 binary is missing, got nil")
		}
	})

	t.Run("directory path resolves arch-specific binaries", func(t *testing.T) {
		dir := t.TempDir()
		amdPath := filepath.Join(dir, "alcorops-agent-linux-amd64")
		armPath := filepath.Join(dir, "alcorops-agent-linux-arm64")
		if err := os.WriteFile(amdPath, []byte("ELF-AMD64"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(armPath, []byte("ELF-ARM64"), 0o755); err != nil {
			t.Fatal(err)
		}

		svc := &Service{AgentBinaryPath: dir}
		gotARM, err := svc.resolveAgentBinaryForArch("arm64")
		if err != nil || gotARM != armPath {
			t.Fatalf("dir arm64 resolve = (%q, %v), want (%q, nil)", gotARM, err, armPath)
		}
	})

	t.Run("legacy unsuffixed agent binary works as fallback", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		binPath := filepath.Join(dir, "alcorops-agent")
		if err := os.WriteFile(binPath, []byte("ELF-CUSTOM"), 0o755); err != nil {
			t.Fatal(err)
		}

		svc := &Service{AgentBinaryPath: binPath}
		if _, err := svc.resolveAgentBinaryPath(); err != nil {
			t.Fatalf("resolveAgentBinaryPath failed: %v", err)
		}
		got, err := svc.resolveAgentBinaryForArch("arm64")
		if err != nil || got != binPath {
			t.Fatalf("legacy fallback = (%q, %v), want (%q, nil)", got, err, binPath)
		}
	})
}

func TestValidateBootstrapRequestBenchRoot(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "bootbench.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	node, _, err := st.CreateNode(store.Node{
		ID:        "node-bench",
		SSHHost:   "10.0.0.10",
		BenchRoot: "/custom/bench",
	})
	if err != nil {
		t.Fatal(err)
	}

	fakeBin := filepath.Join(t.TempDir(), "alcorops-agent")
	if err := os.WriteFile(fakeBin, []byte("ELF"), 0o755); err != nil {
		t.Fatal(err)
	}
	svc := New(st, hub.New())
	svc.AgentBinaryPath = fakeBin

	req := protocol.BootstrapNodeRequest{
		AuthMethod:  "password",
		Password:    "pass123",
		ServerWSURL: "ws://127.0.0.1:8080/api/v1/agent/connect",
		RotateToken: true,
	}
	if err := svc.ValidateBootstrapRequest(node, &req); err != nil {
		t.Fatalf("expected valid bootstrap request, got: %v", err)
	}
	if req.BenchRoot != "/custom/bench" {
		t.Fatalf("expected BenchRoot defaulted from node to /custom/bench, got %q", req.BenchRoot)
	}

	badReq := req
	badReq.BenchRoot = "relative/bench"
	if err := svc.ValidateBootstrapRequest(node, &badReq); err == nil {
		t.Fatal("expected error for non-absolute bench_root")
	}

	unsafeReq := req
	unsafeReq.BenchRoot = "/bad path;rm -rf /"
	if err := svc.ValidateBootstrapRequest(node, &unsafeReq); err == nil {
		t.Fatal("expected error for unsafe bench_root")
	}
}

func TestVerifyBootstrapHeartbeat(t *testing.T) {
	req := protocol.BootstrapNodeRequest{
		AppsRoot:   "/opt/ai/apps",
		ModelsRoot: "/opt/ai/models",
		BenchRoot:  "/opt/ai/bench",
	}
	snap := protocol.HeartbeatPayload{
		AgentVersion: "1.2.3",
		AppsRoot:     "/opt/ai/apps/",
		ModelsRoot:   "/opt/ai/models",
		BenchRoot:    "/opt/ai/bench",
	}
	if err := verifyBootstrapHeartbeat(snap, req, "1.2.3"); err != nil {
		t.Fatalf("expected matching heartbeat to verify, got: %v", err)
	}
	if err := verifyBootstrapHeartbeat(snap, req, "dev"); err != nil {
		t.Fatalf("expected dev control plane to accept agent version, got: %v", err)
	}
	if err := verifyBootstrapHeartbeat(snap, req, "1.2.4"); err == nil {
		t.Fatal("expected version mismatch error")
	}

	badBench := snap
	badBench.BenchRoot = "/data/ai/bench"
	if err := verifyBootstrapHeartbeat(badBench, req, "1.2.3"); err == nil || !strings.Contains(err.Error(), "bench_root") {
		t.Fatalf("expected bench_root mismatch error, got: %v", err)
	}

	missingDirs := protocol.HeartbeatPayload{AgentVersion: "1.2.3"}
	if err := verifyBootstrapHeartbeat(missingDirs, req, "1.2.3"); err == nil {
		t.Fatal("expected error when heartbeat omits active directories")
	}
}
