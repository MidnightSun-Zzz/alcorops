package service

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"errors"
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

func TestLoadSSHSignerRequiresProtectedKeyFile(t *testing.T) {
	keyFile, _ := writeEphemeralSSHKey(t)
	for name, path := range map[string]string{
		"directory": filepath.Dir(keyFile),
		"missing":   keyFile + ".missing",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := loadSSHSigner(path, "ALCOROPS_SSH_KEY_FILE"); err == nil {
				t.Fatal("invalid key location was accepted")
			}
		})
	}
	if err := os.Chmod(keyFile, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadSSHSigner(keyFile, "ALCOROPS_SSH_KEY_FILE"); err == nil {
		t.Fatal("a key readable by other users was accepted")
	}
	if err := os.Chmod(keyFile, 0o400); err != nil {
		t.Fatal(err)
	}
	if _, err := loadSSHSigner(keyFile, "ALCOROPS_SSH_KEY_FILE"); err != nil {
		t.Fatalf("read-only managed key was rejected: %v", err)
	}
}

func TestInitCredentialsGeneratesStableKeys(t *testing.T) {
	dir := t.TempDir()
	svc := New(nil, nil)
	if err := svc.InitCredentials(dir, ""); err != nil {
		t.Fatal(err)
	}
	pub := svc.ControlPublicKey()
	if !strings.HasPrefix(pub, "ssh-ed25519 ") {
		t.Fatalf("unexpected control public key: %q", pub)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "ssh", "id_ed25519.pub")); err != nil || strings.TrimSpace(string(data)) != pub {
		t.Fatalf("public key file = %q (%v), want %q", data, err, pub)
	}
	enc, err := svc.encryptSecret("p@ss word")
	if err != nil || enc == "" || strings.Contains(enc, "p@ss") {
		t.Fatalf("encryptSecret = %q, %v", enc, err)
	}

	reloaded := New(nil, nil)
	if err := reloaded.InitCredentials(dir, ""); err != nil {
		t.Fatal(err)
	}
	if reloaded.ControlPublicKey() != pub {
		t.Fatal("control key changed after restart")
	}
	if plain, err := reloaded.decryptSecret(enc); err != nil || plain != "p@ss word" {
		t.Fatalf("decryptSecret = %q, %v", plain, err)
	}

	other := New(nil, nil)
	if err := other.InitCredentials(t.TempDir(), "another-secret"); err != nil {
		t.Fatal(err)
	}
	if _, err := other.decryptSecret(enc); err == nil {
		t.Fatal("password decrypted with a different secret key")
	}
}

func mockAddr(t *testing.T, addr string) (string, int) {
	t.Helper()
	host, portText, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	var port int
	_, _ = fmt.Sscanf(portText, "%d", &port)
	return host, port
}

func TestCheckNodeConnection(t *testing.T) {
	svc := New(nil, nil)
	if err := svc.InitCredentials(t.TempDir(), ""); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var commands []string
	addr, fingerprint := startMockSSHServer(t, &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
			if string(pw) == "right" {
				return &ssh.Permissions{}, nil
			}
			return nil, fmt.Errorf("denied")
		},
	}, func(cmd string) string {
		mu.Lock()
		commands = append(commands, cmd)
		mu.Unlock()
		return ""
	}, false)
	host, port := mockAddr(t, addr)

	result, err := svc.CheckNodeConnection(t.Context(), NodeConnection{Host: host, Port: port, User: "ops", Password: "right"})
	if err != nil {
		t.Fatalf("password login failed: %v", err)
	}
	if result.HostKey != fingerprint {
		t.Fatalf("captured host key %q, want %q", result.HostKey, fingerprint)
	}
	mu.Lock()
	if len(commands) != 1 || !strings.HasPrefix(commands[0], "sudo -S ") {
		t.Fatalf("non-root user was not checked with sudo: %q", commands)
	}
	mu.Unlock()

	var connErr *ConnectionError
	_, err = svc.CheckNodeConnection(t.Context(), NodeConnection{Host: host, Port: port, User: "root", Password: "wrong"})
	if !errors.As(err, &connErr) || !strings.Contains(err.Error(), "登录失败") {
		t.Fatalf("wrong password: %v", err)
	}
	_, err = svc.CheckNodeConnection(t.Context(), NodeConnection{Host: host, Port: port, User: "root", Password: "right", HostKey: "SHA256:other"})
	if !errors.As(err, &connErr) || !strings.Contains(err.Error(), "身份已变化") {
		t.Fatalf("changed host key: %v", err)
	}
}

