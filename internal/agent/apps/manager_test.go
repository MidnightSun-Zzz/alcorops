package apps

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	dockerclient "github.com/docker/docker/client"

	"github.com/alcorops/alcorops/internal/agent/accel"
	agentdocker "github.com/alcorops/alcorops/internal/agent/docker"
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

func TestUpdateAppSettingsMultiInstanceValidation(t *testing.T) {
	root := t.TempDir()
	appsRoot := filepath.Join(root, "apps")
	appDir := filepath.Join(appsRoot, "bge-m3")
	if err := os.MkdirAll(filepath.Join(appDir, "instances"), 0o755); err != nil {
		t.Fatal(err)
	}

	serviceYAML := `# Primary embedding service
schema_version: 1
id: bge-m3
name: BGE-M3
category: embedding
runtime: vllm
topology: single
multi_instance: false
network:
  mode: bridge
  port_env: SVC_PORT
`
	if err := os.WriteFile(filepath.Join(appDir, "service.yaml"), []byte(serviceYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "instances", "1.env"), []byte("COMPOSE_PROJECT_NAME=bge-m3\nSVC_INSTANCE_ID=1\nSVC_PORT=8001\nSVC_RESTART_POLICY=unless-stopped\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Missing ${COMPOSE_PROJECT_NAME} / hardcoded container_name -> rejected
	badCompose := `services:
  app:
    image: test:1
    container_name: bge-m3-fixed
    ports:
      - "${SVC_PORT}:8000"
`
	if err := os.WriteFile(filepath.Join(appDir, "compose.yaml"), []byte(badCompose), 0o644); err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(appsRoot, filepath.Join(root, "models"), nil, accel.NewNoopProber())
	ctx := context.Background()
	tr := true
	if _, err := mgr.UpdateAppSettings(ctx, "bge-m3", protocol.UpdateAppSettingsRequest{MultiInstance: &tr}); err == nil {
		t.Fatal("expected rejection for unparameterized compose.yaml")
	}

	// 2. Missing ${SVC_PORT} -> rejected
	noPortCompose := `services:
  app:
    image: test:1
    container_name: ${COMPOSE_PROJECT_NAME}
    ports:
      - "8001:8000"
`
	if err := os.WriteFile(filepath.Join(appDir, "compose.yaml"), []byte(noPortCompose), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.UpdateAppSettings(ctx, "bge-m3", protocol.UpdateAppSettingsRequest{MultiInstance: &tr}); err == nil {
		t.Fatal("expected rejection when SVC_PORT is hardcoded")
	}

	// 3. Valid parameterized compose.yaml -> succeeds and preserves comment
	goodCompose := `services:
  app:
    image: test:1
    container_name: ${COMPOSE_PROJECT_NAME}
    ports:
      - "${SVC_PORT}:8000"
`
	if err := os.WriteFile(filepath.Join(appDir, "compose.yaml"), []byte(goodCompose), 0o644); err != nil {
		t.Fatal(err)
	}
	resp, err := mgr.UpdateAppSettings(ctx, "bge-m3", protocol.UpdateAppSettingsRequest{MultiInstance: &tr})
	if err != nil || !resp.MultiInstance {
		t.Fatalf("expected multi_instance=true to succeed, got resp=%+v err=%v", resp, err)
	}
	updatedRaw, err := os.ReadFile(filepath.Join(appDir, "service.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(updatedRaw), "# Primary embedding service") {
		t.Fatalf("expected YAML comment preserved, got:\n%s", string(updatedRaw))
	}

	// 4. Cannot disable multi_instance when >1 instances exist
	if err := os.WriteFile(filepath.Join(appDir, "instances", "2.env"), []byte("COMPOSE_PROJECT_NAME=bge-m3-2\nSVC_INSTANCE_ID=2\nSVC_PORT=8002\nSVC_RESTART_POLICY=unless-stopped\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fl := false
	if _, err := mgr.UpdateAppSettings(ctx, "bge-m3", protocol.UpdateAppSettingsRequest{MultiInstance: &fl}); err == nil {
		t.Fatal("expected error disabling multi_instance while 2 instances exist")
	}
}

func TestResolveCardConflictsAndLegacyProtection(t *testing.T) {
	inst := &InstanceSpec{
		AppID:      "new-llm",
		InstanceID: "1",
		Project:    "new-llm-1",
		Manifest:   &manifest.ServiceManifest{ID: "new-llm"},
		Env:        map[string]string{"SVC_DEVICES": "0,1"},
	}

	makeContainer := func(name string, managed bool, appID, instID, devices string) types.ContainerJSON {
		labels := map[string]string{
			"alcorops.devices": devices,
		}
		if managed {
			labels["alcorops.managed"] = "true"
			labels["alcorops.app.id"] = appID
			labels["alcorops.instance.id"] = instID
		}
		return types.ContainerJSON{
			ContainerJSONBase: &types.ContainerJSONBase{
				Name:  "/" + name,
				State: &types.ContainerState{Status: "running"},
			},
			Config: &container.Config{Labels: labels},
		}
	}

	// Case 1: Managed conflict with stopConflicts=false -> reports conflict, stops nothing
	managedMap := map[string]types.ContainerJSON{
		"bge-m3": makeContainer("bge-m3", true, "bge-m3", "1", "0"),
	}
	stoppedCalls := 0
	conflicts, stopped, err := resolveCardConflicts(
		context.Background(),
		inst,
		false,
		func(context.Context) (map[string]types.ContainerJSON, error) { return managedMap, nil },
		func(context.Context, string, string, protocol.ActionRequest) (protocol.ActionResponse, error) {
			stoppedCalls++
			return protocol.ActionResponse{OK: true}, nil
		},
	)
	if err != nil || len(conflicts) != 1 || len(stopped) != 0 || stoppedCalls != 0 {
		t.Fatalf("unexpected case 1: conflicts=%+v stopped=%v calls=%d err=%v", conflicts, stopped, stoppedCalls, err)
	}

	// Case 2: Managed conflict with stopConflicts=true -> stops managed instance
	conflicts, stopped, err = resolveCardConflicts(
		context.Background(),
		inst,
		true,
		func(context.Context) (map[string]types.ContainerJSON, error) { return managedMap, nil },
		func(_ context.Context, a, i string, _ protocol.ActionRequest) (protocol.ActionResponse, error) {
			stoppedCalls++
			if a != "bge-m3" || i != "1" {
				t.Fatalf("unexpected stop target %s#%s", a, i)
			}
			return protocol.ActionResponse{OK: true}, nil
		},
	)
	if err != nil || len(conflicts) != 1 || len(stopped) != 1 || stopped[0] != "bge-m3#1" || stoppedCalls != 1 {
		t.Fatalf("unexpected case 2: conflicts=%+v stopped=%v calls=%d err=%v", conflicts, stopped, stoppedCalls, err)
	}

	// Case 3: Mixed legacy + managed conflict with stopConflicts=true -> refuses and stops ZERO containers
	mixedMap := map[string]types.ContainerJSON{
		"bge-m3":         makeContainer("bge-m3", true, "bge-m3", "1", "0"),
		"legacy-asr-svc": makeContainer("legacy-asr-svc", false, "", "", "1"),
	}
	stoppedCalls = 0
	conflicts, stopped, err = resolveCardConflicts(
		context.Background(),
		inst,
		true,
		func(context.Context) (map[string]types.ContainerJSON, error) { return mixedMap, nil },
		func(context.Context, string, string, protocol.ActionRequest) (protocol.ActionResponse, error) {
			stoppedCalls++
			return protocol.ActionResponse{OK: true}, nil
		},
	)
	if err == nil || !strings.Contains(err.Error(), "legacy-asr-svc") || stoppedCalls != 0 || len(stopped) != 0 || len(conflicts) != 2 {
		t.Fatalf("expected legacy protection refusal with 0 stops, got err=%v calls=%d conflicts=%+v", err, stoppedCalls, conflicts)
	}
}

func TestDeployAppMultiInstanceAndAtomicCleanup(t *testing.T) {
	root := t.TempDir()
	appsRoot := filepath.Join(root, "apps")
	modelsRoot := filepath.Join(root, "models")
	modelDir := filepath.Join(modelsRoot, "Qwen-Test")
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		t.Fatal(err)
	}

	serviceYAML := `schema_version: 1
id: qwen-test
name: Qwen Test
category: llm
runtime: vllm
topology: single
multi_instance: true
network:
  mode: host
  port_env: SVC_PORT
`
	composeYAML := `services:
  app:
    image: ${SVC_IMAGE}
    pull_policy: never
    container_name: ${COMPOSE_PROJECT_NAME}
    environment:
      PORT: "${SVC_PORT}"
`
	mgr := NewManager(appsRoot, modelsRoot, nil, accel.NewNoopProber())
	ctx := context.Background()

	// 1. Missing model dir should fail offline validation and atomically remove appDir
	_, err := mgr.DeployApp(ctx, protocol.DeployAppRequest{
		AppID:       "bad-app",
		AppName:     "Bad App",
		ServiceYAML: serviceYAML,
		ComposeYAML: composeYAML,
		Env: map[string]string{
			"SVC_IMAGE":          "local/test:1",
			"SVC_PORT":           "8100",
			"SVC_MODEL_HOST_DIR": filepath.Join(modelsRoot, "DoesNotExist"),
		},
	})
	if err == nil {
		t.Fatal("expected validation failure for missing SVC_MODEL_HOST_DIR")
	}
	if _, statErr := os.Stat(filepath.Join(appsRoot, "bad-app")); !os.IsNotExist(statErr) {
		t.Fatalf("expected atomic cleanup of failed deploy dir, stat err=%v", statErr)
	}

	// 2. Valid multi-instance deploy (requires docker compose CLI for config --quiet)
	if _, lookErr := exec.LookPath("docker"); lookErr != nil {
		t.Skip("docker CLI not installed; skipping compose config --quiet positive deploy test")
	}
	if out, cerr := exec.Command("docker", "compose", "version").CombinedOutput(); cerr != nil {
		t.Skipf("docker compose plugin unavailable (%s); skipping positive deploy test", strings.TrimSpace(string(out)))
	}

	resp, err := mgr.DeployApp(ctx, protocol.DeployAppRequest{
		AppID:       "qwen-test",
		AppName:     "Qwen Test",
		ServiceYAML: serviceYAML,
		ComposeYAML: composeYAML,
		Instances: []map[string]string{
			{
				"SVC_INSTANCE_ID":    "1",
				"SVC_IMAGE":          "local/test:1",
				"SVC_PORT":           "8101",
				"SVC_DEVICES":        "0,1",
				"SVC_TP_SIZE":        "2",
				"SVC_MODEL_HOST_DIR": modelDir,
			},
			{
				"SVC_INSTANCE_ID":    "2",
				"SVC_IMAGE":          "local/test:1",
				"SVC_PORT":           "8102",
				"SVC_DEVICES":        "2,3",
				"SVC_TP_SIZE":        "2",
				"SVC_MODEL_HOST_DIR": modelDir,
			},
		},
	})
	if err != nil || !resp.OK {
		t.Fatalf("expected multi-instance deploy to succeed, got resp=%+v err=%v", resp, err)
	}
	for _, p := range []string{
		filepath.Join(appsRoot, "qwen-test", "instances", "1.env"),
		filepath.Join(appsRoot, "qwen-test", "instances", "2.env"),
	} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatalf("missing instance env %s: %v", p, err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("expected 0600 mode on %s, got %o", p, info.Mode().Perm())
		}
	}
}

func TestStoppedContainerDrifted(t *testing.T) {
	inst := &InstanceSpec{
		AppID:      "sglang-demo",
		InstanceID: "1",
		Project:    "sglang-demo-1",
		Manifest:   &manifest.ServiceManifest{ID: "sglang-demo"},
		Env: map[string]string{
			"SVC_DEVICES": "2,3",
			"SVC_PORT":    "30010",
			"SVC_VERSION": "1.0.0",
			"SVC_IMAGE":   "local/sglang:1.0",
		},
	}

	makeStopped := func(managed bool, devices, port, ver, img string) *types.ContainerJSON {
		labels := map[string]string{
			"alcorops.devices":         devices,
			"alcorops.port":            port,
			"alcorops.service.version": ver,
		}
		if managed {
			labels["alcorops.managed"] = "true"
		}
		return &types.ContainerJSON{
			ContainerJSONBase: &types.ContainerJSONBase{
				State: &types.ContainerState{Status: "exited"},
			},
			Config: &container.Config{
				Image:  img,
				Labels: labels,
			},
		}
	}

	if stoppedContainerDrifted(inst, makeStopped(true, "2,3", "30010", "1.0.0", "local/sglang:1.0")) {
		t.Fatal("expected no drift when stopped container matches .env")
	}
	if !stoppedContainerDrifted(inst, makeStopped(true, "2,3,4,5", "30000", "1.0.0", "local/sglang:1.0")) {
		t.Fatal("expected drift when stopped managed container has old devices/port")
	}
	if !stoppedContainerDrifted(inst, makeStopped(true, "2,3", "30010", "1.0.0", "local/sglang:0.9")) {
		t.Fatal("expected drift when stopped managed container has old image")
	}
	if stoppedContainerDrifted(inst, makeStopped(false, "2,3,4,5", "30000", "1.0.0", "local/sglang:1.0")) {
		t.Fatal("expected legacy unmanaged container not to trigger managed drift recreate")
	}
}

func TestRollbackStopsRemovedInstancesBeforeDeletingEnv(t *testing.T) {
	root := t.TempDir()
	appsRoot := filepath.Join(root, "apps")
	modelsRoot := filepath.Join(root, "models")
	appDir := filepath.Join(appsRoot, "vllm-rb")
	if err := os.MkdirAll(filepath.Join(appDir, "instances"), 0o755); err != nil {
		t.Fatal(err)
	}

	serviceYAML := `id: vllm-rb
name: vLLM Rollback
category: llm
runtime: vllm
multi_instance: true
accelerator:
  type: dcu
network:
  port_env: SVC_PORT
configurable_envs:
  - key: SVC_PORT
    label: Port
    type: number
  - key: SVC_VERSION
    label: Version
    type: string
`
	composeYAML := `services:
  app:
    container_name: ${COMPOSE_PROJECT_NAME}
    image: ${SVC_IMAGE}
    ports:
      - "${SVC_PORT}:8000"
`
	if err := os.WriteFile(filepath.Join(appDir, "service.yaml"), []byte(serviceYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "compose.yaml"), []byte(composeYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	inst1Env := "COMPOSE_PROJECT_NAME=vllm-rb-1\nSVC_INSTANCE_ID=1\nSVC_IMAGE=local/vllm:v1\nSVC_VERSION=v1\nSVC_PORT=8001\nSVC_RESTART_POLICY=unless-stopped\n"
	if err := os.WriteFile(filepath.Join(appDir, "instances", "1.env"), []byte(inst1Env), 0o600); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(appsRoot, modelsRoot, nil, accel.NewNoopProber())
	snap1, err := mgr.SaveRevision(appDir, "v1")
	if err != nil {
		t.Fatalf("SaveRevision failed: %v", err)
	}

	// Scale out to a second instance
	inst2Path := filepath.Join(appDir, "instances", "2.env")
	inst2Env := "COMPOSE_PROJECT_NAME=vllm-rb-2\nSVC_INSTANCE_ID=2\nSVC_IMAGE=local/vllm:v1\nSVC_VERSION=v1\nSVC_PORT=8002\nSVC_RESTART_POLICY=unless-stopped\n"
	if err := os.WriteFile(inst2Path, []byte(inst2Env), 0o600); err != nil {
		t.Fatal(err)
	}

	// Case 1: If stopping the removed instance fails, rollback aborts and leaves both .env files intact
	mgr.stopFn = func(_ context.Context, appID, instID string, req protocol.ActionRequest) (protocol.ActionResponse, error) {
		return protocol.ActionResponse{}, fmt.Errorf("mock stop failure on %s#%s", appID, instID)
	}
	if _, err := mgr.Rollback(context.Background(), "vllm-rb", protocol.RollbackRequest{Revision: snap1}); err == nil {
		t.Fatal("expected rollback error when stopping removed instance fails")
	}
	if _, err := os.Stat(inst2Path); err != nil {
		t.Fatalf("expected 2.env preserved when stop fails before mutation: %v", err)
	}

	// Case 2: Successful stop sees 2.env still on disk during stopFn, then removes 2.env and recreates instance 1
	var stopped []string
	var recreated []string
	mgr.stopFn = func(_ context.Context, appID, instID string, req protocol.ActionRequest) (protocol.ActionResponse, error) {
		if !req.Remove {
			t.Fatalf("expected Remove=true when stopping removed instance %s#%s", appID, instID)
		}
		if _, err := os.Stat(inst2Path); err != nil {
			t.Fatalf("expected 2.env to still exist on disk when stopFn executes: %v", err)
		}
		stopped = append(stopped, appID+"#"+instID)
		return protocol.ActionResponse{OK: true}, nil
	}
	mgr.recreateFn = func(_ context.Context, appID, instID string, _ protocol.ActionRequest) (protocol.ActionResponse, error) {
		recreated = append(recreated, appID+"#"+instID)
		return protocol.ActionResponse{OK: true}, nil
	}

	resp, err := mgr.Rollback(context.Background(), "vllm-rb", protocol.RollbackRequest{Revision: snap1})
	if err != nil || !resp.OK {
		t.Fatalf("expected rollback to succeed, got resp=%+v err=%v", resp, err)
	}
	if len(stopped) != 1 || stopped[0] != "vllm-rb#2" {
		t.Fatalf("expected vllm-rb#2 stopped, got %v", stopped)
	}
	if len(recreated) != 1 || recreated[0] != "vllm-rb#1" {
		t.Fatalf("expected only vllm-rb#1 recreated, got %v", recreated)
	}
	if _, err := os.Stat(inst2Path); !os.IsNotExist(err) {
		t.Fatalf("expected 2.env removed after rollback, stat err=%v", err)
	}
}

func TestUpdateConfigSnapshotEnvMasked(t *testing.T) {
	root := t.TempDir()
	appsRoot := filepath.Join(root, "apps")
	appDir := filepath.Join(appsRoot, "cfg-app")
	if err := os.MkdirAll(filepath.Join(appDir, "instances"), 0o755); err != nil {
		t.Fatal(err)
	}
	serviceYAML := `id: cfg-app
name: Config App
category: llm
runtime: vllm
configurable_envs:
  - key: SVC_PORT
    label: Port
    type: number
`
	if err := os.WriteFile(filepath.Join(appDir, "service.yaml"), []byte(serviceYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "compose.yaml"), []byte("services:\n  app:\n    image: x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "instances", "1.env"), []byte("COMPOSE_PROJECT_NAME=cfg-app\nSVC_INSTANCE_ID=1\nSVC_PORT=8000\nSVC_VERSION=v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(appsRoot, filepath.Join(root, "models"), nil, accel.NewNoopProber())
	resp, err := mgr.UpdateConfig(context.Background(), "cfg-app", "1", protocol.UpdateConfigRequest{
		Updates:  map[string]string{"SVC_PORT": "8009"},
		Snapshot: true,
	})
	if err != nil {
		t.Fatalf("UpdateConfig failed: %v", err)
	}
	if resp.SnapshotTag == "" {
		t.Fatal("expected SnapshotTag to be populated")
	}
	if resp.SnapshotEnvMasked["SVC_PORT"] != "8000" {
		t.Fatalf("expected SnapshotEnvMasked SVC_PORT=8000 (pre-update), got %q", resp.SnapshotEnvMasked["SVC_PORT"])
	}
	if resp.EnvMasked["SVC_PORT"] != "8009" {
		t.Fatalf("expected EnvMasked SVC_PORT=8009 (post-update), got %q", resp.EnvMasked["SVC_PORT"])
	}
}

func TestCollectHeartbeat(t *testing.T) {
	root := t.TempDir()
	appsRoot := filepath.Join(root, "apps")
	appDir := filepath.Join(appsRoot, "hb-app")
	if err := os.MkdirAll(filepath.Join(appDir, "instances"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "service.yaml"), []byte("id: hb-app\nname: HB App\ncategory: llm\nruntime: vllm\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "instances", "1.env"), []byte("COMPOSE_PROJECT_NAME=hb-app\nSVC_INSTANCE_ID=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(appsRoot, filepath.Join(root, "models"), nil, accel.NewNoopProber())
	hw, appList, hwErr, appErr := mgr.CollectHeartbeat(context.Background())
	if hwErr != nil || appErr != nil {
		t.Fatalf("CollectHeartbeat errors: hwErr=%v appErr=%v", hwErr, appErr)
	}
	if hw.Accelerator == "" {
		t.Fatalf("expected non-empty accelerator in hardware snapshot: %+v", hw)
	}
	if len(appList) != 1 || appList[0].ID != "hb-app" {
		t.Fatalf("unexpected app list: %+v", appList)
	}
}

func hasDockerComposeCLI() bool {
	if _, err := exec.LookPath("docker"); err != nil {
		return false
	}
	return exec.Command("docker", "compose", "version").Run() == nil
}

func TestPreflightDeployDetectsConflictsAndErrors(t *testing.T) {
	root := t.TempDir()
	appsRoot := filepath.Join(root, "apps")
	modelsRoot := filepath.Join(root, "models")
	modelDir := filepath.Join(modelsRoot, "Qwen3")
	if err := os.MkdirAll(appsRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		t.Fatal(err)
	}

	serviceYAML := `id: pf-app
name: Preflight App
category: llm
runtime: vllm
multi_instance: true
accelerator:
  type: dcu
network:
  port_env: SVC_PORT
configurable_envs:
  - key: SVC_PORT
    label: Port
    type: port
  - key: SVC_DEVICES
    label: Devices
    type: device_list
`
	composeYAML := `services:
  app:
    container_name: ${COMPOSE_PROJECT_NAME}
    image: ${SVC_IMAGE}
    ports:
      - "${SVC_PORT}:8000"
`

	mgr := NewManager(appsRoot, modelsRoot, nil, accel.NewNoopProber())
	mgr.portInUseFn = func(p string) bool { return p == "8099" }
	mgr.inspectAllFn = func(context.Context) (map[string]types.ContainerJSON, error) {
		return map[string]types.ContainerJSON{
			"legacy-busy": {
				ContainerJSONBase: &types.ContainerJSONBase{
					Name:  "/legacy-busy",
					State: &types.ContainerState{Status: "running"},
				},
				Config: &container.Config{
					Env:    []string{"HIP_VISIBLE_DEVICES=1"},
					Labels: map[string]string{},
				},
			},
			"managed-other": {
				ContainerJSONBase: &types.ContainerJSONBase{
					Name:  "/managed-other",
					State: &types.ContainerState{Status: "running"},
				},
				Config: &container.Config{
					Env: []string{"HIP_VISIBLE_DEVICES=0"},
					Labels: map[string]string{
						"alcorops.managed":     "true",
						"alcorops.app.id":      "other-app",
						"alcorops.instance.id": "1",
						"alcorops.port":        "8088",
					},
				},
			},
		}, nil
	}

	// 1. Detects host port occupied, duplicate inter-instance port, missing model dir, and legacy conflict under StopConflicts
	badResp := mgr.PreflightDeploy(context.Background(), protocol.DeployAppRequest{
		AppID:         "pf-app",
		AppName:       "PF App",
		ServiceYAML:   serviceYAML,
		ComposeYAML:   composeYAML,
		StopConflicts: true,
		Instances: []map[string]string{
			{
				"SVC_INSTANCE_ID":    "1",
				"SVC_IMAGE":          "local/vllm:1",
				"SVC_PORT":           "8099",
				"SVC_DEVICES":        "0",
				"SVC_MODEL_HOST_DIR": filepath.Join(modelsRoot, "MissingModel"),
			},
			{
				"SVC_INSTANCE_ID":    "2",
				"SVC_IMAGE":          "local/vllm:1",
				"SVC_PORT":           "8088",
				"SVC_DEVICES":        "1",
				"SVC_MODEL_HOST_DIR": modelDir,
			},
		},
	})
	if badResp.OK || len(badResp.Instances) != 2 {
		t.Fatalf("expected preflight failure with 2 instance reports, got %+v", badResp)
	}
	joined1 := strings.Join(badResp.Instances[0].Errors, " | ")
	if !strings.Contains(joined1, "8099") || !strings.Contains(joined1, "MissingModel") {
		t.Fatalf("expected port 8099 and missing model errors on inst 1, got %v", badResp.Instances[0].Errors)
	}
	joined2 := strings.Join(badResp.Instances[1].Errors, " | ")
	if !strings.Contains(joined2, "8088") || !strings.Contains(joined2, "legacy-busy") {
		t.Fatalf("expected port 8088 and legacy-busy errors on inst 2, got %v", badResp.Instances[1].Errors)
	}

	// 2. Clean deploy request passes (when docker compose CLI is available for compose config --quiet)
	if !hasDockerComposeCLI() {
		t.Skip("docker compose CLI unavailable; skipping positive preflight check")
	}
	cleanResp := mgr.PreflightDeploy(context.Background(), protocol.DeployAppRequest{
		AppID:         "pf-app",
		AppName:       "PF App",
		ServiceYAML:   serviceYAML,
		ComposeYAML:   composeYAML,
		StopConflicts: true,
		Instances: []map[string]string{
			{
				"SVC_INSTANCE_ID":    "1",
				"SVC_IMAGE":          "local/vllm:1",
				"SVC_PORT":           "8101",
				"SVC_DEVICES":        "0",
				"SVC_MODEL_HOST_DIR": modelDir,
			},
			{
				"SVC_INSTANCE_ID":    "2",
				"SVC_IMAGE":          "local/vllm:1",
				"SVC_PORT":           "8102",
				"SVC_DEVICES":        "2,3",
				"SVC_MODEL_HOST_DIR": modelDir,
			},
		},
	})
	if !cleanResp.OK {
		t.Fatalf("expected clean preflight deploy to pass, got %+v", cleanResp)
	}
	if len(cleanResp.Instances[0].Warnings) == 0 {
		t.Fatalf("expected card warning on inst 1 when managed-other occupies card 0")
	}
}

func TestPreflightInstanceAllowsSelfPortAndDetectsOtherConflicts(t *testing.T) {
	if !hasDockerComposeCLI() {
		t.Skip("docker compose CLI unavailable; skipping instance preflight check")
	}
	root := t.TempDir()
	appsRoot := filepath.Join(root, "apps")
	appDir := filepath.Join(appsRoot, "inst-pf")
	if err := os.MkdirAll(filepath.Join(appDir, "instances"), 0o755); err != nil {
		t.Fatal(err)
	}
	serviceYAML := `id: inst-pf
name: Inst PF
category: llm
runtime: vllm
network:
  port_env: SVC_PORT
configurable_envs:
  - key: SVC_PORT
    label: Port
    type: port
  - key: SVC_DEVICES
    label: Devices
    type: device_list
`
	composeYAML := `services:
  app:
    container_name: ${COMPOSE_PROJECT_NAME}
    image: ${SVC_IMAGE}
    ports:
      - "${SVC_PORT}:8000"
`
	_ = os.WriteFile(filepath.Join(appDir, "service.yaml"), []byte(serviceYAML), 0o644)
	_ = os.WriteFile(filepath.Join(appDir, "compose.yaml"), []byte(composeYAML), 0o644)
	_ = os.WriteFile(filepath.Join(appDir, "instances", "1.env"), []byte("COMPOSE_PROJECT_NAME=inst-pf\nSVC_INSTANCE_ID=1\nSVC_IMAGE=local/vllm:1\nSVC_PORT=8001\nSVC_DEVICES=0\nSVC_RESTART_POLICY=unless-stopped\n"), 0o600)

	mgr := NewManager(appsRoot, filepath.Join(root, "models"), nil, accel.NewNoopProber())
	mgr.portInUseFn = func(p string) bool { return p == "8001" } // own port is listening
	mgr.inspectAllFn = func(context.Context) (map[string]types.ContainerJSON, error) {
		return map[string]types.ContainerJSON{
			"inst-pf": {
				ContainerJSONBase: &types.ContainerJSONBase{
					Name:  "/inst-pf",
					State: &types.ContainerState{Status: "running"},
				},
				Config: &container.Config{
					Env:    []string{"HIP_VISIBLE_DEVICES=0"},
					Labels: map[string]string{"alcorops.managed": "true", "alcorops.port": "8001"},
				},
			},
			"other-svc": {
				ContainerJSONBase: &types.ContainerJSONBase{
					Name:  "/other-svc",
					State: &types.ContainerState{Status: "running"},
				},
				Config: &container.Config{
					Env:    []string{"HIP_VISIBLE_DEVICES=1"},
					Labels: map[string]string{"alcorops.managed": "true", "alcorops.app.id": "other-svc", "alcorops.instance.id": "1", "alcorops.port": "8002"},
				},
			},
		}, nil
	}

	// Self port stays OK
	okRes := mgr.PreflightInstance(context.Background(), "inst-pf", "1", protocol.InstancePreflightRequest{
		Updates: map[string]string{"SVC_PORT": "8001"},
	})
	if !okRes.OK {
		t.Fatalf("expected keeping own port 8001 to pass, got %+v", okRes)
	}

	// Switching to port held by other-svc fails, and switching to card 1 reports conflict
	badRes := mgr.PreflightInstance(context.Background(), "inst-pf", "1", protocol.InstancePreflightRequest{
		Updates: map[string]string{"SVC_PORT": "8002", "SVC_DEVICES": "1"},
	})
	if badRes.OK || len(badRes.Instances) != 1 || len(badRes.Instances[0].Conflicts) != 1 {
		t.Fatalf("expected failure and 1 card conflict on inst preflight, got %+v", badRes)
	}
}

func TestPreflightRollbackListsStopAndRecreateInstances(t *testing.T) {
	if !hasDockerComposeCLI() {
		t.Skip("docker compose CLI unavailable; skipping rollback preflight check")
	}
	root := t.TempDir()
	appsRoot := filepath.Join(root, "apps")
	appDir := filepath.Join(appsRoot, "rb-pf")
	if err := os.MkdirAll(filepath.Join(appDir, "instances"), 0o755); err != nil {
		t.Fatal(err)
	}
	serviceYAML := `id: rb-pf
name: RB PF
category: llm
runtime: vllm
multi_instance: true
network:
  port_env: SVC_PORT
`
	composeYAML := `services:
  app:
    container_name: ${COMPOSE_PROJECT_NAME}
    image: ${SVC_IMAGE}
    ports:
      - "${SVC_PORT}:8000"
`
	_ = os.WriteFile(filepath.Join(appDir, "service.yaml"), []byte(serviceYAML), 0o644)
	_ = os.WriteFile(filepath.Join(appDir, "compose.yaml"), []byte(composeYAML), 0o644)
	_ = os.WriteFile(filepath.Join(appDir, "instances", "1.env"), []byte("COMPOSE_PROJECT_NAME=rb-pf-1\nSVC_INSTANCE_ID=1\nSVC_IMAGE=local/vllm:1\nSVC_PORT=8001\nSVC_DEVICES=0\nSVC_RESTART_POLICY=unless-stopped\n"), 0o600)

	mgr := NewManager(appsRoot, filepath.Join(root, "models"), nil, accel.NewNoopProber())
	snap1, err := mgr.SaveRevision(appDir, "v1")
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(appDir, "instances", "2.env"), []byte("COMPOSE_PROJECT_NAME=rb-pf-2\nSVC_INSTANCE_ID=2\nSVC_IMAGE=local/vllm:1\nSVC_PORT=8002\nSVC_DEVICES=1\nSVC_RESTART_POLICY=unless-stopped\n"), 0o600)

	// App's own running containers should NOT trigger self-conflict
	mgr.portInUseFn = func(p string) bool { return p == "8001" || p == "8002" }
	mgr.inspectAllFn = func(context.Context) (map[string]types.ContainerJSON, error) {
		return map[string]types.ContainerJSON{
			"rb-pf-1": {
				ContainerJSONBase: &types.ContainerJSONBase{Name: "/rb-pf-1", State: &types.ContainerState{Status: "running"}},
				Config:            &container.Config{Env: []string{"HIP_VISIBLE_DEVICES=0"}, Labels: map[string]string{"alcorops.managed": "true", "alcorops.port": "8001"}},
			},
			"rb-pf-2": {
				ContainerJSONBase: &types.ContainerJSONBase{Name: "/rb-pf-2", State: &types.ContainerState{Status: "running"}},
				Config:            &container.Config{Env: []string{"HIP_VISIBLE_DEVICES=1"}, Labels: map[string]string{"alcorops.managed": "true", "alcorops.port": "8002"}},
			},
		}, nil
	}

	res := mgr.PreflightRollback(context.Background(), "rb-pf", protocol.RollbackRequest{Revision: snap1})
	if !res.OK {
		t.Fatalf("expected rollback preflight OK, got %+v", res)
	}
	if len(res.StopInstances) != 1 || res.StopInstances[0] != "2" {
		t.Fatalf("expected StopInstances=[2], got %v", res.StopInstances)
	}
	if len(res.RecreateInstances) != 1 || res.RecreateInstances[0] != "1" {
		t.Fatalf("expected RecreateInstances=[1], got %v", res.RecreateInstances)
	}
}

func TestRecreateChecksPortAndCardConflicts(t *testing.T) {
	if !hasDockerComposeCLI() {
		t.Skip("docker compose CLI unavailable; skipping recreate conflict check")
	}
	root := t.TempDir()
	appsRoot := filepath.Join(root, "apps")
	appDir := filepath.Join(appsRoot, "rec-chk")
	if err := os.MkdirAll(filepath.Join(appDir, "instances"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(appDir, "service.yaml"), []byte("id: rec-chk\nname: RecChk\ncategory: llm\nruntime: vllm\nnetwork:\n  port_env: SVC_PORT\n"), 0o644)
	_ = os.WriteFile(filepath.Join(appDir, "compose.yaml"), []byte("services:\n  app:\n    image: ${SVC_IMAGE}\n    ports:\n      - \"${SVC_PORT}:8000\"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(appDir, "instances", "1.env"), []byte("COMPOSE_PROJECT_NAME=rec-chk\nSVC_INSTANCE_ID=1\nSVC_IMAGE=local/vllm:1\nSVC_PORT=8010\nSVC_DEVICES=0\nSVC_RESTART_POLICY=unless-stopped\n"), 0o600)

	mgr := NewManager(appsRoot, filepath.Join(root, "models"), nil, accel.NewNoopProber())
	mgr.portInUseFn = func(p string) bool { return p == "8010" }
	if _, err := mgr.Recreate(context.Background(), "rec-chk", "1", protocol.ActionRequest{}); err == nil || !strings.Contains(err.Error(), "8010") {
		t.Fatalf("expected port 8010 conflict error on Recreate, got %v", err)
	}

	mgr.portInUseFn = func(string) bool { return false }
	mgr.inspectAllFn = func(context.Context) (map[string]types.ContainerJSON, error) {
		return map[string]types.ContainerJSON{
			"legacy-gpu": {
				ContainerJSONBase: &types.ContainerJSONBase{Name: "/legacy-gpu", State: &types.ContainerState{Status: "running"}},
				Config:            &container.Config{Env: []string{"HIP_VISIBLE_DEVICES=0"}},
			},
		}, nil
	}
	resp, err := mgr.Recreate(context.Background(), "rec-chk", "1", protocol.ActionRequest{StopConflicts: true})
	if err == nil || !strings.Contains(err.Error(), "legacy-gpu") || len(resp.Conflicts) != 1 {
		t.Fatalf("expected legacy refusal on Recreate with StopConflicts, got resp=%+v err=%v", resp, err)
	}
}

func TestRollbackSkipRecreateReturnsRestoredAndStopped(t *testing.T) {
	root := t.TempDir()
	appsRoot := filepath.Join(root, "apps")
	appDir := filepath.Join(appsRoot, "rb-skip")
	if err := os.MkdirAll(filepath.Join(appDir, "instances"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(appDir, "service.yaml"), []byte("id: rb-skip\nname: RB Skip\ncategory: llm\nruntime: vllm\nmulti_instance: true\n"), 0o644)
	_ = os.WriteFile(filepath.Join(appDir, "compose.yaml"), []byte("services:\n  app:\n    image: local/vllm:1\n"), 0o644)
	_ = os.WriteFile(filepath.Join(appDir, "instances", "1.env"), []byte("COMPOSE_PROJECT_NAME=rb-skip-1\nSVC_INSTANCE_ID=1\nSVC_IMAGE=local/vllm:1\nSVC_PORT=8001\nSVC_RESTART_POLICY=unless-stopped\n"), 0o600)

	mgr := NewManager(appsRoot, filepath.Join(root, "models"), nil, accel.NewNoopProber())
	snap1, err := mgr.SaveRevision(appDir, "v1")
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(appDir, "instances", "2.env"), []byte("COMPOSE_PROJECT_NAME=rb-skip-2\nSVC_INSTANCE_ID=2\nSVC_IMAGE=local/vllm:1\nSVC_PORT=8002\nSVC_RESTART_POLICY=unless-stopped\n"), 0o600)

	recreateCalls := 0
	mgr.stopFn = func(_ context.Context, _, instID string, _ protocol.ActionRequest) (protocol.ActionResponse, error) {
		return protocol.ActionResponse{OK: true, Message: "stopped " + instID}, nil
	}
	mgr.recreateFn = func(context.Context, string, string, protocol.ActionRequest) (protocol.ActionResponse, error) {
		recreateCalls++
		return protocol.ActionResponse{OK: true}, nil
	}

	resp, err := mgr.Rollback(context.Background(), "rb-skip", protocol.RollbackRequest{
		Revision:     snap1,
		SkipRecreate: true,
	})
	if err != nil || !resp.OK {
		t.Fatalf("Rollback SkipRecreate failed: resp=%+v err=%v", resp, err)
	}
	if recreateCalls != 0 {
		t.Fatalf("expected 0 recreateFn calls with SkipRecreate=true, got %d", recreateCalls)
	}
	if len(resp.StoppedInstances) != 1 || resp.StoppedInstances[0] != "2" {
		t.Fatalf("expected StoppedInstances=[2], got %v", resp.StoppedInstances)
	}
	if len(resp.RestoredInstances) != 1 || resp.RestoredInstances[0] != "1" {
		t.Fatalf("expected RestoredInstances=[1], got %v", resp.RestoredInstances)
	}
}

func TestArchiveListAndRestoreApp(t *testing.T) {
	root := t.TempDir()
	appsRoot := filepath.Join(root, "apps")
	appDir := filepath.Join(appsRoot, "retire-app")
	if err := os.MkdirAll(filepath.Join(appDir, "instances"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(appDir, "service.yaml"), []byte("id: retire-app\nname: Retire App\ncategory: llm\nruntime: vllm\nmulti_instance: true\n"), 0o644)
	_ = os.WriteFile(filepath.Join(appDir, "compose.yaml"), []byte("services:\n  app:\n    image: local/vllm:1\n"), 0o644)
	_ = os.WriteFile(filepath.Join(appDir, "instances", "1.env"), []byte("COMPOSE_PROJECT_NAME=retire-app-1\nSVC_INSTANCE_ID=1\nSVC_PORT=8001\n"), 0o600)
	_ = os.WriteFile(filepath.Join(appDir, "instances", "2.env"), []byte("COMPOSE_PROJECT_NAME=retire-app-2\nSVC_INSTANCE_ID=2\nSVC_PORT=8002\n"), 0o600)

	mgr := NewManager(appsRoot, filepath.Join(root, "models"), nil, accel.NewNoopProber())

	// 1. Docker inspect error aborts ArchiveApp without moving directory
	mgr.inspectAllFn = func(context.Context) (map[string]types.ContainerJSON, error) {
		return nil, fmt.Errorf("docker daemon unavailable")
	}
	if _, err := mgr.ArchiveApp(context.Background(), "retire-app", protocol.ArchiveAppRequest{StopRunning: true}); err == nil {
		t.Fatal("expected error when docker inspect fails before archive")
	}

	// 2. Refuses unmanaged running legacy container
	mgr.inspectAllFn = func(context.Context) (map[string]types.ContainerJSON, error) {
		return map[string]types.ContainerJSON{
			"retire-app-1": {
				ContainerJSONBase: &types.ContainerJSONBase{Name: "/retire-app-1", State: &types.ContainerState{Status: "running"}},
				Config:            &container.Config{Labels: map[string]string{}},
			},
		}, nil
	}
	if _, err := mgr.ArchiveApp(context.Background(), "retire-app", protocol.ArchiveAppRequest{StopRunning: true}); err == nil || !strings.Contains(err.Error(), "legacy") {
		t.Fatalf("expected legacy refusal on ArchiveApp, got %v", err)
	}

	// 3. Managed restarting instance without StopRunning=true fails
	mgr.inspectAllFn = func(context.Context) (map[string]types.ContainerJSON, error) {
		return map[string]types.ContainerJSON{
			"retire-app-1": {
				ContainerJSONBase: &types.ContainerJSONBase{Name: "/retire-app-1", State: &types.ContainerState{Status: "restarting", Restarting: true}},
				Config:            &container.Config{Labels: map[string]string{"alcorops.managed": "true"}},
			},
		}, nil
	}
	if _, err := mgr.ArchiveApp(context.Background(), "retire-app", protocol.ArchiveAppRequest{StopRunning: false}); err == nil {
		t.Fatal("expected error archiving restarting app without StopRunning=true")
	}

	// 4. Container still active after stopFn aborts archive without moving directory
	mgr.stopFn = func(_ context.Context, appID, instID string, req protocol.ActionRequest) (protocol.ActionResponse, error) {
		return protocol.ActionResponse{OK: true}, nil
	}
	if _, err := mgr.ArchiveApp(context.Background(), "retire-app", protocol.ArchiveAppRequest{StopRunning: true}); err == nil || !strings.Contains(err.Error(), "still active") {
		t.Fatalf("expected post-stop active check error, got %v", err)
	}
	if _, statErr := os.Stat(appDir); statErr != nil {
		t.Fatalf("expected active app dir intact after post-stop abort: %v", statErr)
	}

	// 5. StopRunning=true stops instances, verifies exited, moves directory to .archive, hides from DiscoverApps, shows in ListArchives
	var stopped []string
	activeState := map[string]types.ContainerJSON{
		"retire-app-1": {
			ContainerJSONBase: &types.ContainerJSONBase{Name: "/retire-app-1", State: &types.ContainerState{Status: "running", Running: true}},
			Config:            &container.Config{Labels: map[string]string{"alcorops.managed": "true"}},
		},
	}
	mgr.inspectAllFn = func(context.Context) (map[string]types.ContainerJSON, error) {
		return activeState, nil
	}
	mgr.stopFn = func(_ context.Context, appID, instID string, req protocol.ActionRequest) (protocol.ActionResponse, error) {
		if !req.Remove {
			t.Fatalf("expected Remove=true stopping %s#%s for archive", appID, instID)
		}
		stopped = append(stopped, instID)
		delete(activeState, appID+"-"+instID)
		return protocol.ActionResponse{OK: true}, nil
	}
	arcResp, err := mgr.ArchiveApp(context.Background(), "retire-app", protocol.ArchiveAppRequest{
		StopRunning: true,
		Note:        "decommissioned",
	})
	if err != nil || !arcResp.OK || arcResp.ArchiveID == "" {
		t.Fatalf("ArchiveApp failed: resp=%+v err=%v", arcResp, err)
	}
	if len(stopped) != 2 {
		t.Fatalf("expected 2 instances stopped, got %v", stopped)
	}
	if _, statErr := os.Stat(appDir); !os.IsNotExist(statErr) {
		t.Fatalf("expected active app dir moved out, statErr=%v", statErr)
	}

	activeApps, err := mgr.DiscoverApps(context.Background())
	if err != nil || len(activeApps) != 0 {
		t.Fatalf("expected 0 active apps after archive, got %+v (err=%v)", activeApps, err)
	}
	archives, err := mgr.ListArchives()
	if err != nil || len(archives) != 1 || archives[0].ArchiveID != arcResp.ArchiveID || archives[0].InstancesCount != 2 || archives[0].Note != "decommissioned" {
		t.Fatalf("unexpected archives list: %+v (err=%v)", archives, err)
	}

	// 6. RestoreArchive brings app back and errors if target already exists
	restResp, err := mgr.RestoreArchive(context.Background(), arcResp.ArchiveID)
	if err != nil || !restResp.OK {
		t.Fatalf("RestoreArchive failed: resp=%+v err=%v", restResp, err)
	}
	if _, statErr := os.Stat(filepath.Join(appDir, "instances", "2.env")); statErr != nil {
		t.Fatalf("expected restored app files on disk: %v", statErr)
	}
	archivesAfter, err := mgr.ListArchives()
	if err != nil || len(archivesAfter) != 0 {
		t.Fatalf("expected 0 archives after restore, got %+v (err=%v)", archivesAfter, err)
	}
}

func TestSaveRevisionSameSecondProducesUniqueDirs(t *testing.T) {
	root := t.TempDir()
	appsRoot := filepath.Join(root, "apps")
	appDir := filepath.Join(appsRoot, "snap-uniq")
	if err := os.MkdirAll(filepath.Join(appDir, "instances"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(appDir, "service.yaml"), []byte("id: snap-uniq\nname: Snap Uniq\ncategory: llm\nruntime: vllm\n"), 0o644)
	_ = os.WriteFile(filepath.Join(appDir, "compose.yaml"), []byte("services:\n  app:\n    image: local/vllm:1\n"), 0o644)
	envPath := filepath.Join(appDir, "instances", "1.env")
	_ = os.WriteFile(envPath, []byte("COMPOSE_PROJECT_NAME=snap-uniq\nSVC_INSTANCE_ID=1\nSVC_PORT=8001\n"), 0o600)

	mgr := NewManager(appsRoot, filepath.Join(root, "models"), nil, accel.NewNoopProber())
	tag1, err := mgr.SaveRevision(appDir, "v1")
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(envPath, []byte("COMPOSE_PROJECT_NAME=snap-uniq\nSVC_INSTANCE_ID=1\nSVC_PORT=8002\n"), 0o600)
	tag2, err := mgr.SaveRevision(appDir, "v1")
	if err != nil {
		t.Fatal(err)
	}
	if tag1 == tag2 {
		t.Fatalf("expected distinct revision tags within same second, got %q twice", tag1)
	}

	env1, err := manifest.LoadEnvFile(filepath.Join(appDir, ".revisions", tag1, "instances", "1.env"))
	if err != nil || env1["SVC_PORT"] != "8001" {
		t.Fatalf("expected first snapshot preserved with SVC_PORT=8001, got %+v (err=%v)", env1, err)
	}
	env2, err := manifest.LoadEnvFile(filepath.Join(appDir, ".revisions", tag2, "instances", "1.env"))
	if err != nil || env2["SVC_PORT"] != "8002" {
		t.Fatalf("expected second snapshot with SVC_PORT=8002, got %+v (err=%v)", env2, err)
	}
}

func TestRollbackBlocksBeforeStoppingWhenTargetInvalid(t *testing.T) {
	root := t.TempDir()
	appsRoot := filepath.Join(root, "apps")
	modelsRoot := filepath.Join(root, "models")
	appDir := filepath.Join(appsRoot, "rb-block")
	if err := os.MkdirAll(filepath.Join(appDir, "instances"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(appDir, "service.yaml"), []byte("id: rb-block\nname: RB Block\ncategory: llm\nruntime: vllm\nmulti_instance: true\n"), 0o644)
	_ = os.WriteFile(filepath.Join(appDir, "compose.yaml"), []byte("services:\n  app:\n    image: local/vllm:1\n"), 0o644)
	missingModel := filepath.Join(modelsRoot, "DeletedModel")
	inst1Path := filepath.Join(appDir, "instances", "1.env")
	_ = os.WriteFile(inst1Path, []byte("COMPOSE_PROJECT_NAME=rb-block-1\nSVC_INSTANCE_ID=1\nSVC_IMAGE=local/vllm:1\nSVC_PORT=8001\nSVC_MODEL_HOST_DIR="+missingModel+"\nSVC_RESTART_POLICY=unless-stopped\n"), 0o600)

	mgr := NewManager(appsRoot, modelsRoot, nil, accel.NewNoopProber())
	snap1, err := mgr.SaveRevision(appDir, "v1")
	if err != nil {
		t.Fatal(err)
	}

	// Current live state has 2 instances with valid config
	_ = os.WriteFile(inst1Path, []byte("COMPOSE_PROJECT_NAME=rb-block-1\nSVC_INSTANCE_ID=1\nSVC_IMAGE=local/vllm:1\nSVC_PORT=8001\nSVC_RESTART_POLICY=unless-stopped\n"), 0o600)
	inst2Path := filepath.Join(appDir, "instances", "2.env")
	_ = os.WriteFile(inst2Path, []byte("COMPOSE_PROJECT_NAME=rb-block-2\nSVC_INSTANCE_ID=2\nSVC_IMAGE=local/vllm:1\nSVC_PORT=8002\nSVC_RESTART_POLICY=unless-stopped\n"), 0o600)

	stopCalls := 0
	mgr.stopFn = func(context.Context, string, string, protocol.ActionRequest) (protocol.ActionResponse, error) {
		stopCalls++
		return protocol.ActionResponse{OK: true}, nil
	}

	if _, err := mgr.Rollback(context.Background(), "rb-block", protocol.RollbackRequest{Revision: snap1}); err == nil {
		t.Fatal("expected rollback to fail when target snapshot model dir is missing")
	}
	if stopCalls != 0 {
		t.Fatalf("expected 0 stop calls when rollback preflight fails, got %d", stopCalls)
	}
	if _, err := os.Stat(inst2Path); err != nil {
		t.Fatalf("expected 2.env untouched after blocked rollback: %v", err)
	}
	live1, err := manifest.LoadEnvFile(inst1Path)
	if err != nil || live1["SVC_MODEL_HOST_DIR"] != "" {
		t.Fatalf("expected live 1.env untouched after blocked rollback, got %+v (err=%v)", live1, err)
	}
}

func TestPreflightAndRollbackBlocksSwappedRetainedPorts(t *testing.T) {
	if !hasDockerComposeCLI() {
		t.Skip("docker compose CLI unavailable; skipping swapped port rollback preflight check")
	}
	root := t.TempDir()
	appsRoot := filepath.Join(root, "apps")
	appDir := filepath.Join(appsRoot, "rb-swap")
	if err := os.MkdirAll(filepath.Join(appDir, "instances"), 0o755); err != nil {
		t.Fatal(err)
	}
	serviceYAML := `id: rb-swap
name: RB Swap
category: llm
runtime: vllm
multi_instance: true
network:
  port_env: SVC_PORT
`
	composeYAML := `services:
  app:
    container_name: ${COMPOSE_PROJECT_NAME}
    image: ${SVC_IMAGE}
    ports:
      - "${SVC_PORT}:8000"
`
	_ = os.WriteFile(filepath.Join(appDir, "service.yaml"), []byte(serviceYAML), 0o644)
	_ = os.WriteFile(filepath.Join(appDir, "compose.yaml"), []byte(composeYAML), 0o644)

	inst1Path := filepath.Join(appDir, "instances", "1.env")
	inst2Path := filepath.Join(appDir, "instances", "2.env")

	// Revision 1 (swap target): #1 on 8002, #2 on 8001
	_ = os.WriteFile(inst1Path, []byte("COMPOSE_PROJECT_NAME=rb-swap-1\nSVC_INSTANCE_ID=1\nSVC_IMAGE=local/vllm:1\nSVC_PORT=8002\nSVC_DEVICES=0\nSVC_RESTART_POLICY=unless-stopped\n"), 0o600)
	_ = os.WriteFile(inst2Path, []byte("COMPOSE_PROJECT_NAME=rb-swap-2\nSVC_INSTANCE_ID=2\nSVC_IMAGE=local/vllm:1\nSVC_PORT=8001\nSVC_DEVICES=1\nSVC_RESTART_POLICY=unless-stopped\n"), 0o600)

	mgr := NewManager(appsRoot, filepath.Join(root, "models"), nil, accel.NewNoopProber())
	snapSwap, err := mgr.SaveRevision(appDir, "v-swap")
	if err != nil {
		t.Fatal(err)
	}

	// Revision 2 (valid non-cyclic sequential shift): #1 -> 8003 (free), #2 -> 8001 (freed by #1)
	_ = os.WriteFile(inst1Path, []byte("COMPOSE_PROJECT_NAME=rb-swap-1\nSVC_INSTANCE_ID=1\nSVC_IMAGE=local/vllm:1\nSVC_PORT=8003\nSVC_DEVICES=0\nSVC_RESTART_POLICY=unless-stopped\n"), 0o600)
	_ = os.WriteFile(inst2Path, []byte("COMPOSE_PROJECT_NAME=rb-swap-2\nSVC_INSTANCE_ID=2\nSVC_IMAGE=local/vllm:1\nSVC_PORT=8001\nSVC_DEVICES=1\nSVC_RESTART_POLICY=unless-stopped\n"), 0o600)
	snapShift, err := mgr.SaveRevision(appDir, "v-shift")
	if err != nil {
		t.Fatal(err)
	}

	// Live state: #1 running on 8001, #2 running on 8002
	_ = os.WriteFile(inst1Path, []byte("COMPOSE_PROJECT_NAME=rb-swap-1\nSVC_INSTANCE_ID=1\nSVC_IMAGE=local/vllm:1\nSVC_PORT=8001\nSVC_DEVICES=0\nSVC_RESTART_POLICY=unless-stopped\n"), 0o600)
	_ = os.WriteFile(inst2Path, []byte("COMPOSE_PROJECT_NAME=rb-swap-2\nSVC_INSTANCE_ID=2\nSVC_IMAGE=local/vllm:1\nSVC_PORT=8002\nSVC_DEVICES=1\nSVC_RESTART_POLICY=unless-stopped\n"), 0o600)

	mgr.portInUseFn = func(p string) bool { return p == "8001" || p == "8002" }
	mgr.inspectAllFn = func(context.Context) (map[string]types.ContainerJSON, error) {
		return map[string]types.ContainerJSON{
			"rb-swap-1": {
				ContainerJSONBase: &types.ContainerJSONBase{Name: "/rb-swap-1", State: &types.ContainerState{Status: "running", Running: true}},
				Config:            &container.Config{Env: []string{"HIP_VISIBLE_DEVICES=0"}, Labels: map[string]string{"alcorops.managed": "true", "alcorops.port": "8001"}},
			},
			"rb-swap-2": {
				ContainerJSONBase: &types.ContainerJSONBase{Name: "/rb-swap-2", State: &types.ContainerState{Status: "running", Running: true}},
				Config:            &container.Config{Env: []string{"HIP_VISIBLE_DEVICES=1"}, Labels: map[string]string{"alcorops.managed": "true", "alcorops.port": "8002"}},
			},
		}, nil
	}

	stopCalls := 0
	recreateCalls := 0
	mgr.stopFn = func(context.Context, string, string, protocol.ActionRequest) (protocol.ActionResponse, error) {
		stopCalls++
		return protocol.ActionResponse{OK: true}, nil
	}
	mgr.recreateFn = func(context.Context, string, string, protocol.ActionRequest) (protocol.ActionResponse, error) {
		recreateCalls++
		return protocol.ActionResponse{OK: true}, nil
	}

	// Case 1: Swapped ports (#1: 8001->8002 while #2 still holds 8002) must fail before modifying disk
	pfSwap := mgr.PreflightRollback(context.Background(), "rb-swap", protocol.RollbackRequest{Revision: snapSwap})
	if pfSwap.OK || len(pfSwap.Instances) != 2 || pfSwap.Instances[0].OK || !strings.Contains(strings.Join(pfSwap.Instances[0].Errors, " "), "8002") {
		t.Fatalf("expected swapped-port rollback preflight to block #1 on 8002, got %+v", pfSwap)
	}
	if _, err := mgr.Rollback(context.Background(), "rb-swap", protocol.RollbackRequest{Revision: snapSwap}); err == nil || !strings.Contains(err.Error(), "8002") {
		t.Fatalf("expected Rollback to block swapped ports before editing files, got %v", err)
	}
	if stopCalls != 0 || recreateCalls != 0 {
		t.Fatalf("expected 0 stop/recreate calls when swapped rollback blocked, got stop=%d recreate=%d", stopCalls, recreateCalls)
	}
	live1, _ := manifest.LoadEnvFile(inst1Path)
	live2, _ := manifest.LoadEnvFile(inst2Path)
	if live1["SVC_PORT"] != "8001" || live2["SVC_PORT"] != "8002" {
		t.Fatalf("expected live env files untouched, got #1=%s #2=%s", live1["SVC_PORT"], live2["SVC_PORT"])
	}

	// Case 2: Non-cyclic sequential shift (#1: 8001->8003, #2: 8002->8001) passes preflight
	pfShift := mgr.PreflightRollback(context.Background(), "rb-swap", protocol.RollbackRequest{Revision: snapShift})
	if !pfShift.OK {
		t.Fatalf("expected non-cyclic sequential shift rollback preflight OK, got %+v", pfShift)
	}

	// Case 3: Scale down freeing #2's port (#2 stopped, #1: 8001->8002) passes preflight
	_ = os.Remove(inst2Path)
	_ = os.WriteFile(inst1Path, []byte("COMPOSE_PROJECT_NAME=rb-swap-1\nSVC_INSTANCE_ID=1\nSVC_IMAGE=local/vllm:1\nSVC_PORT=8002\nSVC_DEVICES=0\nSVC_RESTART_POLICY=unless-stopped\n"), 0o600)
	snapScaleDown, err := mgr.SaveRevision(appDir, "v-scaledown")
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(inst1Path, []byte("COMPOSE_PROJECT_NAME=rb-swap-1\nSVC_INSTANCE_ID=1\nSVC_IMAGE=local/vllm:1\nSVC_PORT=8001\nSVC_DEVICES=0\nSVC_RESTART_POLICY=unless-stopped\n"), 0o600)
	_ = os.WriteFile(inst2Path, []byte("COMPOSE_PROJECT_NAME=rb-swap-2\nSVC_INSTANCE_ID=2\nSVC_IMAGE=local/vllm:1\nSVC_PORT=8002\nSVC_DEVICES=1\nSVC_RESTART_POLICY=unless-stopped\n"), 0o600)

	pfScaleDown := mgr.PreflightRollback(context.Background(), "rb-swap", protocol.RollbackRequest{Revision: snapScaleDown})
	if !pfScaleDown.OK || len(pfScaleDown.StopInstances) != 1 || pfScaleDown.StopInstances[0] != "2" {
		t.Fatalf("expected scale-down rollback reusing #2's port 8002 to pass, got %+v", pfScaleDown)
	}
}

func TestArchiveAbortsOnSingleContainerInspect500(t *testing.T) {
	root := t.TempDir()
	appsRoot := filepath.Join(root, "apps")
	appDir := filepath.Join(appsRoot, "arc-500")
	if err := os.MkdirAll(filepath.Join(appDir, "instances"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(appDir, "service.yaml"), []byte("id: arc-500\nname: Arc 500\ncategory: llm\nruntime: vllm\n"), 0o644)
	_ = os.WriteFile(filepath.Join(appDir, "compose.yaml"), []byte("services:\n  app:\n    image: local/vllm:1\n"), 0o644)
	_ = os.WriteFile(filepath.Join(appDir, "instances", "1.env"), []byte("COMPOSE_PROJECT_NAME=arc-500\nSVC_INSTANCE_ID=1\nSVC_PORT=8001\n"), 0o600)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1.41/containers/json":
			_ = json.NewEncoder(w).Encode([]types.Container{
				{ID: "c1", Names: []string{"/other-svc"}},
				{ID: "c2", Names: []string{"/arc-500"}},
			})
		case "/v1.41/containers/c1/json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id":    "c1",
				"Name":  "/other-svc",
				"State": map[string]any{"Status": "exited"},
			})
		case "/v1.41/containers/c2/json":
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "daemon error inspecting arc-500"})
		default:
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "not found"})
		}
	}))
	defer srv.Close()

	sdkCli, err := dockerclient.NewClientWithOpts(dockerclient.WithHost(srv.URL), dockerclient.WithVersion("1.41"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sdkCli.Close() }()

	mgr := NewManager(appsRoot, filepath.Join(root, "models"), agentdocker.NewClientFromDocker(sdkCli), accel.NewNoopProber())
	if _, err := mgr.ArchiveApp(context.Background(), "arc-500", protocol.ArchiveAppRequest{StopRunning: false}); err == nil {
		t.Fatal("expected ArchiveApp to abort when single container inspect returns HTTP 500")
	}
	if _, err := os.Stat(appDir); err != nil {
		t.Fatalf("expected app directory to remain intact when archive aborts: %v", err)
	}
}

func TestStreamInstanceLogsUsesDockerTimestampAndEmitsEnd(t *testing.T) {
	root := t.TempDir()
	appsRoot := filepath.Join(root, "apps")
	appDir := filepath.Join(appsRoot, "sglang-demo")
	if err := os.MkdirAll(filepath.Join(appDir, "instances"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(appDir, "service.yaml"), []byte("id: sglang-demo\nname: SGLang Demo\ncategory: llm\nruntime: sglang\n"), 0o644)
	_ = os.WriteFile(filepath.Join(appDir, "compose.yaml"), []byte("services:\n  app:\n    image: local/sglang:1\n"), 0o644)
	_ = os.WriteFile(filepath.Join(appDir, "instances", "2.env"), []byte("COMPOSE_PROJECT_NAME=sglang-demo-2\nSVC_INSTANCE_ID=2\nSVC_PORT=30011\n"), 0o600)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1.41/containers/sglang-demo-2/json":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id":     "c-sg2",
				"Name":   "/sglang-demo-2",
				"Config": map[string]any{"Tty": true},
				"State":  map[string]any{"Status": "exited"},
			})
		case "/v1.41/containers/sglang-demo-2/logs":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("2026-11-30T08:33:05.500000000Z KeyError: '/mp-u_uo67ze'\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	sdkCli, err := dockerclient.NewClientWithOpts(dockerclient.WithHost(srv.URL), dockerclient.WithVersion("1.41"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sdkCli.Close() }()

	mgr := NewManager(appsRoot, filepath.Join(root, "models"), agentdocker.NewClientFromDocker(sdkCli), accel.NewNoopProber())
	rec := httptest.NewRecorder()
	if err := mgr.StreamInstanceLogs(context.Background(), "sglang-demo", "2", "200", false, rec, rec); err != nil {
		t.Fatalf("StreamInstanceLogs failed: %v", err)
	}

	body := rec.Body.String()
	if !strings.Contains(body, `"ts":"2026-11-30T08:33:05.500000000Z"`) {
		t.Fatalf("expected original Docker timestamp in SSE log event, got:\n%s", body)
	}
	if !strings.Contains(body, `"line":"KeyError: '/mp-u_uo67ze'"`) {
		t.Fatalf("expected timestamp prefix stripped from line, got:\n%s", body)
	}
	if !strings.Contains(body, "event: end\ndata: {\"reason\":\"eof\"}\n\n") {
		t.Fatalf("expected terminal end SSE event on clean EOF, got:\n%s", body)
	}
}
