package store

import (
	"path/filepath"
	"strings"
	"testing"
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