func TestDialNodeViaJumpHost(t *testing.T) {
	svc := New(nil, nil)
	targetKey, targetPub := writeEphemeralSSHKey(t)
	jumpKey, jumpPub := writeEphemeralSSHKey(t)
	svc.SSHKeyFile, svc.JumpSSHKeyFile = targetKey, jumpKey
	if err := svc.InitCredentials(t.TempDir(), ""); err != nil {
		t.Fatal(err)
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
	tHost, tPort := mockAddr(t, targetAddr)
	jHost, jPort := mockAddr(t, jumpAddr)
	conn := NodeConnection{Host: tHost, Port: tPort, User: "root", JumpHost: jHost, JumpPort: jPort, JumpUser: "jumpops"}

	cli, closeFn, result, err := svc.dialNode(t.Context(), conn)
	if err != nil {
		t.Fatalf("dial via jump host failed: %v", err)
	}
	if result.HostKey != targetFingerprint || result.JumpHostKey != jumpFingerprint {
		t.Fatalf("captured keys %+v", result)
	}
	out, err := runSSHCommand(t.Context(), cli, "uname -m")
	closeFn()
	if err != nil || out != "via-jump:uname -m" {
		t.Fatalf("proxied command = %q, %v", out, err)
	}

	stored := conn
	stored.HostKey, stored.JumpHostKey = targetFingerprint, jumpFingerprint
	if _, closeFn, _, err := svc.dialNode(t.Context(), stored); err != nil {
		t.Fatalf("dial with saved keys failed: %v", err)
	} else {
		closeFn()
	}
	bad := stored
	bad.JumpHostKey = targetFingerprint
	if _, _, _, err := svc.dialNode(t.Context(), bad); err == nil || !strings.Contains(err.Error(), "跳板机") {
		t.Fatalf("first hop should reject a changed key: %v", err)
	}
	bad = stored
	bad.HostKey = jumpFingerprint
	if _, _, _, err := svc.dialNode(t.Context(), bad); err == nil || !strings.Contains(err.Error(), "目标机") {
		t.Fatalf("second hop should reject a changed key: %v", err)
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
	stuck := conn
	stuck.Port = silent.Addr().(*net.TCPAddr).Port
	ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
	defer cancel()
	if _, _, _, err := svc.dialNode(ctx, stuck); err == nil || ctx.Err() == nil {
		t.Fatalf("second-hop handshake should stop with the task context: %v", err)
	}
}

func TestValidateBootstrapRequestUsesSavedConnection(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "bootstrap.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fakeBin := filepath.Join(t.TempDir(), "alcorops-agent")
	if err := os.WriteFile(fakeBin, []byte("ELF"), 0o755); err != nil {
		t.Fatal(err)
	}
	svc := New(st, hub.New())
	svc.AgentBinaryPath = fakeBin
	if err := svc.InitCredentials(t.TempDir(), ""); err != nil {
		t.Fatal(err)
	}
	pwEnc, _ := svc.encryptSecret("target-secret")
	jumpEnc, _ := svc.encryptSecret("jump-secret")

	unverified, _, err := st.CreateNode(store.Node{ID: "new", SSHHost: "192.0.2.10", SSHPort: 22, SSHUser: "root"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ValidateBootstrapRequest(unverified, protocol.BootstrapNodeRequest{Operation: "install"}); err == nil {
		t.Fatal("install accepted a node that never connected")
	}

	node, _, err := st.CreateNode(store.Node{
		ID: "gpu", SSHHost: "192.0.2.50", SSHPort: 22, SSHUser: "ops",
		JumpHost: "bastion.example.test", JumpPort: 2222, JumpUser: "jumpops",
		AppsRoot: "/opt/ai/apps", ModelsRoot: "/opt/ai/models",
		HostKey: "SHA256:target", JumpHostKey: "SHA256:jump",
		SSHPasswordEnc: pwEnc, JumpPasswordEnc: jumpEnc,
	})
	if err != nil {
		t.Fatal(err)
	}
	ws := "ws://192.0.2.7:18080/api/v1/agent/connect"
	plan, err := svc.ValidateBootstrapRequest(node, protocol.BootstrapNodeRequest{Operation: "install", ServerWSURL: ws})
	if err != nil {
		t.Fatalf("install plan: %v", err)
	}
	if plan.Conn.Password != "target-secret" || plan.Conn.JumpPassword != "jump-secret" ||
		plan.Conn.HostKey != "SHA256:target" || plan.Conn.JumpHostKey != "SHA256:jump" || plan.Conn.JumpPort != 2222 {
		t.Fatalf("plan did not use the saved connection: %+v", plan.Conn)
	}
	if plan.Roots.BenchRoot != "/data/ai/bench" || plan.Roots.AppsRoot != "/opt/ai/apps" {
		t.Fatalf("unexpected roots: %+v", plan.Roots)
	}
	payload, _ := json.Marshal(plan.sanitized())
	for _, secret := range []string{"target-secret", "jump-secret"} {
		if strings.Contains(string(payload), secret) {
			t.Fatalf("task payload leaked %q: %s", secret, payload)
		}
	}
	if _, err := svc.ValidateBootstrapRequest(node, protocol.BootstrapNodeRequest{Operation: "install", ServerWSURL: "http://x"}); err == nil {
		t.Fatal("non-websocket control plane URL accepted")
	}
	if _, err := svc.ValidateBootstrapRequest(node, protocol.BootstrapNodeRequest{Operation: "upgrade", ServerWSURL: ws}); err == nil {
		t.Fatal("unknown operation accepted")
	}
	if _, err := svc.ValidateBootstrapRequest(node, protocol.BootstrapNodeRequest{Operation: "uninstall"}); err != nil {
		t.Fatalf("uninstall plan: %v", err)
	}
	if err := st.SetAgentUninstalled(node.ID, false); err != nil {
		t.Fatal(err)
	}
	installed, _ := st.GetNode(node.ID)
	if _, err := svc.ValidateBootstrapRequest(installed, protocol.BootstrapNodeRequest{Operation: "install", ServerWSURL: ws}); !IsAgentInstalledError(err) {
		t.Fatalf("install over an existing agent: %v", err)
	}
}

func TestVerifyBootstrapHeartbeat(t *testing.T) {
	roots := agentRoots{AppsRoot: "/opt/ai/apps", ModelsRoot: "/opt/ai/models", BenchRoot: "/opt/ai/bench"}
	snap := protocol.HeartbeatPayload{
		AgentVersion: "1.2.3",
		AppsRoot:     "/opt/ai/apps/",
		ModelsRoot:   "/opt/ai/models",
		BenchRoot:    "/opt/ai/bench",
	}
	if err := verifyBootstrapHeartbeat(snap, roots, "1.2.3"); err != nil {
		t.Fatalf("expected matching heartbeat to verify, got: %v", err)
	}
	if err := verifyBootstrapHeartbeat(snap, roots, "1.2.4"); err == nil {
		t.Fatal("expected version mismatch error")
	}
	badBench := snap
	badBench.BenchRoot = "/data/ai/bench"
	if err := verifyBootstrapHeartbeat(badBench, roots, "1.2.3"); err == nil || !strings.Contains(err.Error(), "bench_root") {
		t.Fatalf("expected bench_root mismatch error, got: %v", err)
	}
	if err := verifyBootstrapHeartbeat(protocol.HeartbeatPayload{AgentVersion: "1.2.3"}, roots, "1.2.3"); err == nil {
		t.Fatal("expected error when heartbeat omits active directories")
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
		PasswordCallback: func(_ ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
			if string(pw) == "fixture" {
				return &ssh.Permissions{}, nil
			}
			return nil, fmt.Errorf("denied")
		},
	}, func(cmd string) string {
		commands <- cmd
		return ""
	}, false)
	host, port := mockAddr(t, addr)
	svc := New(st, hub.New())
	if err := svc.InitCredentials(t.TempDir(), ""); err != nil {
		t.Fatal(err)
	}
	pwEnc, _ := svc.encryptSecret("fixture")
	node, _, err := st.CreateNode(store.Node{ID: "test-node", SSHHost: host, SSHPort: port, SSHUser: "root", HostKey: fingerprint, SSHPasswordEnc: pwEnc})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetAgentUninstalled(node.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteNode(node.ID); err == nil {
		t.Fatal("node must not be deleted before verified uninstall")
	}
	task, err := svc.StartBootstrapNode(t.Context(), node.ID, protocol.BootstrapNodeRequest{Operation: "uninstall"}, &store.User{ID: "test-operator"}, "127.0.0.1")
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

func TestFormatVerifiedHeartbeatDetailVersionPrefix(t *testing.T) {
	for in, want := range map[string]string{"0.1.0": "v0.1.0", "v0.1.0": "v0.1.0", "V0.1.0.261130B": "V0.1.0.261130B"} {
		got := formatVerifiedHeartbeatDetail(protocol.HeartbeatPayload{AgentVersion: in})
		if !strings.HasPrefix(got, want) || strings.HasPrefix(got, "v"+want) {
			t.Errorf("version %q: got %q, want prefix %q", in, got, want)
		}
	}
}
