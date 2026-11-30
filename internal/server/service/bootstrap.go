package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	serverassets "github.com/alcorops/alcorops/internal/server"
	"github.com/alcorops/alcorops/internal/server/store"
	"github.com/alcorops/alcorops/internal/shared/protocol"
	"github.com/alcorops/alcorops/internal/shared/version"
)

var (
	sshHostPattern = regexp.MustCompile(`^[a-zA-Z0-9._:-]+$`)
	sshUserPattern = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)
)

type sanitizedBootstrapPayload struct {
	SSHHost     string `json:"ssh_host"`
	SSHPort     int    `json:"ssh_port"`
	SSHUser     string `json:"ssh_user"`
	AuthMethod  string `json:"auth_method"`
	ServerWSURL string `json:"server_ws_url"`
	RotateToken bool   `json:"rotate_token"`
	AppsRoot    string `json:"apps_root"`
	ModelsRoot  string `json:"models_root"`
	BenchRoot   string `json:"bench_root"`
	UseSudo     bool   `json:"use_sudo"`
}

func sanitizeBootstrapPayload(req protocol.BootstrapNodeRequest) sanitizedBootstrapPayload {
	return sanitizedBootstrapPayload{
		SSHHost:     req.SSHHost,
		SSHPort:     req.SSHPort,
		SSHUser:     req.SSHUser,
		AuthMethod:  req.AuthMethod,
		ServerWSURL: req.ServerWSURL,
		RotateToken: req.RotateToken,
		AppsRoot:    req.AppsRoot,
		ModelsRoot:  req.ModelsRoot,
		BenchRoot:   req.BenchRoot,
		UseSudo:     req.UseSudo,
	}
}

func validateSafeAbsPath(p, label string) error {
	if !strings.HasPrefix(p, "/") {
		return fmt.Errorf("%s must be an absolute path", label)
	}
	if strings.ContainsAny(p, " \t\r\n\"'`$;|&<>()\\") {
		return fmt.Errorf("%s contains unsafe characters", label)
	}
	return nil
}

func parseSSHSigner(privateKey, passphrase string) (ssh.Signer, error) {
	keyBytes := []byte(strings.TrimSpace(privateKey) + "\n")
	if passphrase != "" {
		return ssh.ParsePrivateKeyWithPassphrase(keyBytes, []byte(passphrase))
	}
	return ssh.ParsePrivateKey(keyBytes)
}

func normalizeLinuxArch(raw string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch v {
	case "x86_64", "amd64":
		return "amd64", nil
	case "aarch64", "arm64":
		return "arm64", nil
	default:
		if v == "" {
			return "", fmt.Errorf("empty remote host architecture from uname -m")
		}
		return "", fmt.Errorf("unsupported remote host architecture %q (supported: x86_64/amd64, aarch64/arm64)", strings.TrimSpace(raw))
	}
}

func binaryMatchesArch(candidate, arch string) bool {
	checkName := func(p string) (matched bool, explicit bool) {
		base := strings.ToLower(filepath.Base(p))
		switch {
		case strings.HasSuffix(base, "-amd64") || strings.Contains(base, "-amd64."):
			return arch == "amd64", true
		case strings.HasSuffix(base, "-arm64") || strings.Contains(base, "-arm64."):
			return arch == "arm64", true
		default:
			return true, false
		}
	}

	if ok, explicit := checkName(candidate); explicit {
		return ok
	}
	if resolved, err := filepath.EvalSymlinks(candidate); err == nil {
		if ok, explicit := checkName(resolved); explicit {
			return ok
		}
	}
	return true
}

func isRegularNonEmptyFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir() && info.Size() > 0
}

func appendUniqueCandidate(dst []string, p string) []string {
	if p == "" {
		return dst
	}
	for _, existing := range dst {
		if existing == p {
			return dst
		}
	}
	return append(dst, p)
}

