package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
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
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	serverassets "github.com/alcorops/alcorops/internal/server"
	"github.com/alcorops/alcorops/internal/server/store"
	"github.com/alcorops/alcorops/internal/shared/protocol"
)

var (
	sshHostPattern = regexp.MustCompile(`^[a-zA-Z0-9._:-]+$`)
	sshUserPattern = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)
)

type sanitizedBootstrapPayload struct {
	Operation      string `json:"operation,omitempty"`
	SSHHost        string `json:"ssh_host"`
	SSHPort        int    `json:"ssh_port"`
	SSHUser        string `json:"ssh_user"`
	AuthMethod     string `json:"auth_method"`
	JumpHost       string `json:"jump_host,omitempty"`
	JumpPort       int    `json:"jump_port,omitempty"`
	JumpUser       string `json:"jump_user,omitempty"`
	DisableJump    bool   `json:"disable_jump,omitempty"`
	JumpAuthMethod string `json:"jump_auth_method,omitempty"`
	ServerWSURL    string `json:"server_ws_url"`
	RotateToken    bool   `json:"rotate_token"`
	AppsRoot       string `json:"apps_root"`
	ModelsRoot     string `json:"models_root"`
	BenchRoot      string `json:"bench_root"`
	UseSudo        bool   `json:"use_sudo"`
}

