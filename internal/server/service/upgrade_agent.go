package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/alcorops/alcorops/internal/server/store"
	"github.com/alcorops/alcorops/internal/shared/protocol"
)

var (
	errNoAgentUpdate = errors.New("no newer Agent package available")
	// ErrUpgradeConflict signals a node is offline or already upgrading/bootstrapping (HTTP 409).
	ErrUpgradeConflict = errors.New("agent upgrade conflict")
	// ErrUpgradePrecondition signals a request cannot use tunnel self-upgrade (e.g. legacy agent missing arch) (HTTP 400).
	ErrUpgradePrecondition = errors.New("agent upgrade precondition failed")
)

func initialUpgradeSteps() []protocol.BootstrapStep {
	return []protocol.BootstrapStep{
		{Name: "push_binary", Label: "通过隧道推送并校验新版二进制", Status: "pending"},
		{Name: "restart_agent", Label: "触发节点 Agent 平滑重启", Status: "pending"},
		{Name: "verify_online", Label: "验证节点重新上线与新版本心跳", Status: "pending"},
	}
}

func sha256AndSize(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, protocol.MaxAgentUpgradeBytes+1))
	if err != nil {
		return "", 0, err
	}
	if n == 0 || n > protocol.MaxAgentUpgradeBytes {
		return "", 0, fmt.Errorf("Agent package size is outside the supported range")
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// ResolveAgentBinaryForDownload locates an offline agent binary matching arch and returns its path and filename.
func (s *Service) ResolveAgentBinaryForDownload(arch string) (string, string, error) {
	p, err := s.resolveAgentBinaryForArch(arch)
	if err != nil {
		return "", "", err
	}
	normArch, _ := normalizeLinuxArch(arch)
	name := "alcorops-agent-linux-" + normArch
	return p, name, nil
}

// StartAgentUpgrade pushes a matching binary over the active Yamux tunnel without SSH,
// verifies its SHA256 and `-version` on the node, triggers a systemd restart, and validates the fresh heartbeat.
func (s *Service) StartAgentUpgrade(
	_ context.Context,
	nodeID string,
	operator *store.User,
	ipAddr string,
) (*store.Task, error) {
	node, err := s.Store.GetNode(nodeID)
	if err != nil {
		return nil, fmt.Errorf("node %q not found", nodeID)
	}
	if !s.Hub.IsOnline(nodeID) {
		return nil, fmt.Errorf("%w: 节点 %s 当前离线，请使用「一键离线装机（支持跳板机）」安装或升级", ErrUpgradeConflict, nodeID)
	}
	snap, _, hasSnap := s.Hub.ConnectedHeartbeat(nodeID)
	arch := strings.TrimSpace(snap.Arch)
	if !hasSnap || arch == "" || !snap.TunnelUpgrade {
		return nil, fmt.Errorf("%w: 节点未启用 WSS 隧道升级，请通过 SSH 升级", ErrUpgradePrecondition)
	}
	pkg, err := s.resolveAgentPackage(arch)
	if err != nil {
		return nil, err
	}
	if !pkg.newerThan(snap) {
		return nil, fmt.Errorf("%w: %w", ErrUpgradePrecondition, errNoAgentUpdate)
	}
	sumHex, binSize, err := sha256AndSize(pkg.path)
	if err != nil {
		return nil, fmt.Errorf("read agent binary %s: %w", pkg.path, err)
	}

	expectedAppsRoot := strings.TrimSpace(snap.AppsRoot)
	if expectedAppsRoot == "" {
		expectedAppsRoot = node.AppsRoot
	}
	expectedModelsRoot := strings.TrimSpace(snap.ModelsRoot)
	if expectedModelsRoot == "" {
		expectedModelsRoot = node.ModelsRoot
	}
	expectedBenchRoot := strings.TrimSpace(snap.BenchRoot)
	if expectedBenchRoot == "" {
		expectedBenchRoot = node.BenchRoot
	}

	payloadJSON, _ := json.Marshal(map[string]any{
		"arch":             arch,
		"previous_version": node.AgentVersion,
		"target_version":   pkg.version,
		"binary_name":      filepath.Base(pkg.path),
		"size_bytes":       binSize,
		"sha256":           sumHex,
	})
	steps := initialUpgradeSteps()
	task, err := s.Store.CreateNodeAgentTask(store.Task{
		NodeID:      nodeID,
		AppID:       "alcorops-agent",
		InstanceID:  "tunnel",
		Action:      "agent_upgrade",
		Status:      "running",
		PayloadJSON: string(payloadJSON),
		ResultJSON:  encodeBootstrapProgress(steps, "已启动免 SSH 隧道升级任务", false),
		OperatorID:  operator.ID,
	})
	if err != nil {
		return nil, err
	}

	_ = s.Store.WriteAuditLog(store.AuditLog{
		OperatorID:   operator.ID,
		OperatorName: operator.Username,
		Action:       "node.agent_upgrade",
		TargetType:   "node",
		TargetID:     nodeID,
		DetailJSON:   string(payloadJSON),
		IPAddr:       ipAddr,
	})

	go func() {
		bgCtx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		roots := protocol.BootstrapNodeRequest{AppsRoot: expectedAppsRoot, ModelsRoot: expectedModelsRoot, BenchRoot: expectedBenchRoot}
		s.executeAgentUpgrade(bgCtx, task.ID, nodeID, pkg, sumHex, binSize, arch, snap.AgentVersion, roots, steps)
	}()

	return task, nil
}

func (s *Service) executeAgentUpgrade(
	ctx context.Context,
	taskID, nodeID string,
	pkg agentPackage,
	expectedSHA string,
	binSize int64,
	arch, previousVersion string,
	expectedReq protocol.BootstrapNodeRequest,
	steps []protocol.BootstrapStep,
) {
	setStep := func(idx int, status, detail, msg string) {
		steps[idx].Status = status
		steps[idx].Detail = detail
		_ = s.Store.UpdateTaskProgress(taskID, encodeBootstrapProgress(steps, msg, false))
	}
	failAt := func(idx int, err error) {
		setStep(idx, "failed", err.Error(), err.Error())
		_ = s.Store.FinishTask(taskID, "failed", encodeBootstrapProgress(steps, err.Error(), false), err.Error())
	}

	// Step 1: Push binary & verify on node
	setStep(0, "running", fmt.Sprintf("%s (%s, %.1f MiB)", filepath.Base(pkg.path), arch, float64(binSize)/(1024*1024)), "正在通过 Yamux 隧道推送新版 Agent 并校验…")
	f, err := os.Open(pkg.path)
	if err != nil {
		failAt(0, fmt.Errorf("open binary %s: %w", pkg.path, err))
		return
	}
	restartAt := time.Now().UTC()
	var upgradeResp protocol.SelfUpgradeResponse
	headers := map[string]string{
		"Content-Type":              "application/octet-stream",
		"X-AlcorOps-SHA256":         expectedSHA,
		"X-AlcorOps-Target-Version": pkg.version,
		"X-AlcorOps-Upgrade-ID":     taskID,
	}
	pushCtx, cancelPush := context.WithTimeout(ctx, 60*time.Second)
	pushErr := s.ProxyRaw(pushCtx, nodeID, http.MethodPost, "/agent/v1/self-upgrade", headers, f, &upgradeResp)
	cancelPush()
	_ = f.Close()
	if pushErr != nil {
		failAt(0, fmt.Errorf("tunnel self-upgrade failed: %w", pushErr))
		return
	}
	if !upgradeResp.OK {
		failAt(0, fmt.Errorf("Agent did not accept the staged upgrade"))
		return
	}
	pushDetail := fmt.Sprintf("%s · sha256=%s", filepath.Base(pkg.path), expectedSHA[:12])
	if upgradeResp.BackupPath != "" {
		pushDetail += " · 已备份 .bak"
	}
	setStep(0, "done", pushDetail, "新版 Agent 校验通过并完成原子替换")

	// Step 2: Agent self-restarting via systemd
	setStep(1, "done", "已触发进程重启 (systemd Restart=always)", "旧进程已触发重启，等待新版本重连")

	// Step 3: Wait for fresh heartbeat matching target version and active roots
	setStep(2, "running", nodeID, "等待新版 alcorops-agent 重连并校验心跳版本号与目录…")
	acceptedAt := time.Now()
	confirmDeadline := acceptedAt.Add(35 * time.Second)
	var confirmErr error
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for time.Now().Before(confirmDeadline) {
		snap, connectedAt, ok := s.Hub.ConnectedHeartbeat(nodeID)
		if ok && connectedAt.After(restartAt) && snap.UpgradeID == taskID {
			confirmErr = verifyBootstrapHeartbeat(snap, expectedReq, pkg.version)
			if confirmErr == nil {
				commitCtx, cancel := context.WithDeadline(ctx, confirmDeadline)
				confirmErr = s.ProxyRaw(commitCtx, nodeID, http.MethodPost, "/agent/v1/self-upgrade/commit",
					map[string]string{"X-AlcorOps-Upgrade-ID": taskID}, nil, nil)
				cancel()
				if confirmErr == nil {
					detail := formatVerifiedHeartbeatDetail(snap)
					setStep(2, "done", detail, "新版 Agent 已上线并确认升级")
					_ = s.Store.FinishTask(taskID, "succeeded", encodeBootstrapProgress(steps, "新版 Agent 已上线并确认升级", false), "")
					return
				}
				break
			}
		}
		select {
		case <-ctx.Done():
			failAt(2, ctx.Err())
			return
		case <-ticker.C:
		}
	}

	if confirmErr == nil {
		confirmErr = fmt.Errorf("新版 Agent 未在 35 秒内通过回连验证")
	}
	setStep(2, "running", confirmErr.Error(), "升级未确认，等待节点自动恢复上一版本")
	recoveryDeadline := acceptedAt.Add(protocol.AgentUpgradeRollbackDelay + 20*time.Second)
	for time.Now().Before(recoveryDeadline) {
		snap, connectedAt, ok := s.Hub.ConnectedHeartbeat(nodeID)
		if ok && connectedAt.After(confirmDeadline) && snap.UpgradeID != taskID && snap.AgentVersion == previousVersion {
			failAt(2, fmt.Errorf("%w，节点已恢复到 %s", confirmErr, previousVersion))
			return
		}
		select {
		case <-ctx.Done():
			failAt(2, ctx.Err())
			return
		case <-ticker.C:
		}
	}
	failAt(2, fmt.Errorf("%w，尚未确认上一版本已回连，请检查节点的 systemd 日志", confirmErr))
}
