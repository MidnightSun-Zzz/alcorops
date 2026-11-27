package apps

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/alcorops/alcorops/internal/agent/accel"
	"github.com/alcorops/alcorops/internal/shared/manifest"
	"github.com/alcorops/alcorops/internal/shared/protocol"
)

func TestDiscoverAppsConfigTPSyncAndRollback(t *testing.T) {
	root := t.TempDir()
	appsRoot := filepath.Join(root, "apps")
	modelsRoot := filepath.Join(root, "models")
	appDir := filepath.Join(appsRoot, "vllm-demo")
	if err := os.MkdirAll(filepath.Join(appDir, "instances"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(modelsRoot, "Qwen-Demo"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Simulate macOS AppleDouble junk file that must be ignored
	if err := os.WriteFile(filepath.Join(appsRoot, "._vllm-demo"), []byte("junk"), 0o644); err != nil {
		t.Fatal(err)
	}

	serviceYAML := `
schema_version: 1
id: vllm-demo
name: Qwen Demo (vLLM)
category: llm
runtime: vllm
topology: single
multi_instance: true
accelerator:
  type: dcu
  allocation: env
network:
  mode: host
  port_env: SVC_PORT
  health_path: /health
containers:
  - suffix: ""
    compose_service: app
    role: primary
configurable_envs:
  - { key: SVC_VERSION, label: Version, type: string }
  - { key: SVC_DEVICES, label: Cards, type: devices }
  - { key: SVC_TP_SIZE, label: TP, type: int }
`
	if err := os.WriteFile(filepath.Join(appDir, "service.yaml"), []byte(serviceYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "compose.yaml"), []byte("services:\n  app:\n    image: test:1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env1 := `COMPOSE_PROJECT_NAME=vllm-demo-1
SVC_INSTANCE_ID=1
SVC_VERSION=1.0
SVC_IMAGE=local/vllm:1.0
SVC_PORT=8000
SVC_DEVICES=0,1
SVC_TP_SIZE=2
SVC_API_KEY=secret-token-123
SVC_RESTART_POLICY=unless-stopped
`
	if err := os.WriteFile(filepath.Join(appDir, "instances", "1.env"), []byte(env1), 0o600); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(appsRoot, modelsRoot, nil, accel.NewNoopProber())
	ctx := context.Background()

	discovered, err := mgr.DiscoverApps(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(discovered) != 1 || discovered[0].ID != "vllm-demo" {
		t.Fatalf("unexpected discovered apps: %+v", discovered)
	}
	if discovered[0].Instances[0].EnvMasked["SVC_API_KEY"] != "***" {
		t.Fatalf("expected masked API key, got %q", discovered[0].Instances[0].EnvMasked["SVC_API_KEY"])
	}

	// Update SVC_DEVICES to 4 cards with snapshot=true -> should auto-sync SVC_TP_SIZE=4
	resp, err := mgr.UpdateConfig(ctx, "vllm-demo", "1", protocol.UpdateConfigRequest{
		Updates:  map[string]string{"SVC_DEVICES": "2, 3, 4, 5", "SVC_VERSION": "2.0"},
		Snapshot: true,
		Apply:    false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.SnapshotTag == "" {
		t.Fatal("expected snapshot tag")
	}
	if resp.EnvMasked["SVC_DEVICES"] != "2,3,4,5" || resp.EnvMasked["SVC_TP_SIZE"] != "4" {
		t.Fatalf("expected auto-synced TP=4 and normalized devices, got %+v", resp.EnvMasked)
	}

	// Reject non-whitelisted key
	if _, err := mgr.UpdateConfig(ctx, "vllm-demo", "1", protocol.UpdateConfigRequest{
		Updates: map[string]string{"UNSAFE_RANDOM_KEY": "bad"},
	}); err == nil {
		t.Fatal("expected whitelist error for unknown key")
	}

	// Rollback to saved snapshot
	revs, err := mgr.ListRevisions("vllm-demo")
	if err != nil || len(revs) != 1 {
		t.Fatalf("expected 1 revision, got %d (err=%v)", len(revs), err)
	}
	rbResp, err := mgr.Rollback(ctx, "vllm-demo", protocol.RollbackRequest{Revision: revs[0].Tag})
	if err != nil || !rbResp.OK {
		t.Fatalf("rollback failed: %v", err)
	}
	restoredEnv, err := manifest.LoadEnvFile(filepath.Join(appDir, "instances", "1.env"))
	if err != nil {
		t.Fatal(err)
	}
	if restoredEnv["SVC_DEVICES"] != "0,1" || restoredEnv["SVC_TP_SIZE"] != "2" || restoredEnv["SVC_VERSION"] != "1.0" {
		t.Fatalf("unexpected restored env: %+v", restoredEnv)
	}

	models, err := mgr.ListModels()
	if err != nil || len(models) != 1 || models[0].Name != "Qwen-Demo" {
		t.Fatalf("unexpected models: %+v (err=%v)", models, err)
	}
}