func (s *Service) resolveAgentBinaryForArch(arch string) (string, error) {
	normArch, err := normalizeLinuxArch(arch)
	if err != nil {
		return "", err
	}

	var archCandidates []string
	var fallbackCandidates []string

	configured := strings.TrimSpace(s.AgentBinaryPath)
	if configured != "" {
		if info, statErr := os.Stat(configured); statErr == nil && info.IsDir() {
			archCandidates = appendUniqueCandidate(archCandidates, filepath.Join(configured, "alcorops-agent-linux-"+normArch))
			archCandidates = appendUniqueCandidate(archCandidates, filepath.Join(configured, "alcorops-agent-"+normArch))
			fallbackCandidates = appendUniqueCandidate(fallbackCandidates, filepath.Join(configured, "alcorops-agent"))
		} else {
			dir := filepath.Dir(configured)
			prefix := configured
			for _, suffix := range []string{"-linux-amd64", "-linux-arm64", "-amd64", "-arm64"} {
				if strings.HasSuffix(prefix, suffix) {
					prefix = strings.TrimSuffix(prefix, suffix)
					break
				}
			}
			archCandidates = appendUniqueCandidate(archCandidates, prefix+"-linux-"+normArch)
			archCandidates = appendUniqueCandidate(archCandidates, prefix+"-"+normArch)
			archCandidates = appendUniqueCandidate(archCandidates, filepath.Join(dir, "alcorops-agent-linux-"+normArch))
			archCandidates = appendUniqueCandidate(archCandidates, filepath.Join(dir, "alcorops-agent-"+normArch))
			fallbackCandidates = appendUniqueCandidate(fallbackCandidates, configured)
		}
	}

	for _, baseDir := range []string{"/usr/local/share/alcorops", "./dist"} {
		archCandidates = appendUniqueCandidate(archCandidates, filepath.Join(baseDir, "alcorops-agent-linux-"+normArch))
		archCandidates = appendUniqueCandidate(archCandidates, filepath.Join(baseDir, "alcorops-agent-"+normArch))
		fallbackCandidates = appendUniqueCandidate(fallbackCandidates, filepath.Join(baseDir, "alcorops-agent"))
	}

	for _, p := range archCandidates {
		if isRegularNonEmptyFile(p) {
			return p, nil
		}
	}
	for _, p := range fallbackCandidates {
		if isRegularNonEmptyFile(p) && binaryMatchesArch(p, normArch) {
			return p, nil
		}
	}

	return "", fmt.Errorf("offline alcorops-agent binary for linux/%s not found on control plane (checked ALCOROPS_AGENT_BINARY)", normArch)
}

func (s *Service) resolveAgentBinaryPath() (string, error) {
	for _, arch := range []string{"amd64", "arm64"} {
		if p, err := s.resolveAgentBinaryForArch(arch); err == nil {
			return p, nil
		}
	}
	candidates := make([]string, 0, 3)
	if strings.TrimSpace(s.AgentBinaryPath) != "" {
		candidates = append(candidates, s.AgentBinaryPath)
	}
	candidates = append(candidates, "/usr/local/share/alcorops/alcorops-agent", "./dist/alcorops-agent")
	for _, p := range candidates {
		if isRegularNonEmptyFile(p) {
			return p, nil
		}
	}
	return "", fmt.Errorf("offline alcorops-agent binary not found on control plane (checked ALCOROPS_AGENT_BINARY)")
}

