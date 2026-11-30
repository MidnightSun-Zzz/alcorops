package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alcorops/alcorops/internal/shared/protocol"
)

const testUpgradeID = "0f1c34ac-bd6e-4b74-80fc-1376a61ab0d2"

func TestSelfUpgraderValidationAndAtomicSwap(t *testing.T) {
	dir := t.TempDir()
	exePath := filepath.Join(dir, "alcorops-agent")
	origBytes := []byte("ORIGINAL-AGENT-BINARY-V1")
	if err := os.WriteFile(exePath, origBytes, 0o755); err != nil {
		t.Fatal(err)
	}

	var restarted atomic.Bool
	upgrader := &SelfUpgrader{
		resolveExePath: func() (string, error) { return exePath, nil },
		verifyBinary:   defaultVerifyBinary,
		armRollback: func(_ context.Context, path, id string) error {
			if path != exePath || id != testUpgradeID {
				return fmt.Errorf("unexpected rollback target")
			}
			if cur, _ := os.ReadFile(path); !bytes.Equal(cur, origBytes) {
				return fmt.Errorf("rollback must be armed before replacement")
			}
			return nil
		},
		triggerRestart: func() { restarted.Store(true) },
	}
	router := NewRouterWithUpgrader(nil, nil, upgrader)

	doUpload := func(body []byte, shaHeader string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/agent/v1/self-upgrade", bytes.NewReader(body))
		if shaHeader != "" {
			req.Header.Set("X-AlcorOps-SHA256", shaHeader)
		}
		req.Header.Set("X-AlcorOps-Target-Version", "fixture-target")
		req.Header.Set("X-AlcorOps-Upgrade-ID", testUpgradeID)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	newBytes := []byte("#!/bin/sh\necho fixture-target\n")
	newSum := sha256.Sum256(newBytes)
	newHex := hex.EncodeToString(newSum[:])

	// 1. Missing SHA256 rejected
	if rec := doUpload(newBytes, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when sha256 header missing, got %d (%s)", rec.Code, rec.Body.String())
	}

	// 2. Mismatched SHA256 rejected and active binary untouched
	if rec := doUpload(newBytes, hex.EncodeToString(make([]byte, 32))); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on sha256 mismatch, got %d (%s)", rec.Code, rec.Body.String())
	}
	if cur, _ := os.ReadFile(exePath); !bytes.Equal(cur, origBytes) {
		t.Fatalf("active binary modified after sha256 failure")
	}

	// 3. Probe (-version) failure rejected and active binary untouched
	wrongBinary := []byte("#!/bin/sh\necho fixture-stale\n")
	wrongHash := sha256.Sum256(wrongBinary)
	if rec := doUpload(wrongBinary, hex.EncodeToString(wrongHash[:])); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "fixture-stale") {
		t.Fatalf("expected actual version probe to reject the wrong version, got %d (%s)", rec.Code, rec.Body.String())
	}

	if cur, _ := os.ReadFile(exePath); !bytes.Equal(cur, origBytes) {
		t.Fatalf("active binary modified after probe failure")
	}

	// 4. Valid upgrade succeeds, backs up .bak, replaces active binary, triggers restart
	rec := doUpload(newBytes, newHex)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 on valid self-upgrade, got %d (%s)", rec.Code, rec.Body.String())
	}
	var resp protocol.SelfUpgradeResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || !resp.OK {
		t.Fatalf("unexpected self-upgrade response: %s (err=%v)", rec.Body.String(), err)
	}
	if cur, _ := os.ReadFile(exePath); !bytes.Equal(cur, newBytes) {
		t.Fatalf("expected replaced binary %q, got %q", newBytes, cur)
	}
	if bak, _ := os.ReadFile(exePath + ".bak"); !bytes.Equal(bak, origBytes) {
		t.Fatalf("expected .bak backup %q, got %q", origBytes, bak)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !restarted.Load() {
		time.Sleep(25 * time.Millisecond)
	}
	if !restarted.Load() {
		t.Fatal("expected triggerRestart to run after 202 response")
	}

	commit := func(router http.Handler) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/agent/v1/self-upgrade/commit", nil)
		req.Header.Set("X-AlcorOps-Upgrade-ID", testUpgradeID)
		result := httptest.NewRecorder()
		router.ServeHTTP(result, req)
		return result
	}
	if response := commit(router); response.Code != http.StatusConflict {
		t.Fatalf("old process confirmed upgrade: %d", response.Code)
	}
	newProcess := &SelfUpgrader{resolveExePath: upgrader.resolveExePath, startupUpgrade: testUpgradeID}
	if response := commit(NewRouterWithUpgrader(nil, nil, newProcess)); response.Code != http.StatusNoContent {
		t.Fatalf("new process failed to confirm upgrade: %d", response.Code)
	}
	if _, err := os.Stat(exePath + ".upgrade-pending." + testUpgradeID); !os.IsNotExist(err) {
		t.Fatalf("confirmed upgrade still pending: %v", err)
	}

}

func TestAgentRollbackRestoresOnlyItsPendingUpgrade(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "alcorops-agent")
	pending := exe + ".upgrade-pending." + testUpgradeID
	files := map[string]string{
		exe:                             "new Agent",
		exe + ".bak":                    "previous Agent",
		pending:                         "",
		filepath.Join(dir, "systemctl"): "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$ALCOROPS_TEST_SYSTEMCTL_LOG\"\n",
	}
	for file, content := range files {
		if err := os.WriteFile(file, []byte(content), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	logPath := filepath.Join(dir, "systemctl.log")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ALCOROPS_TEST_SYSTEMCTL_LOG", logPath)
	run := func(marker string) {
		t.Helper()
		cmd := exec.Command("/bin/sh", "-eu", "-c", systemdRollbackScript, "test-rollback", marker, exe)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("rollback script: %v (%s)", err, out)
		}
	}
	run(pending + "-other")
	if cur, _ := os.ReadFile(exe); string(cur) != "new Agent" {
		t.Fatalf("timer for another upgrade replaced the executable")
	}
	run(pending)
	if cur, _ := os.ReadFile(exe); string(cur) != "previous Agent" {
		t.Fatalf("rollback did not restore the previous Agent: %q", cur)
	}
	log, err := os.ReadFile(logPath)
	if err != nil || strings.TrimSpace(string(log)) != "restart alcorops-agent.service" {
		t.Fatalf("rollback did not restart the Agent service: %q (%v)", log, err)
	}
	run(pending)
}

func TestRouterWithoutManagedUpgradeOmitsUpgradeRoutes(t *testing.T) {
	router := NewRouter(nil, nil)
	for _, path := range []string{"/agent/v1/self-upgrade", "/agent/v1/self-upgrade/commit"} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s should not be mounted without managed WSS upgrade: %d", path, rec.Code)
		}
	}
}
