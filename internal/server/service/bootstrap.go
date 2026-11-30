package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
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
	Operation   string `json:"operation"`
	SSHHost     string `json:"ssh_host"`
	SSHPort     int    `json:"ssh_port"`
	SSHUser     string `json:"ssh_user"`
	JumpHost    string `json:"jump_host,omitempty"`
	JumpPort    int    `json:"jump_port,omitempty"`
	JumpUser    string `json:"jump_user,omitempty"`
	ServerWSURL string `json:"server_ws_url,omitempty"`
	AppsRoot    string `json:"apps_root,omitempty"`
	ModelsRoot  string `json:"models_root,omitempty"`
	BenchRoot   string `json:"bench_root,omitempty"`
}

type agentRoots struct {
	AppsRoot   string
	ModelsRoot string
	BenchRoot  string
}

type bootstrapPlan struct {
	Operation   string
	Conn        NodeConnection
	ServerWSURL string
	Roots       agentRoots
}

func (p bootstrapPlan) sanitized() sanitizedBootstrapPayload {
	return sanitizedBootstrapPayload{
		Operation:   p.Operation,
		SSHHost:     p.Conn.Host,
		SSHPort:     p.Conn.Port,
		SSHUser:     p.Conn.User,
		JumpHost:    p.Conn.JumpHost,
		JumpPort:    p.Conn.JumpPort,
		JumpUser:    p.Conn.JumpUser,
		ServerWSURL: p.ServerWSURL,
		AppsRoot:    p.Roots.AppsRoot,
		ModelsRoot:  p.Roots.ModelsRoot,
		BenchRoot:   p.Roots.BenchRoot,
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

// ValidateBootstrapRequest builds an install/uninstall plan from the saved node connection.
func (s *Service) ValidateBootstrapRequest(node *store.Node, req protocol.BootstrapNodeRequest) (bootstrapPlan, error) {
	if node == nil {
		return bootstrapPlan{}, fmt.Errorf("节点不存在")
	}
	plan := bootstrapPlan{Operation: strings.TrimSpace(req.Operation)}
	switch plan.Operation {
	case "", "install":
		plan.Operation = "install"
		if !node.AgentUninstalled || s.Hub.IsOnline(node.ID) {
			return plan, errAgentInstalled
		}
	case "reinstall", "uninstall":
	default:
		return plan, fmt.Errorf("operation 必须是 install、reinstall 或 uninstall")
	}
	if !node.SSHVerified {
		return plan, fmt.Errorf("节点尚未连接成功，请先编辑节点完成连接")
	}
	plan.Conn = connectionFromNode(*node)
	if err := plan.Conn.normalize(); err != nil {
		return plan, err
	}
	var err error
	if plan.Conn.Password, err = s.decryptSecret(node.SSHPasswordEnc); err != nil {
		return plan, err
	}
	if plan.Conn.JumpHost != "" {
		if plan.Conn.JumpPassword, err = s.decryptSecret(node.JumpPasswordEnc); err != nil {
			return plan, err
		}
	}
	if plan.Operation == "uninstall" {
		return plan, nil
	}

	plan.Roots = agentRoots{AppsRoot: node.AppsRoot, ModelsRoot: node.ModelsRoot, BenchRoot: node.BenchRoot}
	if strings.TrimSpace(plan.Roots.BenchRoot) == "" {
		plan.Roots.BenchRoot = "/data/ai/bench"
	}
	for _, r := range []struct{ value, label string }{
		{plan.Roots.AppsRoot, "apps_root"}, {plan.Roots.ModelsRoot, "models_root"}, {plan.Roots.BenchRoot, "bench_root"},
	} {
		if err := validateSafeAbsPath(r.value, r.label); err != nil {
			return plan, err
		}
	}

	plan.ServerWSURL = strings.TrimSpace(req.ServerWSURL)
	parsedWS, err := url.Parse(plan.ServerWSURL)
	if plan.ServerWSURL == "" || strings.ContainsAny(plan.ServerWSURL, " \t\r\n") || err != nil ||
		(parsedWS.Scheme != "ws" && parsedWS.Scheme != "wss") || parsedWS.Host == "" {
		return plan, fmt.Errorf("控制面地址必须是 ws:// 或 wss:// 地址")
	}
	if _, err := s.resolveAgentBinaryPath(); err != nil {
		return plan, err
	}
	return plan, nil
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
	plan, err := s.ValidateBootstrapRequest(node, req)
	if err != nil {
		return nil, err
	}

	sanitizedBytes, _ := json.Marshal(plan.sanitized())
	steps := initialBootstrapSteps()
	action := "bootstrap"
	switch plan.Operation {
	case "reinstall":
		action = "agent_reinstall"
	case "uninstall":
		action = "agent_uninstall"
		steps = []protocol.BootstrapStep{
			{Name: "ssh_connect", Label: "连接节点", Status: "pending"},
			{Name: "remove_agent", Label: "停止并卸载节点代理服务", Status: "pending"},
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
		ResultJSON:  encodeBootstrapProgress(steps, "节点代理任务已启动", false),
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

	// Decrypted passwords live only in this goroutine's memory.
	go func(taskID string) {
		bgCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		s.executeBootstrap(bgCtx, taskID, nodeID, plan, steps)
	}(task.ID)

	return task, nil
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
	plan bootstrapPlan,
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

	conn := plan.Conn
	connectDetail := fmt.Sprintf("%s@%s:%d", conn.User, conn.Host, conn.Port)
	if conn.JumpHost != "" {
		connectDetail = fmt.Sprintf("%s (via %s@%s:%d)", connectDetail, conn.JumpUser, conn.JumpHost, conn.JumpPort)
	}
	setStep(0, "running", connectDetail, "正在连接节点…")
	sshCli, closeSSH, _, err := s.dialNode(ctx, conn)
	if err != nil {
		failAt(0, err)
		return
	}
	defer closeSSH()

	rootPrefix, sudoInput := sudoCommand(conn.User, conn.Password)
	runRoot := func(command string) (string, error) {
		return runSSHCommandInput(ctx, sshCli, rootPrefix+command, sudoInput)
	}

	if plan.Operation == "uninstall" {
		setStep(0, "done", connectDetail, "已连接节点")
		setStep(1, "running", "", "正在停止并卸载节点代理")
		command := "bash -c " + quoteShellArgument(uninstallAgentScript) +
			" alcorops-agent-uninstall /etc/systemd/system/alcorops-agent.service /usr/local/bin/alcorops-agent /etc/alcorops-agent/agent.env " +
			quoteShellArgument(nodeID)
		if out, err := runRoot(command); err != nil {
			failAt(1, fmt.Errorf("卸载节点代理失败: %w (%s)", err, strings.TrimSpace(out)))
			return
		}
		setStep(1, "done", "", "已卸载节点代理")
		setStep(2, "running", "", "正在确认节点代理已离线")
		waitCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		for s.Hub.IsOnline(nodeID) {
			select {
			case <-waitCtx.Done():
				failAt(2, fmt.Errorf("卸载命令已完成，节点代理隧道仍在线"))
				return
			case <-time.After(250 * time.Millisecond):
			}
		}
		if err := s.Store.SetAgentUninstalled(nodeID, true); err != nil {
			failAt(2, err)
			return
		}
		s.Hub.Disconnect(nodeID)
		setStep(2, "done", "", "已确认节点代理卸载并离线")
		_ = s.Store.FinishTask(taskID, "succeeded", encodeBootstrapProgress(steps, "节点代理已卸载，可以删除节点", false), "")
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
	probeCommand := "bash -c " + quoteShellArgument(preflight) + " alcorops-agent-preflight " +
		quoteShellArgument(tmpBin) + " " + quoteShellArgument(pkg.version)
	if out, err := runRoot(probeCommand); err != nil {
		failAt(1, fmt.Errorf("Agent package preflight: %w (%s)", err, strings.TrimSpace(out)))
		return
	}
	setStep(1, "done", fmt.Sprintf("linux/%s · %d bytes -> %s", targetArch, nBytes, tmpBin), fmt.Sprintf("linux/%s 二进制推送完成", targetArch))

	// Step 3: Write agent.env and systemd unit
	setStep(2, "running", "/etc/alcorops-agent/agent.env", "正在生成配置与 systemd 单元…")
	token, err := s.Store.RotateNodeToken(nodeID)
	if err != nil {
		failAt(2, fmt.Errorf("rotate node token: %w", err))
		return
	}
	rotated = true
	envContent := fmt.Sprintf(
		"ALCOROPS_SERVER_URL=%s\nALCOROPS_NODE_ID=%s\nALCOROPS_AGENT_TOKEN=%s\nALCOROPS_APPS_ROOT=%s\nALCOROPS_MODELS_ROOT=%s\nALCOROPS_BENCH_ROOT=%s\n",
		plan.ServerWSURL, nodeID, token, plan.Roots.AppsRoot, plan.Roots.ModelsRoot, plan.Roots.BenchRoot,
	)
	if err := writeBytesSFTP(sftpCli, []byte(envContent), tmpEnv, 0o600); err != nil {
		failAt(2, fmt.Errorf("upload agent.env: %w", err))
		return
	}
	configInstall := fmt.Sprintf(`mkdir -p /etc/alcorops-agent
if [ -f /etc/alcorops-agent/agent.env ]; then
  cp -f /etc/alcorops-agent/agent.env /etc/alcorops-agent/agent.env.bak
fi
install -m 0600 %q /etc/alcorops-agent/agent.env`, tmpEnv)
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
	cmdLine := "bash " + quoteShellArgument(tmpScript)
	if err := s.Store.SetAgentUninstalled(nodeID, false); err != nil {
		failAt(3, err)
		return
	}
	out, err := runRoot(cmdLine)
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
			if vErr := verifyBootstrapHeartbeat(snap, plan.Roots, pkg.version); vErr != nil {
				lastVerifyErr = vErr
			} else {
				detail := formatVerifiedHeartbeatDetail(snap)
				setStep(4, "done", detail, "节点代理已上线并通过心跳校验")
				_ = s.Store.FinishTask(taskID, "succeeded", encodeBootstrapProgress(steps, "节点代理已上线并通过心跳校验", rotated), "")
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
		failAt(4, fmt.Errorf("agent connected on %s, but startup verification failed: %w", conn.Host, lastVerifyErr))
		return
	}
	if s.Hub.IsOnline(nodeID) {
		failAt(4, fmt.Errorf("tunnel connected on %s, but no fresh heartbeat arrived within 25s after restart", conn.Host))
		return
	}
	failAt(4, fmt.Errorf("systemd service is active on %s, but node did not connect to %s within 25s; check network/firewall and journalctl -u alcorops-agent", conn.Host, plan.ServerWSURL))
}

func verifyBootstrapHeartbeat(snap protocol.HeartbeatPayload, roots agentRoots, expectedVersion string) error {
	if expectedVersion != "" && strings.TrimSpace(snap.AgentVersion) != expectedVersion {
		return fmt.Errorf("agent_version mismatch: got %q, want %q", snap.AgentVersion, expectedVersion)
	}
	if roots.AppsRoot != "" && (strings.TrimSpace(snap.AppsRoot) == "" || path.Clean(snap.AppsRoot) != path.Clean(roots.AppsRoot)) {
		return fmt.Errorf("apps_root mismatch: got %q, want %q", snap.AppsRoot, roots.AppsRoot)
	}
	if roots.ModelsRoot != "" && (strings.TrimSpace(snap.ModelsRoot) == "" || path.Clean(snap.ModelsRoot) != path.Clean(roots.ModelsRoot)) {
		return fmt.Errorf("models_root mismatch: got %q, want %q", snap.ModelsRoot, roots.ModelsRoot)
	}
	if roots.BenchRoot != "" && (strings.TrimSpace(snap.BenchRoot) == "" || path.Clean(snap.BenchRoot) != path.Clean(roots.BenchRoot)) {
		return fmt.Errorf("bench_root mismatch: got %q, want %q", snap.BenchRoot, roots.BenchRoot)
	}
	return nil
}

func formatVerifiedHeartbeatDetail(snap protocol.HeartbeatPayload) string {
	parts := make([]string, 0, 4)
	if snap.AgentVersion != "" {
		v := snap.AgentVersion
		if v[0] >= '0' && v[0] <= '9' {
			v = "v" + v
		}
		parts = append(parts, v)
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
	return runSSHCommandInput(ctx, cli, command, "")
}

func runSSHCommandInput(ctx context.Context, cli *ssh.Client, command, stdin string) (string, error) {
	sess, err := cli.NewSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()
	if stdin != "" {
		sess.Stdin = strings.NewReader(stdin)
	}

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