// ValidateBootstrapRequest normalizes defaults and checks all SSH/SFTP bootstrap parameters before launching async work.
func (s *Service) ValidateBootstrapRequest(node *store.Node, req *protocol.BootstrapNodeRequest) error {
	if node == nil {
		return fmt.Errorf("node not found")
	}
	if strings.TrimSpace(req.SSHHost) == "" {
		req.SSHHost = node.SSHHost
	}
	req.SSHHost = strings.TrimSpace(req.SSHHost)
	if req.SSHHost == "" || !sshHostPattern.MatchString(req.SSHHost) {
		return fmt.Errorf("invalid ssh_host %q", req.SSHHost)
	}

	if req.SSHPort == 0 {
		req.SSHPort = node.SSHPort
	}
	if req.SSHPort <= 0 || req.SSHPort > 65535 {
		return fmt.Errorf("ssh_port must be between 1 and 65535")
	}

	if strings.TrimSpace(req.SSHUser) == "" {
		req.SSHUser = node.SSHUser
	}
	req.SSHUser = strings.TrimSpace(req.SSHUser)
	if req.SSHUser == "" || !sshUserPattern.MatchString(req.SSHUser) {
		return fmt.Errorf("invalid ssh_user %q", req.SSHUser)
	}

	if strings.TrimSpace(req.AppsRoot) == "" {
		req.AppsRoot = node.AppsRoot
	}
	if err := validateSafeAbsPath(req.AppsRoot, "apps_root"); err != nil {
		return err
	}

	if strings.TrimSpace(req.ModelsRoot) == "" {
		req.ModelsRoot = node.ModelsRoot
	}
	if err := validateSafeAbsPath(req.ModelsRoot, "models_root"); err != nil {
		return err
	}

	if strings.TrimSpace(req.BenchRoot) == "" {
		req.BenchRoot = node.BenchRoot
	}
	if strings.TrimSpace(req.BenchRoot) == "" {
		req.BenchRoot = "/data/ai/bench"
	}
	if err := validateSafeAbsPath(req.BenchRoot, "bench_root"); err != nil {
		return err
	}

	req.ServerWSURL = strings.TrimSpace(req.ServerWSURL)
	if req.ServerWSURL == "" || strings.ContainsAny(req.ServerWSURL, " \t\r\n") {
		return fmt.Errorf("server_ws_url is required and must not contain whitespace")
	}
	parsedWS, err := url.Parse(req.ServerWSURL)
	if err != nil || (parsedWS.Scheme != "ws" && parsedWS.Scheme != "wss") || parsedWS.Host == "" {
		return fmt.Errorf("server_ws_url must be a valid ws:// or wss:// URL")
	}

	req.AuthMethod = strings.ToLower(strings.TrimSpace(req.AuthMethod))
	switch req.AuthMethod {
	case "key":
		if strings.TrimSpace(req.PrivateKey) == "" {
			return fmt.Errorf("private_key is required when auth_method=key")
		}
		if _, err := parseSSHSigner(req.PrivateKey, req.Passphrase); err != nil {
			return fmt.Errorf("invalid SSH private_key: %w", err)
		}
	case "password":
		if req.Password == "" {
			return fmt.Errorf("password is required when auth_method=password")
		}
	default:
		return fmt.Errorf("auth_method must be 'key' or 'password'")
	}

	if strings.TrimSpace(req.AgentToken) != "" {
		if _, ok := s.Store.VerifyNodeToken(node.ID, strings.TrimSpace(req.AgentToken)); !ok {
			return fmt.Errorf("agent_token does not match registered node token; enable rotate_token to issue a new token")
		}
	} else if !req.RotateToken {
		return fmt.Errorf("agent_token or rotate_token=true is required")
	}

	if _, err := s.resolveAgentBinaryPath(); err != nil {
		return err
	}
	return nil
}

func initialBootstrapSteps() []protocol.BootstrapStep {
	return []protocol.BootstrapStep{
		{Name: "ssh_connect", Label: "建立 SSH/SFTP 连接", Status: "pending"},
		{Name: "upload_binary", Label: "推送 alcorops-agent 二进制", Status: "pending"},
		{Name: "write_config", Label: "写入 agent.env 与 systemd 单元", Status: "pending"},
		{Name: "enable_service", Label: "安装并启动 systemd 服务", Status: "pending"},
		{Name: "verify_online", Label: "验证节点隧道上线与新心跳", Status: "pending"},
	}
}

func encodeBootstrapProgress(steps []protocol.BootstrapStep, msg string, rotated bool) string {
	b, _ := json.Marshal(map[string]any{
		"steps":         steps,
		"message":       msg,
		"token_rotated": rotated,
	})
	return string(b)
}

func (s *Service) StartBootstrapNode(
	_ context.Context,
	nodeID string,
	req protocol.BootstrapNodeRequest,
	operator *store.User,
	ipAddr string,
) (*store.Task, error) {
	node, err := s.Store.GetNode(nodeID)
	if err != nil {
		return nil, fmt.Errorf("node %q not found", nodeID)
	}
	if err := s.ValidateBootstrapRequest(node, &req); err != nil {
		return nil, err
	}

	sanitizedBytes, _ := json.Marshal(sanitizeBootstrapPayload(req))
	steps := initialBootstrapSteps()

	task, err := s.Store.CreateTask(store.Task{
		NodeID:      nodeID,
		AppID:       "alcorops-agent",
		InstanceID:  "systemd",
		Action:      "bootstrap",
		Status:      "running",
		PayloadJSON: string(sanitizedBytes),
		ResultJSON:  encodeBootstrapProgress(steps, "已启动离线装机任务", false),
		OperatorID:  operator.ID,
	})
	if err != nil {
		return nil, err
	}

	_ = s.Store.WriteAuditLog(store.AuditLog{
		OperatorID:   operator.ID,
		OperatorName: operator.Username,
		Action:       "node.bootstrap",
		TargetType:   "node",
		TargetID:     nodeID,
		DetailJSON:   string(sanitizedBytes),
		IPAddr:       ipAddr,
	})

	// Capture credentials in memory only for the async goroutine; never persist or log them.
	go func(taskID string, nID string, cfg protocol.BootstrapNodeRequest) {
		bgCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		s.executeBootstrap(bgCtx, taskID, nID, cfg, steps)
	}(task.ID, nodeID, req)

	return task, nil
}