func sanitizeBootstrapPayload(req protocol.BootstrapNodeRequest) sanitizedBootstrapPayload {
	return sanitizedBootstrapPayload{
		Operation:      req.Operation,
		SSHHost:        req.SSHHost,
		SSHPort:        req.SSHPort,
		SSHUser:        req.SSHUser,
		AuthMethod:     req.AuthMethod,
		JumpHost:       req.JumpHost,
		JumpPort:       req.JumpPort,
		JumpUser:       req.JumpUser,
		DisableJump:    req.DisableJump,
		JumpAuthMethod: req.JumpAuthMethod,
		ServerWSURL:    req.ServerWSURL,
		RotateToken:    req.RotateToken,
		AppsRoot:       req.AppsRoot,
		ModelsRoot:     req.ModelsRoot,
		BenchRoot:      req.BenchRoot,
		UseSudo:        req.UseSudo,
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

func validateHostFingerprint(fingerprint, label string) error {
	key, ok := strings.CutPrefix(fingerprint, "SHA256:")
	decoded, err := base64.RawStdEncoding.DecodeString(key)
	if !ok || err != nil || len(decoded) != 32 || base64.RawStdEncoding.EncodeToString(decoded) != key {
		return fmt.Errorf("%s must be a trusted SSH SHA256 fingerprint", label)
	}
	return nil
}

func preservesAgentConfig(req protocol.BootstrapNodeRequest) bool {
	return req.Operation == "upgrade" || (req.Operation == "reinstall" && !req.ResetConfig)
}

// ValidateBootstrapRequest normalizes defaults and checks all SSH/SFTP bootstrap parameters before launching async work.
func (s *Service) ValidateBootstrapRequest(node *store.Node, req *protocol.BootstrapNodeRequest) error {
	if node == nil {
		return fmt.Errorf("node not found")
	}
	switch req.Operation {
	case "", "install", "upgrade", "reinstall", "uninstall":
	default:
		return fmt.Errorf("operation must be install, upgrade, reinstall or uninstall")
	}
	if req.ResetConfig && req.Operation != "reinstall" {
		return fmt.Errorf("reset_config is only supported for reinstallation")
	}
	req.HostFingerprint = strings.TrimSpace(req.HostFingerprint)
	if err := validateHostFingerprint(req.HostFingerprint, "host_fingerprint"); err != nil {
		return err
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

	if req.Operation == "uninstall" && (req.SSHHost != strings.TrimSpace(node.SSHHost) || req.SSHPort != node.SSHPort) {
		return fmt.Errorf("请先在节点设置中保存要卸载的 SSH 地址和端口")
	}

	if strings.TrimSpace(req.SSHUser) == "" {
		req.SSHUser = node.SSHUser
	}
	req.SSHUser = strings.TrimSpace(req.SSHUser)
	if req.SSHUser == "" || !sshUserPattern.MatchString(req.SSHUser) {
		return fmt.Errorf("invalid ssh_user %q", req.SSHUser)
	}

	if req.Operation != "uninstall" {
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
	}

	if req.Operation != "uninstall" && !preservesAgentConfig(*req) {
		req.ServerWSURL = strings.TrimSpace(req.ServerWSURL)
		if req.ServerWSURL == "" || strings.ContainsAny(req.ServerWSURL, " \t\r\n") {
			return fmt.Errorf("server_ws_url is required and must not contain whitespace")
		}
		parsedWS, err := url.Parse(req.ServerWSURL)
		if err != nil || (parsedWS.Scheme != "ws" && parsedWS.Scheme != "wss") || parsedWS.Host == "" {
			return fmt.Errorf("server_ws_url must be a valid ws:// or wss:// URL")
		}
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

	if req.DisableJump {
		req.JumpHost = ""
		req.JumpPort = 0
		req.JumpUser = ""
		req.JumpAuthMethod = ""
	} else {
		if strings.TrimSpace(req.JumpHost) == "" && strings.TrimSpace(node.JumpHost) != "" {
			req.JumpHost = node.JumpHost
			if req.JumpPort == 0 {
				req.JumpPort = node.JumpPort
			}
			if strings.TrimSpace(req.JumpUser) == "" {
				req.JumpUser = node.JumpUser
			}
		}
		req.JumpHost = strings.TrimSpace(req.JumpHost)
		if req.JumpHost != "" {
			req.JumpFingerprint = strings.TrimSpace(req.JumpFingerprint)
			if err := validateHostFingerprint(req.JumpFingerprint, "jump_fingerprint"); err != nil {
				return err
			}
			if !sshHostPattern.MatchString(req.JumpHost) {
				return fmt.Errorf("invalid jump_host %q", req.JumpHost)
			}
			if req.JumpPort == 0 {
				if node.JumpPort > 0 {
					req.JumpPort = node.JumpPort
				} else {
					req.JumpPort = 22
				}
			}
			if req.JumpPort <= 0 || req.JumpPort > 65535 {
				return fmt.Errorf("jump_port must be between 1 and 65535")
			}
			req.JumpUser = strings.TrimSpace(req.JumpUser)
			if req.JumpUser == "" {
				req.JumpUser = strings.TrimSpace(node.JumpUser)
			}
			if req.JumpUser == "" {
				req.JumpUser = req.SSHUser
			}
			if !sshUserPattern.MatchString(req.JumpUser) {
				return fmt.Errorf("invalid jump_user %q", req.JumpUser)
			}
			req.JumpAuthMethod = strings.ToLower(strings.TrimSpace(req.JumpAuthMethod))
			if req.JumpAuthMethod == "" {
				req.JumpAuthMethod = "same"
			}
			switch req.JumpAuthMethod {
			case "same":
			case "key":
				if strings.TrimSpace(req.JumpPrivateKey) == "" {
					return fmt.Errorf("jump_private_key is required when jump_auth_method=key")
				}
				if _, err := parseSSHSigner(req.JumpPrivateKey, req.JumpPassphrase); err != nil {
					return fmt.Errorf("invalid jump SSH private_key: %w", err)
				}
			case "password":
				if req.JumpPassword == "" {
					return fmt.Errorf("jump_password is required when jump_auth_method=password")
				}
			default:
				return fmt.Errorf("jump_auth_method must be 'same', 'key', or 'password'")
			}
		}
	}

	if req.Operation == "uninstall" {
		req.AgentToken, req.RotateToken = "", false
		return nil
	}
	if preservesAgentConfig(*req) {
		req.AgentToken, req.RotateToken = "", false
	} else if strings.TrimSpace(req.AgentToken) != "" {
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

	if req.Operation == "install" && node.LastSeenAt != nil && !node.AgentUninstalled {
		return nil, fmt.Errorf("节点已接入，请选择重新安装 Agent")
	}
	if preservesAgentConfig(req) {
		// The on-disk configuration is authoritative for existing installations.
		// When available, use the latest runtime directories for the restart check.
		req.AppsRoot, req.ModelsRoot, req.BenchRoot = "", "", ""
		if snap, ok := s.Hub.Snapshot(nodeID); ok {
			req.AppsRoot, req.ModelsRoot, req.BenchRoot = snap.AppsRoot, snap.ModelsRoot, snap.BenchRoot
		}
	}
	sanitizedBytes, _ := json.Marshal(sanitizeBootstrapPayload(req))
	steps := initialBootstrapSteps()
	action := "bootstrap"
	switch req.Operation {
	case "upgrade":
		action = "agent_upgrade"
	case "reinstall":
		action = "agent_reinstall"
	case "uninstall":
		action = "agent_uninstall"
		steps = []protocol.BootstrapStep{
			{Name: "ssh_connect", Label: "建立 SSH 连接", Status: "pending"},
			{Name: "remove_agent", Label: "停止并卸载 Agent 服务", Status: "pending"},
			{Name: "verify_offline", Label: "确认节点已断开", Status: "pending"},
		}
	}

	task, err := s.Store.CreateNodeAgentTask(store.Task{
		NodeID:      nodeID,
		AppID:       "alcorops-agent",
		InstanceID:  "systemd",
		Action:      action,
		Status:      "running",
		PayloadJSON: string(sanitizedBytes),
		ResultJSON:  encodeBootstrapProgress(steps, "Agent 任务已启动", false),
		OperatorID:  operator.ID,
	})
	if err != nil {
		return nil, err
	}

	_ = s.Store.WriteAuditLog(store.AuditLog{
		OperatorID:   operator.ID,
		OperatorName: operator.Username,
		Action:       "node." + action,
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

func buildSSHClientConfig(user, authMethod, privateKey, passphrase, password, fingerprint string) (*ssh.ClientConfig, error) {
	var auth ssh.AuthMethod
	switch authMethod {
	case "key":
		signer, err := parseSSHSigner(privateKey, passphrase)
		if err != nil {
			return nil, err
		}
		auth = ssh.PublicKeys(signer)
	case "password":
		auth = ssh.Password(password)
	default:
		return nil, fmt.Errorf("unsupported SSH auth_method %q", authMethod)
	}
	return &ssh.ClientConfig{
		User:              user,
		Auth:              []ssh.AuthMethod{auth},
		HostKeyAlgorithms: preferEd25519HostKey(),
		HostKeyCallback: func(host string, _ net.Addr, key ssh.PublicKey) error {
			if ssh.FingerprintSHA256(key) != fingerprint {
				return fmt.Errorf("SSH host key fingerprint mismatch for %s", host)
			}
			return nil
		},
	}, nil
}

func preferEd25519HostKey() []string {
	algorithms := []string{ssh.KeyAlgoED25519}
	for _, algorithm := range ssh.SupportedAlgorithms().HostKeys {
		if algorithm != ssh.KeyAlgoED25519 {
			algorithms = append(algorithms, algorithm)
		}
	}
	return algorithms
}

const bootstrapSSHConnectTimeout = 15 * time.Second

func dialBootstrapSSH(ctx context.Context, req protocol.BootstrapNodeRequest) (*ssh.Client, func(), error) {
	targetCfg, err := buildSSHClientConfig(req.SSHUser, req.AuthMethod, req.PrivateKey, req.Passphrase, req.Password, req.HostFingerprint)
	if err != nil {
		return nil, nil, err
	}
	targetAddr := net.JoinHostPort(req.SSHHost, fmt.Sprint(req.SSHPort))
	firstAddr, firstCfg := targetAddr, targetCfg
	if req.JumpHost != "" {
		jumpMethod, key, passphrase, password := req.JumpAuthMethod, req.JumpPrivateKey, req.JumpPassphrase, req.JumpPassword
		if jumpMethod == "same" || jumpMethod == "" {
			jumpMethod, key, passphrase, password = req.AuthMethod, req.PrivateKey, req.Passphrase, req.Password
		}
		firstCfg, err = buildSSHClientConfig(req.JumpUser, jumpMethod, key, passphrase, password, req.JumpFingerprint)
		if err != nil {
			return nil, nil, fmt.Errorf("jump SSH config: %w", err)
		}
		firstAddr = net.JoinHostPort(req.JumpHost, fmt.Sprint(req.JumpPort))
	}

	connectCtx, cancel := context.WithTimeout(ctx, bootstrapSSHConnectTimeout)
	defer cancel()
	tcp, err := (&net.Dialer{}).DialContext(connectCtx, "tcp", firstAddr)
	if err != nil {
		return nil, nil, fmt.Errorf("dial SSH %s: %w", firstAddr, err)
	}
	stopConnect := context.AfterFunc(connectCtx, func() { _ = tcp.Close() })
	defer stopConnect()
	stopTask := context.AfterFunc(ctx, func() { _ = tcp.Close() })
	closeSSH := func() {
		stopTask()
		_ = tcp.Close()
	}
	clientConn, chans, reqs, err := ssh.NewClientConn(tcp, firstAddr, firstCfg)
	if err != nil {
		closeSSH()
		return nil, nil, fmt.Errorf("SSH handshake %s: %w", firstAddr, err)
	}
	first := ssh.NewClient(clientConn, chans, reqs)
	if req.JumpHost == "" {
		return first, closeSSH, nil
	}

	second, err := first.DialContext(connectCtx, "tcp", targetAddr)
	if err != nil {
		closeSSH()
		return nil, nil, fmt.Errorf("dial SSH target %s via %s: %w", targetAddr, firstAddr, err)
	}
	clientConn, chans, reqs, err = ssh.NewClientConn(second, targetAddr, targetCfg)
	if err != nil {
		closeSSH()
		return nil, nil, fmt.Errorf("SSH handshake target %s via %s: %w", targetAddr, firstAddr, err)
	}
	return ssh.NewClient(clientConn, chans, reqs), closeSSH, nil
}

const checkNoPendingUpgrade = `for pending in "$exe".upgrade-pending.*; do
  if [ -e "$pending" ]; then
    echo "Agent upgrade or rollback is still pending" >&2
    exit 1
  fi
done`

const uninstallAgentScript = `set -eu
unit=alcorops-agent.service
unit_path=$1
exe=$2
env_file=$3
node_id=$4
command -v systemctl >/dev/null
systemctl show --property=Version --value >/dev/null
if [ -f "$env_file" ] && ! grep -Fxq -e "ALCOROPS_NODE_ID=$node_id" -e "ALCOROPS_NODE_ID=\"$node_id\"" -e "ALCOROPS_NODE_ID='$node_id'" "$env_file"; then
  echo "Installed Agent configuration identifies a different node" >&2
  exit 1
fi
` + checkNoPendingUpgrade + `
if [ -e "$unit_path" ] || [ -L "$unit_path" ] || systemctl is-active --quiet "$unit"; then
  systemctl stop "$unit"
  systemctl disable "$unit"
fi
rm -f -- "$unit_path" "$exe" "$exe.bak" "$env_file" "$env_file.bak"
systemctl daemon-reload
if systemctl is-active --quiet "$unit"; then
  echo "Agent service is still running" >&2
  exit 1
fi`

func quoteShellArgument(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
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

	// Step 1: SSH + SFTP connect (direct or via ProxyJump)
	connectDetail := fmt.Sprintf("%s@%s:%d", req.SSHUser, req.SSHHost, req.SSHPort)
	if strings.TrimSpace(req.JumpHost) != "" {
		jumpPort := req.JumpPort
		if jumpPort <= 0 {
			jumpPort = 22
		}
		jumpUser := strings.TrimSpace(req.JumpUser)
		if jumpUser == "" {
			jumpUser = req.SSHUser
		}
		connectDetail = fmt.Sprintf("%s (via %s@%s:%d)", connectDetail, jumpUser, req.JumpHost, jumpPort)
	}
	setStep(0, "running", connectDetail, "正在建立 SSH/SFTP 连接…")
	sshCli, closeSSH, err := dialBootstrapSSH(ctx, req)
	if err != nil {
		failAt(0, err)
		return
	}
	defer closeSSH()

	rootPrefix := ""
	if req.UseSudo && req.SSHUser != "root" {
		rootPrefix = "sudo -n "
	}

	if req.Operation == "uninstall" {
		setStep(0, "done", connectDetail, "SSH 连接已建立")
		setStep(1, "running", "", "正在停止并卸载 Agent")
		command := rootPrefix + "bash -c " + quoteShellArgument(uninstallAgentScript) +
			" alcorops-agent-uninstall /etc/systemd/system/alcorops-agent.service /usr/local/bin/alcorops-agent /etc/alcorops-agent/agent.env " +
			quoteShellArgument(nodeID)
		if out, err := runSSHCommand(ctx, sshCli, command); err != nil {
			failAt(1, fmt.Errorf("卸载 Agent 失败: %w (%s)", err, strings.TrimSpace(out)))
			return
		}
		setStep(1, "done", "", "节点已卸载 Agent")
		setStep(2, "running", "", "正在确认 Agent 已离线")
		waitCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		for s.Hub.IsOnline(nodeID) {
			select {
			case <-waitCtx.Done():
				failAt(2, fmt.Errorf("卸载命令已完成，Agent 隧道仍在线"))
				return
			case <-time.After(250 * time.Millisecond):
			}
		}
		if err := s.Store.SetAgentUninstalled(nodeID, true); err != nil {
			failAt(2, err)
			return
		}
		s.Hub.Disconnect(nodeID)
		setStep(2, "done", "", "已确认 Agent 卸载并离线")
		_ = s.Store.FinishTask(taskID, "succeeded", encodeBootstrapProgress(steps, "Agent 已卸载，可以删除节点", false), "")
		return
	}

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
	setStep(0, "done", fmt.Sprintf("%s (linux/%s)", connectDetail, targetArch), fmt.Sprintf("SSH/SFTP 连接已建立，目标架构 linux/%s", targetArch))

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
	pkg, err := s.resolveAgentPackage(targetArch)
	if err != nil {
		failAt(1, err)
		return
	}
	if req.Operation == "upgrade" {
		node, err := s.Store.GetNode(nodeID)
		if err != nil {
			failAt(1, err)
			return
		}
		cmp, comparable := compareReleaseVersions(pkg.version, node.AgentVersion)
		if pkg.version == node.AgentVersion || (comparable && cmp <= 0) {
			failAt(1, fmt.Errorf("SSH 升级需要更新的版本。重新安装可更换到 %s", pkg.version))
			return
		}
		if snap, ok := s.Hub.Snapshot(nodeID); ok && snap.AgentBuildTime != "" && !comparable && !pkg.newerThan(snap) {
			failAt(1, fmt.Errorf("当前构建已达到或晚于目标构建 %s", pkg.version))
			return
		}
	}
	setStep(1, "running", fmt.Sprintf("linux/%s · %s", targetArch, pkg.path), fmt.Sprintf("正在通过 SFTP 推送 linux/%s alcorops-agent 二进制…", targetArch))
	nBytes, err := uploadFileSFTP(sftpCli, pkg.path, tmpBin, 0o755)
	if err != nil {
		failAt(1, fmt.Errorf("upload agent binary: %w", err))
		return
	}
	preflight := `set -eu
exe=/usr/local/bin/alcorops-agent
systemctl show --property=Version --value >/dev/null
` + checkNoPendingUpgrade + `
if [ "$("$1" -version)" != "$2" ]; then
  echo "staged Agent version does not match the package version" >&2
  exit 1
fi`
	probeCommand := rootPrefix + "bash -c " + quoteShellArgument(preflight) + " alcorops-agent-preflight " +
		quoteShellArgument(tmpBin) + " " + quoteShellArgument(pkg.version)
	if out, err := runSSHCommand(ctx, sshCli, probeCommand); err != nil {
		failAt(1, fmt.Errorf("Agent package preflight: %w (%s)", err, strings.TrimSpace(out)))
		return
	}
	setStep(1, "done", fmt.Sprintf("linux/%s · %d bytes -> %s", targetArch, nBytes, tmpBin), fmt.Sprintf("linux/%s 二进制推送完成", targetArch))

	// Step 3: Write agent.env and systemd unit
	setStep(2, "running", "/etc/alcorops-agent/agent.env", "正在生成配置与 systemd 单元…")
	configInstall := `test -s /etc/alcorops-agent/agent.env || {
  echo "existing agent.env is missing; select Configure Agent again during reinstallation" >&2
  exit 1
}`
	if !preservesAgentConfig(req) {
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

		configInstall = fmt.Sprintf(`mkdir -p /etc/alcorops-agent
if [ -f /etc/alcorops-agent/agent.env ]; then
  cp -f /etc/alcorops-agent/agent.env /etc/alcorops-agent/agent.env.bak
fi
install -m 0600 %q /etc/alcorops-agent/agent.env`, tmpEnv)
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
%s
if [ -f /usr/local/bin/alcorops-agent ]; then
  cp -f /usr/local/bin/alcorops-agent /usr/local/bin/alcorops-agent.bak
fi
install -m 0755 %q /usr/local/bin/alcorops-agent
install -m 0644 %q /etc/systemd/system/alcorops-agent.service
systemctl daemon-reload
systemctl enable alcorops-agent.service
systemctl restart alcorops-agent.service
systemctl is-active --quiet alcorops-agent.service
`, tmpBin, tmpEnv, tmpUnit, tmpScript, configInstall, tmpBin, tmpUnit)

	if err := writeBytesSFTP(sftpCli, []byte(installScript), tmpScript, 0o700); err != nil {
		failAt(2, fmt.Errorf("upload bootstrap helper script: %w", err))
		return
	}
	setStep(2, "done", "配置与单元文件已就绪", "配置文件与 systemd 单元写入完成")

	// Step 4: Execute systemd install & restart
	setStep(3, "running", "systemctl restart alcorops-agent.service", "正在安装并启动 systemd 服务…")
	restartAt := time.Now().UTC()
	cmdLine := rootPrefix + "bash " + quoteShellArgument(tmpScript)
	if err := s.Store.SetAgentUninstalled(nodeID, false); err != nil {
		failAt(3, err)
		return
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
		if snap, connectedAt, ok := s.Hub.ConnectedHeartbeat(nodeID); ok && connectedAt.After(restartAt) {
			if vErr := verifyBootstrapHeartbeat(snap, req, pkg.version); vErr != nil {
				lastVerifyErr = vErr
			} else {
				detail := formatVerifiedHeartbeatDetail(snap)
				setStep(4, "done", detail, "Agent 已上线并通过心跳校验")
				_ = s.Store.FinishTask(taskID, "succeeded", encodeBootstrapProgress(steps, "Agent 已上线并通过心跳校验", rotated), "")
				return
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
	if expectedVersion != "" && strings.TrimSpace(snap.AgentVersion) != expectedVersion {
		return fmt.Errorf("agent_version mismatch: got %q, want %q", snap.AgentVersion, expectedVersion)
	}
	if req.AppsRoot != "" && (strings.TrimSpace(snap.AppsRoot) == "" || path.Clean(snap.AppsRoot) != path.Clean(req.AppsRoot)) {
		return fmt.Errorf("apps_root mismatch: got %q, want %q", snap.AppsRoot, req.AppsRoot)
	}
	if req.ModelsRoot != "" && (strings.TrimSpace(snap.ModelsRoot) == "" || path.Clean(snap.ModelsRoot) != path.Clean(req.ModelsRoot)) {
		return fmt.Errorf("models_root mismatch: got %q, want %q", snap.ModelsRoot, req.ModelsRoot)
	}
	if req.BenchRoot != "" && (strings.TrimSpace(snap.BenchRoot) == "" || path.Clean(snap.BenchRoot) != path.Clean(req.BenchRoot)) {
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

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func runSSHCommand(ctx context.Context, cli *ssh.Client, command string) (string, error) {
	sess, err := cli.NewSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()

	var outBuf syncBuffer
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
