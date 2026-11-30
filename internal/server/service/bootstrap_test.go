package service

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/alcorops/alcorops/internal/server/hub"
	"github.com/alcorops/alcorops/internal/server/store"
	"github.com/alcorops/alcorops/internal/shared/protocol"
)

const fixtureHostFingerprint = "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

func writeEphemeralSSHKey(t *testing.T) (string, ssh.PublicKey) {
	t.Helper()
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(privateKey, "test-only")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "test_ssh_key")
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	publicKey, err := ssh.NewPublicKey(privateKey.Public())
	if err != nil {
		t.Fatal(err)
	}
	return path, publicKey
}

func TestBootstrapSSHAuthLoadsOnlyProtectedKeyFile(t *testing.T) {
	keyFile, _ := writeEphemeralSSHKey(t)
	for name, path := range map[string]string{
		"unconfigured": "",
		"directory":    filepath.Dir(keyFile),
		"missing":      keyFile + ".missing",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := bootstrapSSHAuth("key", "", path, "ALCOROPS_SSH_KEY_FILE"); err == nil {
				t.Fatal("invalid key location was accepted")
			}
		})
	}
	if err := os.Chmod(keyFile, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := bootstrapSSHAuth("key", "", keyFile, "ALCOROPS_SSH_KEY_FILE"); err == nil {
		t.Fatal("a key readable by other users was accepted")
	}
	if err := os.Chmod(keyFile, 0o400); err != nil {
		t.Fatal(err)
	}
	if _, err := bootstrapSSHAuth("key", "", keyFile, "ALCOROPS_SSH_KEY_FILE"); err != nil {
		t.Fatalf("read-only managed key was rejected: %v", err)
	}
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
	svc.SSHKeyFile, _ = writeEphemeralSSHKey(t)

	// 1. Invalid auth_method
	err = svc.ValidateBootstrapRequest(node, &protocol.BootstrapNodeRequest{
		HostFingerprint: fixtureHostFingerprint,
		AuthMethod:      "kerberos",
		ServerWSURL:     "ws://127.0.0.1:8080/api/v1/agent/connect",
		RotateToken:     true,
	})
	if err == nil {
		t.Fatal("expected error for invalid auth_method")
	}

	// 2. Invalid WS URL
	err = svc.ValidateBootstrapRequest(node, &protocol.BootstrapNodeRequest{
		HostFingerprint: fixtureHostFingerprint,
		AuthMethod:      "password",
		Password:        "ephemeral-pass",
		ServerWSURL:     "http://127.0.0.1:8080/api/v1/agent/connect",
		RotateToken:     true,
	})
	if err == nil {
		t.Fatal("expected error for non-ws/wss server_ws_url")
	}

	// 4. Wrong agent_token without rotate_token
	err = svc.ValidateBootstrapRequest(node, &protocol.BootstrapNodeRequest{
		HostFingerprint: fixtureHostFingerprint,
		AuthMethod:      "password",
		Password:        "ephemeral-pass",
		ServerWSURL:     "ws://127.0.0.1:8080/api/v1/agent/connect",
		AgentToken:      "wrong-token",
	})
	if err == nil {
		t.Fatal("expected error for mismatched agent_token")
	}

	// Key authentication uses the preconfigured file instead of the request body.
	reqKey := protocol.BootstrapNodeRequest{
		HostFingerprint: fixtureHostFingerprint,
		AuthMethod:      "key",
		ServerWSURL:     "ws://127.0.0.1:8080/api/v1/agent/connect",
		RotateToken:     true,
	}
	if err := svc.ValidateBootstrapRequest(node, &reqKey); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.prepareBootstrapSSH(reqKey); err != nil {
		t.Fatalf("expected valid managed key bootstrap configuration, got: %v", err)
	}

	// 6. Valid password auth + matching existing token
	reqPass := protocol.BootstrapNodeRequest{
		HostFingerprint: fixtureHostFingerprint,
		AuthMethod:      "password",
		Password:        "super-secret-password-999",
		ServerWSURL:     "wss://127.0.0.1:8443/api/v1/agent/connect",
		AgentToken:      rawToken,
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
		for _, secret := range []string{"BEGIN OPENSSH", svc.SSHKeyFile, "super-secret-password-999", rawToken} {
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
		HostFingerprint: fixtureHostFingerprint,
		AuthMethod:      "password",
		Password:        "pass123",
		ServerWSURL:     "ws://127.0.0.1:8080/api/v1/agent/connect",
		RotateToken:     true,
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
		HostFingerprint: fixtureHostFingerprint,
		AppsRoot:        "/opt/ai/apps",
		ModelsRoot:      "/opt/ai/models",
		BenchRoot:       "/opt/ai/bench",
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
	if err := verifyBootstrapHeartbeat(snap, req, "dev"); err == nil {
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

func TestValidateBootstrapRequestJumpHostAndSecretHygiene(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "bootjump.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	node, _, err := st.CreateNode(store.Node{
		ID:       "scgpu",
		SSHHost:  "192.0.2.50",
		SSHPort:  22,
		SSHUser:  "root",
		JumpHost: "bastion.example.test",
		JumpPort: 2222,
		JumpUser: "jumpops",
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
	svc.JumpSSHKeyFile, _ = writeEphemeralSSHKey(t)

	// 1. Inherits jump host/port/user when JumpHost omitted and DisableJump is false
	reqInherit := protocol.BootstrapNodeRequest{
		JumpFingerprint: fixtureHostFingerprint,
		HostFingerprint: fixtureHostFingerprint,
		AuthMethod:      "password",
		Password:        "target-pass",
		ServerWSURL:     "ws://192.0.2.7:18080/api/v1/agent/connect",
		RotateToken:     true,
	}
	if err := svc.ValidateBootstrapRequest(node, &reqInherit); err != nil {
		t.Fatalf("expected inherited jump bootstrap valid, got: %v", err)
	}
	if reqInherit.JumpHost != "bastion.example.test" || reqInherit.JumpPort != 2222 || reqInherit.JumpUser != "jumpops" || reqInherit.JumpAuthMethod != "same" {
		t.Fatalf("unexpected inherited jump config: %+v", reqInherit)
	}

	// 2. DisableJump clears inherited jump host
	reqDirect := protocol.BootstrapNodeRequest{
		HostFingerprint: fixtureHostFingerprint,
		AuthMethod:      "password",
		Password:        "target-pass",
		DisableJump:     true,
		ServerWSURL:     "ws://192.0.2.7:18080/api/v1/agent/connect",
		RotateToken:     true,
	}
	if err := svc.ValidateBootstrapRequest(node, &reqDirect); err != nil {
		t.Fatalf("expected direct bootstrap with DisableJump valid, got: %v", err)
	}
	if reqDirect.JumpHost != "" {
		t.Fatalf("expected JumpHost cleared with DisableJump=true, got %q", reqDirect.JumpHost)
	}

	// 3. Separate jump credentials validated and never serialized in sanitizedBootstrapPayload
	reqJumpKey := protocol.BootstrapNodeRequest{
		JumpFingerprint: fixtureHostFingerprint,
		HostFingerprint: fixtureHostFingerprint,
		AuthMethod:      "password",
		Password:        "target-secret-pass",
		JumpHost:        "bastion.example.test",
		JumpPort:        22,
		JumpUser:        "root",
		JumpAuthMethod:  "key",
		JumpPassword:    "jump-extra-secret",
		ServerWSURL:     "ws://192.0.2.7:18080/api/v1/agent/connect",
		RotateToken:     true,
	}
	if err := svc.ValidateBootstrapRequest(node, &reqJumpKey); err != nil {
		t.Fatalf("expected independent jump key valid, got: %v", err)
	}
	if _, err := svc.prepareBootstrapSSH(reqJumpKey); err != nil {
		t.Fatalf("expected configured jump key, got: %v", err)
	}
	sanitizedBytes, _ := json.Marshal(sanitizeBootstrapPayload(reqJumpKey))
	sanitizedText := string(sanitizedBytes)
	for _, secret := range []string{"target-secret-pass", "BEGIN OPENSSH", svc.JumpSSHKeyFile, "jump-extra-secret"} {
		if strings.Contains(sanitizedText, secret) {
			t.Fatalf("sanitized payload leaked jump secret %q: %s", secret, sanitizedText)
		}
	}

	// 4. Reject invalid jump_auth_method
	badAuth := reqInherit
	badAuth.JumpAuthMethod = "kerberos"
	if err := svc.ValidateBootstrapRequest(node, &badAuth); err == nil {
		t.Fatal("expected error for invalid jump_auth_method")
	}
}

func startMockSSHServer(t *testing.T, cfg *ssh.ServerConfig, onExec func(cmd string) string, allowDirectTCPIP bool) (string, string) {
	t.Helper()
	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatal(err)
	}
	cfg.AddHostKey(hostSigner)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			nConn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(reqs)
				for newChan := range chans {
					switch newChan.ChannelType() {
					case "direct-tcpip":
						if !allowDirectTCPIP {
							_ = newChan.Reject(ssh.Prohibited, "direct-tcpip disabled")
							continue
						}
						var d struct {
							DestAddr string
							DestPort uint32
							OrigAddr string
							OrigPort uint32
						}
						if err := ssh.Unmarshal(newChan.ExtraData(), &d); err != nil {
							_ = newChan.Reject(ssh.ConnectionFailed, err.Error())
							continue
						}
						remoteConn, err := net.Dial("tcp", net.JoinHostPort(d.DestAddr, fmt.Sprintf("%d", d.DestPort)))
						if err != nil {
							_ = newChan.Reject(ssh.ConnectionFailed, err.Error())
							continue
						}
						ch, rqs, err := newChan.Accept()
						if err != nil {
							_ = remoteConn.Close()
							continue
						}
						go ssh.DiscardRequests(rqs)
						var wg sync.WaitGroup
						wg.Add(2)
						go func() {
							defer wg.Done()
							_, _ = io.Copy(remoteConn, ch)
							if tc, ok := remoteConn.(*net.TCPConn); ok {
								_ = tc.CloseWrite()
							}
						}()
						go func() {
							defer wg.Done()
							_, _ = io.Copy(ch, remoteConn)
							_ = ch.CloseWrite()
						}()
						go func() {
							wg.Wait()
							_ = ch.Close()
							_ = remoteConn.Close()
						}()
					case "session":
						ch, rqs, err := newChan.Accept()
						if err != nil {
							continue
						}
						go func(ch ssh.Channel, rqs <-chan *ssh.Request) {
							defer ch.Close()
							for req := range rqs {
								if req.Type == "exec" && len(req.Payload) >= 4 {
									ln := binary.BigEndian.Uint32(req.Payload[:4])
									cmd := string(req.Payload[4 : 4+ln])
									_ = req.Reply(true, nil)
									if onExec != nil {
										_, _ = io.WriteString(ch, onExec(cmd))
									}
									_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{Status: 0}))
									return
								}
								_ = req.Reply(false, nil)
							}
						}(ch, rqs)
					default:
						_ = newChan.Reject(ssh.UnknownChannelType, "unsupported channel")
					}
				}
			}(nConn)
		}
	}()
	return ln.Addr().String(), ssh.FingerprintSHA256(hostSigner.PublicKey())
}