func (s *Service) executeBootstrap(
	ctx context.Context,
	taskID, nodeID string,
	req protocol.BootstrapNodeRequest,
	steps []protocol.BootstrapStep,
) {
	rotated := false
	setStep := func(idx int, status, detail, msg string) {
		steps[idx].Status = status
		steps[idx].Detail = detail
		_ = s.Store.UpdateTaskProgress(taskID, encodeBootstrapProgress(steps, msg, rotated))
	}
	failAt := func(idx int, err error) {
		setStep(idx, "failed", err.Error(), err.Error())
		_ = s.Store.FinishTask(taskID, "failed", encodeBootstrapProgress(steps, err.Error(), rotated), err.Error())
	}

	// Step 1: SSH + SFTP connect
	setStep(0, "running", fmt.Sprintf("%s@%s:%d", req.SSHUser, req.SSHHost, req.SSHPort), "正在建立 SSH/SFTP 连接…")
	var authMethods []ssh.AuthMethod
	if req.AuthMethod == "key" {
		signer, err := parseSSHSigner(req.PrivateKey, req.Passphrase)
		if err != nil {
			failAt(0, err)
			return
		}
		authMethods = append(authMethods, ssh.PublicKeys(signer))
	} else {
		authMethods = append(authMethods, ssh.Password(req.Password))
	}

	sshCfg := &ssh.ClientConfig{
		User: req.SSHUser,
		Auth: authMethods,
		// Offline intranet fleet provisioning targets newly provisioned hosts prior to known_hosts setup.
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         15 * time.Second,
	}
	addr := net.JoinHostPort(req.SSHHost, fmt.Sprintf("%d", req.SSHPort))
	sshCli, err := ssh.Dial("tcp", addr, sshCfg)
	if err != nil {
		failAt(0, fmt.Errorf("ssh dial %s: %w", addr, err))
		return
	}
	defer sshCli.Close()

	sftpCli, err := sftp.NewClient(sshCli)
	if err != nil {
		failAt(0, fmt.Errorf("open sftp session: %w", err))
		return
	}
	defer sftpCli.Close()

	archOut, err := runSSHCommand(ctx, sshCli, "uname -m")
	if err != nil {
		failAt(0, fmt.Errorf("detect remote architecture (uname -m): %w (%s)", err, strings.TrimSpace(archOut)))
		return
	}
	targetArch, err := normalizeLinuxArch(archOut)
	if err != nil {
		failAt(0, err)
		return
	}
	setStep(0, "done", fmt.Sprintf("%s (linux/%s)", addr, targetArch), fmt.Sprintf("SSH/SFTP 连接已建立，目标架构 linux/%s", targetArch))

	randBuf := make([]byte, 6)
	_, _ = rand.Read(randBuf)
	suffix := hex.EncodeToString(randBuf)
	tmpBin := path.Join("/tmp", "alcorops-agent.bin."+suffix)
	tmpEnv := path.Join("/tmp", "alcorops-agent.env."+suffix)
	tmpUnit := path.Join("/tmp", "alcorops-agent.service."+suffix)
	tmpScript := path.Join("/tmp", "alcorops-bootstrap."+suffix+".sh")

	defer func() {
		_ = sftpCli.Remove(tmpBin)
		_ = sftpCli.Remove(tmpEnv)
		_ = sftpCli.Remove(tmpUnit)
		_ = sftpCli.Remove(tmpScript)
	}()

	// Step 2: Upload alcorops-agent binary matching remote architecture
	localBinPath, err := s.resolveAgentBinaryForArch(targetArch)
	if err != nil {
		failAt(1, err)
		return
	}
	setStep(1, "running", fmt.Sprintf("linux/%s · %s", targetArch, localBinPath), fmt.Sprintf("正在通过 SFTP 推送 linux/%s alcorops-agent 二进制…", targetArch))
	nBytes, err := uploadFileSFTP(sftpCli, localBinPath, tmpBin, 0o755)
	if err != nil {
		failAt(1, fmt.Errorf("upload agent binary: %w", err))
		return
	}
	setStep(1, "done", fmt.Sprintf("linux/%s · %d bytes -> %s", targetArch, nBytes, tmpBin), fmt.Sprintf("linux/%s 二进制推送完成", targetArch))

	// Step 3: Write agent.env and systemd unit
	setStep(2, "running", "/etc/alcorops-agent/agent.env", "正在生成配置与 systemd 单元…")
	token := strings.TrimSpace(req.AgentToken)
	if token == "" && req.RotateToken {
		newTok, rerr := s.Store.RotateNodeToken(nodeID)
		if rerr != nil {
			failAt(2, fmt.Errorf("rotate node token: %w", rerr))
			return
		}
		token = newTok
		rotated = true
	}

	envContent := fmt.Sprintf(
		"ALCOROPS_SERVER_URL=%s\nALCOROPS_NODE_ID=%s\nALCOROPS_AGENT_TOKEN=%s\nALCOROPS_APPS_ROOT=%s\nALCOROPS_MODELS_ROOT=%s\nALCOROPS_BENCH_ROOT=%s\n",
		req.ServerWSURL, nodeID, token, req.AppsRoot, req.ModelsRoot, req.BenchRoot,
	)
	if err := writeBytesSFTP(sftpCli, []byte(envContent), tmpEnv, 0o600); err != nil {
		failAt(2, fmt.Errorf("upload agent.env: %w", err))
		return
	}
	unitBytes := serverassets.AgentServiceUnit()
	if len(unitBytes) == 0 {
		failAt(2, fmt.Errorf("embedded alcorops-agent.service is empty"))
		return
	}
	if err := writeBytesSFTP(sftpCli, unitBytes, tmpUnit, 0o644); err != nil {
		failAt(2, fmt.Errorf("upload systemd unit: %w", err))
		return
	}

	installScript := fmt.Sprintf(`#!/usr/bin/env bash
set -euo pipefail
trap 'rm -f %q %q %q %q' EXIT
command -v systemctl >/dev/null 2>&1 || { echo "systemctl not found on target host" >&2; exit 1; }
if [ -f /usr/local/bin/alcorops-agent ]; then
  cp -f /usr/local/bin/alcorops-agent /usr/local/bin/alcorops-agent.bak
fi
if [ -f /etc/alcorops-agent/agent.env ]; then
  cp -f /etc/alcorops-agent/agent.env /etc/alcorops-agent/agent.env.bak
fi
install -m 0755 %q /usr/local/bin/alcorops-agent
mkdir -p /etc/alcorops-agent
install -m 0600 %q /etc/alcorops-agent/agent.env
install -m 0644 %q /etc/systemd/system/alcorops-agent.service
systemctl daemon-reload
systemctl enable alcorops-agent.service
systemctl restart alcorops-agent.service
systemctl is-active --quiet alcorops-agent.service
`, tmpBin, tmpEnv, tmpUnit, tmpScript, tmpBin, tmpEnv, tmpUnit)

	if err := writeBytesSFTP(sftpCli, []byte(installScript), tmpScript, 0o700); err != nil {
		failAt(2, fmt.Errorf("upload bootstrap helper script: %w", err))
		return
	}
	setStep(2, "done", "配置与单元文件已就绪", "配置文件与 systemd 单元写入完成")

	// Step 4: Execute systemd install & restart
	setStep(3, "running", "systemctl restart alcorops-agent.service", "正在安装并启动 systemd 服务…")
	restartAt := time.Now().UTC()
	cmdLine := fmt.Sprintf("bash %s", tmpScript)
	if req.UseSudo && req.SSHUser != "root" {
		cmdLine = fmt.Sprintf("sudo -n bash %s", tmpScript)
	}
	out, err := runSSHCommand(ctx, sshCli, cmdLine)
	if err != nil {
		failAt(3, fmt.Errorf("remote systemd install failed: %v (%s)", err, strings.TrimSpace(out)))
		return
	}
	setStep(3, "done", "active (running)", "systemd 服务已启动")

	// Step 5: Verify tunnel comes online, reports fresh heartbeat, and matches expected version/directories
	setStep(4, "running", nodeID, "等待新启动的 alcorops-agent 上报首份心跳并校验版本与目录…")
	onlineDeadline := time.Now().Add(25 * time.Second)
	var lastVerifyErr error
	for time.Now().Before(onlineDeadline) {
		if s.Hub.IsOnline(nodeID) && !s.Hub.LastHeartbeatAt(nodeID).Before(restartAt) {
			if snap, ok := s.Hub.Snapshot(nodeID); ok {
				if vErr := verifyBootstrapHeartbeat(snap, req, version.Version); vErr != nil {
					lastVerifyErr = vErr
				} else {
					detail := formatVerifiedHeartbeatDetail(snap)
					setStep(4, "done", detail, "节点离线装机/升级并完成首份心跳校验")
					_ = s.Store.FinishTask(taskID, "succeeded", encodeBootstrapProgress(steps, "节点离线装机/升级并完成首份心跳校验", rotated), "")
					return
				}
			}
		}
		select {
		case <-ctx.Done():
			failAt(4, ctx.Err())
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
	if lastVerifyErr != nil {
		failAt(4, fmt.Errorf("agent connected on %s, but startup verification failed: %w", req.SSHHost, lastVerifyErr))
		return
	}
	if s.Hub.IsOnline(nodeID) {
		failAt(4, fmt.Errorf("tunnel connected on %s, but no fresh heartbeat arrived within 25s after restart", req.SSHHost))
		return
	}
	failAt(4, fmt.Errorf("systemd service is active on %s, but node did not connect to %s within 25s; check network/firewall and journalctl -u alcorops-agent", req.SSHHost, req.ServerWSURL))
}

func verifyBootstrapHeartbeat(snap protocol.HeartbeatPayload, req protocol.BootstrapNodeRequest, expectedVersion string) error {
	if expectedVersion != "" && expectedVersion != "dev" && strings.TrimSpace(snap.AgentVersion) != expectedVersion {
		return fmt.Errorf("agent_version mismatch: got %q, want %q", snap.AgentVersion, expectedVersion)
	}
	if strings.TrimSpace(snap.AppsRoot) == "" || path.Clean(snap.AppsRoot) != path.Clean(req.AppsRoot) {
		return fmt.Errorf("apps_root mismatch: got %q, want %q", snap.AppsRoot, req.AppsRoot)
	}
	if strings.TrimSpace(snap.ModelsRoot) == "" || path.Clean(snap.ModelsRoot) != path.Clean(req.ModelsRoot) {
		return fmt.Errorf("models_root mismatch: got %q, want %q", snap.ModelsRoot, req.ModelsRoot)
	}
	if strings.TrimSpace(snap.BenchRoot) == "" || path.Clean(snap.BenchRoot) != path.Clean(req.BenchRoot) {
		return fmt.Errorf("bench_root mismatch: got %q, want %q", snap.BenchRoot, req.BenchRoot)
	}
	return nil
}

func formatVerifiedHeartbeatDetail(snap protocol.HeartbeatPayload) string {
	parts := make([]string, 0, 4)
	if snap.AgentVersion != "" {
		parts = append(parts, "v"+snap.AgentVersion)
	}
	if snap.AppsRoot != "" {
		parts = append(parts, "apps="+snap.AppsRoot)
	}
	if snap.ModelsRoot != "" {
		parts = append(parts, "models="+snap.ModelsRoot)
	}
	if snap.BenchRoot != "" {
		parts = append(parts, "bench="+snap.BenchRoot)
	}
	if len(parts) == 0 {
		return "tunnel connected"
	}
	return strings.Join(parts, " · ")
}

func uploadFileSFTP(cli *sftp.Client, localPath, remotePath string, perm os.FileMode) (int64, error) {
	src, err := os.Open(localPath)
	if err != nil {
		return 0, err
	}
	defer src.Close()

	dst, err := cli.OpenFile(remotePath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY)
	if err != nil {
		return 0, err
	}
	n, copyErr := io.Copy(dst, src)
	closeErr := dst.Close()
	if copyErr != nil {
		return n, copyErr
	}
	if closeErr != nil {
		return n, closeErr
	}
	if err := cli.Chmod(remotePath, perm); err != nil {
		return n, err
	}
	return n, nil
}

func writeBytesSFTP(cli *sftp.Client, data []byte, remotePath string, perm os.FileMode) error {
	dst, err := cli.OpenFile(remotePath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY)
	if err != nil {
		return err
	}
	_, werr := io.Copy(dst, bytes.NewReader(data))
	cerr := dst.Close()
	if werr != nil {
		return werr
	}
	if cerr != nil {
		return cerr
	}
	return cli.Chmod(remotePath, perm)
}

func runSSHCommand(ctx context.Context, cli *ssh.Client, command string) (string, error) {
	sess, err := cli.NewSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()

	var outBuf bytes.Buffer
	sess.Stdout = &outBuf
	sess.Stderr = &outBuf

	done := make(chan error, 1)
	go func() {
		done <- sess.Run(command)
	}()

	select {
	case <-ctx.Done():
		_ = sess.Signal(ssh.SIGKILL)
		return outBuf.String(), ctx.Err()
	case err := <-done:
		return outBuf.String(), err
	}
}
