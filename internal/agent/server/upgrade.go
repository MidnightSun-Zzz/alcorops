package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/alcorops/alcorops/internal/shared/protocol"
	"github.com/alcorops/alcorops/internal/shared/version"
	"github.com/google/uuid"
)

// SelfUpgrader handles in-band agent binary replacement over the Yamux tunnel.
type SelfUpgrader struct {
	mu             sync.Mutex
	resolveExePath func() (string, error)
	verifyBinary   func(ctx context.Context, path, targetVersion string) error
	armRollback    func(ctx context.Context, exePath, taskID string) error
	startupUpgrade string
	triggerRestart func()
}

// NewSelfUpgrader returns a SelfUpgrader wired for production execution.
func NewSelfUpgrader() *SelfUpgrader {
	return &SelfUpgrader{
		resolveExePath: defaultResolveExePath,
		verifyBinary:   defaultVerifyBinary,
		armRollback:    armSystemdRollback,
		startupUpgrade: startupUpgradeID(),
		triggerRestart: func() { os.Exit(0) },
	}
}

func defaultResolveExePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		return resolved, nil
	}
	return exe, nil
}

func defaultVerifyBinary(ctx context.Context, path, targetVersion string) error {
	vCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(vCtx, path, "-version").CombinedOutput()
	if err != nil {
		return fmt.Errorf("candidate binary -version check failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	reported := strings.TrimSpace(string(out))
	if reported != targetVersion {
		return fmt.Errorf("candidate Agent reports version %q, expected %q", reported, targetVersion)
	}
	return nil
}

// SupportsManagedUpgrade requires the installed executable and systemd, which restarts it
// and supervises the timeout independently of the candidate process.
func SupportsManagedUpgrade() bool {
	if os.Getenv("INVOCATION_ID") == "" {
		return false
	}
	exe, err := defaultResolveExePath()
	if err != nil || exe != "/usr/local/bin/alcorops-agent" {
		return false
	}
	_, err = exec.LookPath("systemd-run")
	return err == nil
}

func startupUpgradeID() string {
	exe, err := defaultResolveExePath()
	if err != nil {
		return ""
	}
	markers, _ := filepath.Glob(exe + ".upgrade-pending.*")
	for _, marker := range markers {
		id := strings.TrimPrefix(marker, exe+".upgrade-pending.")
		if _, err := uuid.Parse(id); err == nil {
			return id
		}
	}
	return ""
}

func (u *SelfUpgrader) StartupUpgradeID() string {
	return u.startupUpgrade
}

const systemdRollbackScript = `pending=$1
exe=$2
# The timer and the confirmation race to claim the same file. Only one can win.
if mv -f -- "$pending" "$pending.rolling-back" 2>/dev/null; then
  mv -f -- "$exe.bak" "$exe"
  systemctl restart alcorops-agent.service
  rm -f -- "$pending.rolling-back"
fi`

func armSystemdRollback(ctx context.Context, exePath, taskID string) error {
	out, err := exec.CommandContext(ctx, "systemd-run", "--collect",
		"--unit=alcorops-agent-rollback-"+taskID, "--on-active="+protocol.AgentUpgradeRollbackDelay.String(),
		"--timer-property=AccuracySec=1s", "/bin/sh", "-eu", "-c", systemdRollbackScript,
		"alcorops-agent-rollback", exePath+".upgrade-pending."+taskID, exePath).CombinedOutput()
	if err != nil {
		return fmt.Errorf("arm Agent rollback: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (u *SelfUpgrader) HandleUpgradeCommit(w http.ResponseWriter, r *http.Request) {
	u.mu.Lock()
	defer u.mu.Unlock()
	id := r.Header.Get("X-AlcorOps-Upgrade-ID")
	if id == "" || id != u.startupUpgrade {
		writeErr(w, http.StatusConflict, fmt.Errorf("this process did not start from the pending upgrade"))
		return
	}
	exe, err := u.resolveExePath()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	pendingPath := exe + ".upgrade-pending." + id
	if err := os.Remove(pendingPath); err != nil {
		writeErr(w, http.StatusConflict, fmt.Errorf("confirm pending upgrade: %w", err))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func isValidSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func copyFileAtomic(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	tmp := fmt.Sprintf("%s.tmp.%d", dst, os.Getpid())
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(tmp)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(tmp)
		return closeErr
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// HandleSelfUpgrade receives a new agent binary, verifies SHA256 and `-version`,
// backs up the active binary as `.bak`, replaces it atomically, and schedules a restart.
func (u *SelfUpgrader) HandleSelfUpgrade(w http.ResponseWriter, r *http.Request) {
	if !u.mu.TryLock() {
		writeErr(w, http.StatusConflict, fmt.Errorf("self-upgrade already in progress"))
		return
	}
	unlocked := false
	defer func() {
		if !unlocked {
			u.mu.Unlock()
		}
	}()

	expectedSHA := strings.ToLower(strings.TrimSpace(r.Header.Get("X-AlcorOps-SHA256")))
	if !isValidSHA256Hex(expectedSHA) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("valid 64-hex X-AlcorOps-SHA256 header is required"))
		return
	}
	targetVer := strings.TrimSpace(r.Header.Get("X-AlcorOps-Target-Version"))
	taskID := r.Header.Get("X-AlcorOps-Upgrade-ID")
	if _, err := uuid.Parse(taskID); err != nil || targetVer == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("upgrade ID and target version are required"))
		return
	}

	exePath, err := u.resolveExePath()
	if err != nil || strings.TrimSpace(exePath) == "" {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("resolve running agent executable: %v", err))
		return
	}

	markers, err := filepath.Glob(exePath + ".upgrade-pending.*")
	if err != nil || len(markers) != 0 {
		writeErr(w, http.StatusConflict, fmt.Errorf("a previous upgrade is pending confirmation or rollback"))
		return
	}
	pendingPath := exePath + ".upgrade-pending." + taskID

	tmpPath := fmt.Sprintf("%s.new.%d", exePath, os.Getpid())
	tmpFile, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("create staging binary: %w", err))
		return
	}
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	hasher := sha256.New()
	limited := io.LimitReader(r.Body, protocol.MaxAgentUpgradeBytes+1)
	written, copyErr := io.Copy(io.MultiWriter(tmpFile, hasher), limited)
	closeErr := tmpFile.Close()
	if copyErr != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("read binary stream: %w", copyErr))
		return
	}
	if closeErr != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("flush staging binary: %w", closeErr))
		return
	}
	if written == 0 {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("empty binary payload"))
		return
	}
	if written > protocol.MaxAgentUpgradeBytes {
		writeErr(w, http.StatusRequestEntityTooLarge, fmt.Errorf("binary exceeds maximum allowed size (64 MiB)"))
		return
	}

	actualSHA := hex.EncodeToString(hasher.Sum(nil))
	if actualSHA != expectedSHA {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("sha256 mismatch: got %s, want %s", actualSHA, expectedSHA))
		return
	}
	if err := os.Chmod(tmpPath, 0o755); err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("chmod staging binary: %w", err))
		return
	}
	if err := u.verifyBinary(r.Context(), tmpPath, targetVer); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	bakPath := exePath + ".bak"
	if err := copyFileAtomic(exePath, bakPath, 0o755); err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("backup existing agent binary to %s: %w", bakPath, err))
		return
	}
	if err := os.WriteFile(pendingPath, []byte(taskID), 0o600); err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("record pending upgrade: %w", err))
		return
	}
	if err := u.armRollback(r.Context(), exePath, taskID); err != nil {
		_ = os.Remove(pendingPath)
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if err := os.Rename(tmpPath, exePath); err != nil {
		_ = os.Remove(pendingPath)
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("replace agent binary %s: %w", exePath, err))
		return
	}
	cleanupTmp = false

	resp := protocol.SelfUpgradeResponse{
		OK:              true,
		Message:         "binary replaced, restarting",
		PreviousVersion: version.Version,
		TargetVersion:   targetVer,
		BackupPath:      bakPath,
	}
	writeJSON(w, http.StatusAccepted, resp)
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}

	// Delay process exit slightly so the HTTP response finishes flushing over Yamux
	// before systemd restarts the service with the replaced binary.
	unlocked = true
	go func() {
		defer u.mu.Unlock()
		time.Sleep(500 * time.Millisecond)
		log.Printf("self-upgrade applied (target=%s), restarting agent process", targetVer)
		u.triggerRestart()
	}()
}