func TestDialBootstrapSSHViaJumpHost(t *testing.T) {
	svc := New(nil, nil)
	targetKey, targetPub := writeEphemeralSSHKey(t)
	jumpKey, jumpPub := writeEphemeralSSHKey(t)
	svc.SSHKeyFile, svc.JumpSSHKeyFile = targetKey, jumpKey
	dial := func(ctx context.Context, req protocol.BootstrapNodeRequest) (*ssh.Client, func(), error) {
		config, err := svc.prepareBootstrapSSH(req)
		if err != nil {
			return nil, nil, err
		}
		return dialBootstrapSSH(ctx, req, config)
	}

	targetAddr, targetFingerprint := startMockSSHServer(t, &ssh.ServerConfig{
		PublicKeyCallback: func(c ssh.ConnMetadata, pub ssh.PublicKey) (*ssh.Permissions, error) {
			if c.User() == "root" && string(pub.Marshal()) == string(targetPub.Marshal()) {
				return &ssh.Permissions{}, nil
			}
			return nil, fmt.Errorf("unauthorized target key")
		},
	}, func(cmd string) string {
		return "via-jump:" + cmd
	}, false)

	jumpAddr, jumpFingerprint := startMockSSHServer(t, &ssh.ServerConfig{
		PublicKeyCallback: func(c ssh.ConnMetadata, pub ssh.PublicKey) (*ssh.Permissions, error) {
			if c.User() == "jumpops" && string(pub.Marshal()) == string(jumpPub.Marshal()) {
				return &ssh.Permissions{}, nil
			}
			return nil, fmt.Errorf("unauthorized jump key")
		},
	}, nil, true)

	tHost, tPortStr, _ := net.SplitHostPort(targetAddr)
	jHost, jPortStr, _ := net.SplitHostPort(jumpAddr)
	var tPort, jPort int
	_, _ = fmt.Sscanf(tPortStr, "%d", &tPort)
	_, _ = fmt.Sscanf(jPortStr, "%d", &jPort)

	req := protocol.BootstrapNodeRequest{
		HostFingerprint: targetFingerprint,
		JumpFingerprint: jumpFingerprint,
		SSHHost:         tHost,
		SSHPort:         tPort,
		SSHUser:         "root",
		AuthMethod:      "key",
		JumpHost:        jHost,
		JumpPort:        jPort,
		JumpUser:        "jumpops",
		JumpAuthMethod:  "key",
	}
	cli, closeFn, err := dial(t.Context(), req)
	if err != nil {
		t.Fatalf("dialBootstrapSSH via jump host failed: %v", err)
	}
	defer closeFn()

	out, err := runSSHCommand(t.Context(), cli, "uname -m")
	if err != nil {
		t.Fatalf("runSSHCommand through jump host failed: %v", err)
	}
	if out != "via-jump:uname -m" {
		t.Fatalf("unexpected proxied command output: %q", out)
	}

	bad := req
	bad.JumpFingerprint = targetFingerprint
	if _, _, err := dial(t.Context(), bad); err == nil || !strings.Contains(err.Error(), "fingerprint mismatch") {
		t.Fatalf("first hop should reject the wrong fingerprint: %v", err)
	}
	bad = req
	bad.HostFingerprint = jumpFingerprint
	if _, _, err := dial(t.Context(), bad); err == nil || !strings.Contains(err.Error(), "fingerprint mismatch") {
		t.Fatalf("second hop should reject the wrong fingerprint: %v", err)
	}

	silent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	go func() {
		conn, err := silent.Accept()
		if err == nil {
			defer conn.Close()
			_, _ = io.Copy(io.Discard, conn)
		}
	}()
	req.SSHPort = silent.Addr().(*net.TCPAddr).Port
	ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
	defer cancel()
	if _, _, err := dial(ctx, req); err == nil || !strings.Contains(err.Error(), "handshake target") || ctx.Err() == nil {
		t.Fatalf("second-hop SSH handshake should terminate with the task context: %v", err)
	}

}

