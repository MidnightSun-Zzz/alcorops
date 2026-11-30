package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alcorops/alcorops/internal/shared/protocol"
)

func TestStoreWALMigrationsAndCRUD(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	mode, err := st.JournalMode()
	if err != nil {
		t.Fatal(err)
	}
	if strings.ToLower(mode) != "wal" {
		t.Fatalf("expected wal journal mode, got %q", mode)
	}

	created, err := st.EnsureAdminUser("admin", "secret-pass")
	if err != nil || !created {
		t.Fatalf("expected initial admin creation, created=%v err=%v", created, err)
	}
	created2, err := st.EnsureAdminUser("admin", "other")
	if err != nil || created2 {
		t.Fatalf("expected second EnsureAdminUser to be no-op")
	}

	u, err := st.GetUserByUsername("admin")
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyPassword(u.PasswordHash, "secret-pass") {
		t.Fatal("password verification failed")
	}

	node, rawToken, err := st.CreateNode(Node{
		ID:          "scgpu",
		DisplayName: "SCGPU Hygon DCU",
		SSHHost:     "gpu-node-01.internal",
	})
	if err != nil {
		t.Fatal(err)
	}
	if node.ID != "scgpu" || rawToken == "" {
		t.Fatalf("unexpected node creation: %+v", node)
	}
	if _, ok := st.VerifyNodeToken("scgpu", rawToken); !ok {
		t.Fatal("expected valid token verification")
	}
	if _, ok := st.VerifyNodeToken("scgpu", "wrong-token"); ok {
		t.Fatal("expected invalid token rejection")
	}

	if err := st.UpdateNodeHeartbeat("scgpu", "dcu", 8, 65520, "0.1.0"); err != nil {
		t.Fatal(err)
	}
	updatedNode, err := st.GetNode("scgpu")
	if err != nil {
		t.Fatal(err)
	}
	if updatedNode.Status != "online" || updatedNode.GPUCount != 8 || updatedNode.Accelerator != "dcu" {
		t.Fatalf("unexpected node after heartbeat: %+v", updatedNode)
	}

	task, err := st.CreateTask(Task{
		NodeID:     "scgpu",
		AppID:      "vllm-qwen36-35b-a3b",
		InstanceID: "1",
		Action:     "restart",
		OperatorID: u.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.FinishTask(task.ID, "succeeded", `{"ok":true}`, ""); err != nil {
		t.Fatal(err)
	}
	tasks, err := st.ListTasks("scgpu", 10)
	if err != nil || len(tasks) != 1 || tasks[0].Status != "succeeded" {
		t.Fatalf("unexpected tasks: %+v (err=%v)", tasks, err)
	}

	if err := st.WriteAuditLog(AuditLog{
		OperatorID:   u.ID,
		OperatorName: u.Username,
		Action:       "node.add",
		TargetType:   "node",
		TargetID:     "scgpu",
	}); err != nil {
		t.Fatal(err)
	}
	logs, err := st.ListAuditLogs(10)
	if err != nil || len(logs) != 1 {
		t.Fatalf("unexpected audit logs: %+v (err=%v)", logs, err)
	}
}

func TestBenchRunsCRUDAndIdempotentMigration(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "bench.db")
	// Simulate pre-Phase-4 schema without new columns on bench_runs / bench_cases
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	legacySQL := `
CREATE TABLE nodes (id TEXT PRIMARY KEY, display_name TEXT NOT NULL, ssh_host TEXT NOT NULL, ssh_port INTEGER NOT NULL DEFAULT 22, ssh_user TEXT NOT NULL DEFAULT 'root', agent_token_hash TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'offline', accelerator TEXT NOT NULL DEFAULT 'unknown', gpu_count INTEGER NOT NULL DEFAULT 0, gpu_vram_mib INTEGER NOT NULL DEFAULT 0, agent_version TEXT NOT NULL DEFAULT '', apps_root TEXT NOT NULL DEFAULT '/data/ai/apps', bench_root TEXT NOT NULL DEFAULT '/data/ai/bench', models_root TEXT NOT NULL DEFAULT '/data/ai/models', last_seen_at DATETIME, created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP);
CREATE TABLE bench_runs (id TEXT PRIMARY KEY, node_id TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE, app_id TEXT NOT NULL, instance_id TEXT NOT NULL, model_name TEXT NOT NULL, app_version TEXT NOT NULL DEFAULT '', devices TEXT NOT NULL DEFAULT '', tp_size INTEGER NOT NULL DEFAULT 1, preset TEXT NOT NULL DEFAULT 'custom', status TEXT NOT NULL CHECK (status IN ('pending', 'running', 'succeeded', 'failed', 'cancelled')), remote_dir TEXT NOT NULL DEFAULT '', report_md TEXT NOT NULL DEFAULT '', operator_id TEXT NOT NULL DEFAULT '', started_at DATETIME, finished_at DATETIME, created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP);
CREATE TABLE bench_cases (id INTEGER PRIMARY KEY AUTOINCREMENT, run_id TEXT NOT NULL REFERENCES bench_runs(id) ON DELETE CASCADE, case_name TEXT NOT NULL, parallel INTEGER NOT NULL, num_requests INTEGER NOT NULL, in_tokens INTEGER NOT NULL, out_tokens INTEGER NOT NULL, success INTEGER NOT NULL DEFAULT 0, failed INTEGER NOT NULL DEFAULT 0, qps REAL NOT NULL DEFAULT 0, out_tok_s REAL NOT NULL DEFAULT 0, ttft_avg_s REAL NOT NULL DEFAULT 0, ttft_p95_s REAL NOT NULL DEFAULT 0, tpot_avg_s REAL NOT NULL DEFAULT 0, latency_avg_s REAL NOT NULL DEFAULT 0);
`
	if _, err := rawDB.Exec(legacySQL); err != nil {
		t.Fatal(err)
	}
	_ = rawDB.Close()

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open on legacy schema failed: %v", err)
	}
	defer st.Close()

	if _, _, err := st.CreateNode(Node{ID: "scgpu", SSHHost: "127.0.0.1"}); err != nil {
		t.Fatal(err)
	}

	if err := st.CreateBenchRun(BenchRun{
		ID:         "run-a",
		NodeID:     "scgpu",
		AppID:      "vllm-qwen",
		InstanceID: "1",
		ModelName:  "Qwen",
		Endpoint:   "http://127.0.0.1:8000/v1/chat/completions",
		Devices:    "0,1",
		TPSize:     2,
		Preset:     "smoke",
		Status:     "running",
		OperatorID: "op-1",
	}); err != nil {
		t.Fatalf("CreateBenchRun run-a failed: %v", err)
	}

	if err := st.UpsertBenchCase(protocol.BenchCaseResult{
		RunID: "run-a", CaseName: "c1-p1-in64-out32", Parallel: 1, NumRequests: 4, InTokens: 64, OutTokens: 32,
		Success: 4, QPS: 2.5, OutTokS: 80, TotalTokS: 200, TTFTAvgS: 0.1, TTFTP50S: 0.09, TTFTP95S: 0.12, TTFTP99S: 0.13,
		TPOTAvgS: 0.01, TPOTP95S: 0.012, LatencyAvgS: 0.4, LatencyP95S: 0.45,
	}); err != nil {
		t.Fatalf("UpsertBenchCase failed: %v", err)
	}

	fin := time.Now().UTC()
	if err := st.CompleteBenchRun(
		"run-a", "succeeded", "", "# Report A",
		`{"sample_count":3,"peak_util_pct":88.5,"target_devices":[0,1]}`,
		`[{"ts":1000,"accelerator":"dcu","cards":[{"index":0,"util_pct":88.5}]}]`,
		[]protocol.BenchCaseResult{{
			CaseName: "c1-p1-in64-out32", Parallel: 1, NumRequests: 4, InTokens: 64, OutTokens: 32,
			Success: 4, QPS: 2.6, OutTokS: 83.2, TotalTokS: 210, TTFTAvgS: 0.095, TTFTP50S: 0.09, TTFTP95S: 0.11, TTFTP99S: 0.12,
			TPOTAvgS: 0.01, TPOTP95S: 0.011, LatencyAvgS: 0.38, LatencyP95S: 0.42,
		}},
		&fin,
	); err != nil {
		t.Fatalf("CompleteBenchRun failed: %v", err)
	}

	if err := st.CreateBenchRun(BenchRun{
		ID: "run-b", NodeID: "scgpu", AppID: "sglang-qwen", InstanceID: "1", ModelName: "Qwen", Status: "running",
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.FailStaleBenchRuns(); err != nil {
		t.Fatal(err)
	}

	runB, err := st.GetBenchRun("run-b")
	if err != nil || runB.Status != "failed" {
		t.Fatalf("expected run-b marked failed, got %+v (err=%v)", runB, err)
	}

	list, err := st.ListBenchRuns(BenchRunFilter{NodeID: "scgpu", Limit: 10})
	if err != nil || len(list) != 2 {
		t.Fatalf("ListBenchRuns expected 2, got %d (err=%v)", len(list), err)
	}

	compared, err := st.GetBenchRunsByIDs([]string{"run-b", "run-a"})
	if err != nil || len(compared) != 2 || compared[0].ID != "run-b" || compared[1].ID != "run-a" {
		t.Fatalf("GetBenchRunsByIDs order mismatch: %+v (err=%v)", compared, err)
	}
	if compared[1].HardwareSummary == nil || len(compared[1].HardwareSamples) != 1 || len(compared[1].Cases) != 1 {
		t.Fatalf("expected full hardware & cases on run-a detail: %+v", compared[1])
	}
}

func TestUpdateUserProtectsLastActiveAdmin(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "users.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if _, err := st.EnsureAdminUser("admin1", "pass-1234"); err != nil {
		t.Fatal(err)
	}
	admin1, err := st.GetUserByUsername("admin1")
	if err != nil {
		t.Fatal(err)
	}

	opRole := "operator"
	disabledTrue := true
	disabledFalse := false

	// Cannot demote or disable the only active admin
	if _, err := st.UpdateUser(admin1.ID, &opRole, nil, nil); err == nil {
		t.Fatal("expected error demoting last active admin")
	}
	if _, err := st.UpdateUser(admin1.ID, nil, &disabledTrue, nil); err == nil {
		t.Fatal("expected error disabling last active admin")
	}

	// Create second active admin
	admin2, err := st.CreateUser("admin2", "pass-1234", "admin")
	if err != nil {
		t.Fatal(err)
	}

	// Now demoting admin1 succeeds
	if _, err := st.UpdateUser(admin1.ID, &opRole, nil, nil); err != nil {
		t.Fatalf("expected demoting admin1 with another active admin to succeed, got: %v", err)
	}

	// Now admin2 is the last active admin -> cannot disable
	if _, err := st.UpdateUser(admin2.ID, nil, &disabledTrue, nil); err == nil {
		t.Fatal("expected error disabling remaining active admin")
	}

	// Re-promote admin1, then disable admin1, then verify admin2 still cannot be disabled
	admRole := "admin"
	if _, err := st.UpdateUser(admin1.ID, &admRole, &disabledFalse, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateUser(admin1.ID, nil, &disabledTrue, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateUser(admin2.ID, nil, &disabledTrue, nil); err == nil {
		t.Fatal("expected error disabling admin2 when admin1 is disabled")
	}
}

func TestChangePassword(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "pwd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	u, err := st.CreateUser("alice", "old-pass-1", "operator")
	if err != nil {
		t.Fatal(err)
	}

	if err := st.ChangePassword(u.ID, "wrong-old", "new-pass-2"); err == nil {
		t.Fatal("expected error with wrong current password")
	}
	if err := st.ChangePassword(u.ID, "old-pass-1", "123"); err == nil {
		t.Fatal("expected error with short new password")
	}
	if err := st.ChangePassword(u.ID, "old-pass-1", "new-pass-2"); err != nil {
		t.Fatalf("ChangePassword failed: %v", err)
	}

	updated, err := st.GetUserByID(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if VerifyPassword(updated.PasswordHash, "old-pass-1") {
		t.Fatal("old password should no longer verify")
	}
	if !VerifyPassword(updated.PasswordHash, "new-pass-2") {
		t.Fatal("new password should verify")
	}
}

func TestFailStaleTasks(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if _, _, err := st.CreateNode(Node{ID: "n1", SSHHost: "127.0.0.1"}); err != nil {
		t.Fatal(err)
	}
	tRun, err := st.CreateTask(Task{NodeID: "n1", Action: "start", Status: "running"})
	if err != nil {
		t.Fatal(err)
	}
	tPend, err := st.CreateTask(Task{NodeID: "n1", Action: "bootstrap", Status: "pending"})
	if err != nil {
		t.Fatal(err)
	}
	tDone, err := st.CreateTask(Task{NodeID: "n1", Action: "stop", Status: "running"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.FinishTask(tDone.ID, "succeeded", `{"ok":true}`, ""); err != nil {
		t.Fatal(err)
	}

	if err := st.FailStaleTasks(); err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{tRun.ID, tPend.ID} {
		got, err := st.GetTask(id)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != "failed" || got.FinishedAt == nil || got.ErrorMsg == "" {
			t.Fatalf("expected stale task %s marked failed with finished_at, got %+v", id, got)
		}
	}
	gotDone, err := st.GetTask(tDone.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotDone.Status != "succeeded" {
		t.Fatalf("expected succeeded task untouched, got %+v", gotDone)
	}
}

func TestNodeJumpColumnsMigrationCRUDAndAgentTaskReservation(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy-nodes.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	// Create a node, check jump fields create/patch/clear cleanly
	created, _, err := st.CreateNode(Node{
		ID:       "scgpu",
		SSHHost:  "192.0.2.50",
		SSHPort:  22,
		SSHUser:  "root",
		JumpHost: "bastion.example.test",
		JumpPort: 2222,
		JumpUser: "ops",
	})
	if err != nil {
		t.Fatal(err)
	}
	if created.JumpHost != "bastion.example.test" || created.JumpPort != 2222 || created.JumpUser != "ops" {
		t.Fatalf("unexpected jump metadata after CreateNode: %+v", created)
	}

	// Patch jump host to empty clears it while preserving ssh_host
	empty := ""
	newPort := 22
	updated, err := st.PatchNodeMeta("scgpu", NodeMetaPatch{
		JumpHost: &empty,
		JumpPort: &newPort,
		JumpUser: &empty,
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.JumpHost != "" || updated.JumpUser != "" || updated.JumpPort != 22 {
		t.Fatalf("expected jump metadata cleared, got %+v", updated)
	}

	actions := []string{"bootstrap", "agent_upgrade", "agent_reinstall", "agent_uninstall"}
	results := make(chan error, len(actions))
	for _, action := range actions {
		go func() {
			_, err := st.CreateNodeAgentTask(Task{NodeID: created.ID, Action: action})
			results <- err
		}()
	}
	reserved := 0
	for range actions {
		switch err := <-results; {
		case err == nil:
			reserved++
		case errors.Is(err, ErrNodeAgentTaskRunning):
		default:
			t.Fatal(err)
		}
	}
	if reserved != 1 {
		t.Fatalf("expected one reservation, got %d", reserved)
	}
	tasks, err := st.ListTasks(created.ID, 10)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("expected one active task: %v, %v", tasks, err)
	}
	if err := st.FinishTask(tasks[0].ID, "succeeded", "{}", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateNodeAgentTask(Task{NodeID: created.ID, Action: "bootstrap"}); err != nil {
		t.Fatalf("finished task did not release reservation: %v", err)
	}
	_ = st.Close()

	// Re-open existing DB to exercise idempotent ensureNodeColumns on non-empty DB
	st2, err := Open(dbPath)
	if err != nil {
		t.Fatalf("reopen DB failed: %v", err)
	}
	defer st2.Close()
	reloaded, err := st2.GetNode("scgpu")
	if err != nil || reloaded.SSHHost != "192.0.2.50" {
		t.Fatalf("unexpected node after reopen: %+v (err=%v)", reloaded, err)
	}
}