func TestUninstallAgentOverSSHAllowsNodeDeletion(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "uninstall.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	commands := make(chan string, 1)
	addr, fingerprint := startMockSSHServer(t, &ssh.ServerConfig{
		PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) {
			return nil, nil
		},
	}, func(cmd string) string {
		commands <- cmd
		return ""
	}, false)
	host, _, _ := net.SplitHostPort(addr)
	var port int
	_, _ = fmt.Sscanf(addr, "127.0.0.1:%d", &port)
	node, _, err := st.CreateNode(store.Node{ID: "test-node", SSHHost: host, SSHPort: port})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteNode(node.ID); err == nil {
		t.Fatal("node must not be deleted before verified uninstall")
	}
	svc := New(st, hub.New())
	task, err := svc.StartBootstrapNode(t.Context(), node.ID, protocol.BootstrapNodeRequest{
		Operation: "uninstall", AuthMethod: "password", Password: "fixture", HostFingerprint: fingerprint,
	}, &store.User{ID: "test-operator"}, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case cmd := <-commands:
		for _, part := range []string{"systemctl stop", "systemctl disable", "/etc/alcorops-agent/agent.env", "/usr/local/bin/alcorops-agent"} {
			if !strings.Contains(cmd, part) {
				t.Fatalf("uninstall did not include %s", part)
			}
		}
		if strings.Contains(cmd, "docker") || strings.Contains(cmd, "/data/ai") {
			t.Fatal("uninstall touches model workloads")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("uninstall did not run on the SSH target")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		current, err := st.GetTask(task.ID)
		if err != nil {
			t.Fatal(err)
		}
		switch current.Status {
		case "failed":
			t.Fatal(current.ErrorMsg)
		case "succeeded":
			if err := st.DeleteNode(node.ID); err != nil {
				t.Fatal(err)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("uninstall did not complete")
}

func TestUninstallPreservesWorkloadsAndVerifiesNode(t *testing.T) {
	dir := t.TempDir()
	unit := filepath.Join(dir, "alcorops-agent.service")
	exe := filepath.Join(dir, "alcorops-agent")
	envFile := filepath.Join(dir, "agent.env")
	workload := filepath.Join(dir, "managed-app.yml")
	systemctl := filepath.Join(dir, "systemctl")
	for file, data := range map[string]string{
		unit: "unit", exe: "bin", exe + ".bak": "backup",
		envFile: "ALCOROPS_NODE_ID=wrong-node\n", envFile + ".bak": "backup config",
		workload: "keep", systemctl: "#!/bin/sh\n[ \"$1\" != is-active ]\n",
	} {
		if err := os.WriteFile(file, []byte(data), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	uninstall := func() ([]byte, error) {
		return exec.Command("bash", "-c", uninstallAgentScript, "test-uninstall", unit, exe, envFile, "test-node").CombinedOutput()
	}
	if out, err := uninstall(); err == nil || !strings.Contains(string(out), "different node") {
		t.Fatalf("uninstall accepted a different node: %v (%s)", err, out)
	}
	if _, err := os.Stat(exe); err != nil {
		t.Fatalf("uninstall changed the other node: %v", err)
	}
	if err := os.WriteFile(envFile, []byte("ALCOROPS_NODE_ID=\"test-node\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if out, err := uninstall(); err != nil {
			t.Fatalf("uninstall failed: %v (%s)", err, out)
		}
	}
	for _, file := range []string{unit, exe, exe + ".bak", envFile, envFile + ".bak"} {
		if _, err := os.Stat(file); !os.IsNotExist(err) {
			t.Fatalf("uninstall left %s: %v", filepath.Base(file), err)
		}
	}
	if data, err := os.ReadFile(workload); err != nil || string(data) != "keep" {
		t.Fatalf("uninstall changed managed workloads: %q (%v)", data, err)
	}
}
