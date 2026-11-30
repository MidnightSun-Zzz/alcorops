package manifest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnvParseUpdateAndMask(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, "1.env")

	initial := `# Leading comment
COMPOSE_PROJECT_NAME=vllm-test-1
SVC_DEVICES=0,1
SVC_API_KEY=super-secret-value
SVC_EXTRA_ARGS="--enable-prefix-caching"
`
	if err := os.WriteFile(envPath, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	parsed, err := LoadEnvFile(envPath)
	if err != nil {
		t.Fatal(err)
	}
	if parsed["SVC_DEVICES"] != "0,1" {
		t.Fatalf("expected 0,1, got %q", parsed["SVC_DEVICES"])
	}
	if parsed["SVC_EXTRA_ARGS"] != "--enable-prefix-caching" {
		t.Fatalf("expected unquoted extra args, got %q", parsed["SVC_EXTRA_ARGS"])
	}

	masked := MaskEnv(parsed)
	if masked["SVC_API_KEY"] != "***" {
		t.Fatalf("expected masked api key, got %q", masked["SVC_API_KEY"])
	}
	if masked["SVC_DEVICES"] != "0,1" {
		t.Fatalf("expected unmasked devices, got %q", masked["SVC_DEVICES"])
	}

	err = UpdateEnvFile(envPath, map[string]string{
		"SVC_DEVICES":    "2,3,4,5",
		"SVC_EXTRA_ARGS": "--numa-node 0 1",
		"SVC_TP_SIZE":    "4",
	})
	if err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(envPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 permissions, got %o", info.Mode().Perm())
	}

	rawBytes, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatal(err)
	}
	raw := string(rawBytes)
	if !strings.Contains(raw, "# Leading comment") {
		t.Fatalf("expected comment to be preserved:\n%s", raw)
	}
	if !strings.Contains(raw, `SVC_EXTRA_ARGS="--numa-node 0 1"`) {
		t.Fatalf("expected spaced value to be quoted:\n%s", raw)
	}

	updated, err := LoadEnvFile(envPath)
	if err != nil {
		t.Fatal(err)
	}
	if updated["SVC_DEVICES"] != "2,3,4,5" || updated["SVC_TP_SIZE"] != "4" || updated["SVC_API_KEY"] != "super-secret-value" {
		t.Fatalf("unexpected updated env: %#v", updated)
	}
}

func TestParseServiceYAMLAndValidation(t *testing.T) {
	if err := ValidateAppID("vllm-qwen36-35b-a3b"); err != nil {
		t.Fatalf("expected valid id: %v", err)
	}
	if err := ValidateAppID("Bad_ID"); err == nil {
		t.Fatalf("expected invalid id error")
	}

	doc := `
schema_version: 1
id: paddleocr-vl
name: PaddleOCR-VL
category: ocr
runtime: paddlex
topology: stack
containers:
  - suffix: -api
    compose_service: api
    role: primary
  - suffix: -vlm-server
    compose_service: paddleocr-vlm-server
    role: sidecar
`
	m, err := ParseServiceYAML([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	if m.PrimaryContainer("paddleocr-vl") != "paddleocr-vl-api" {
		t.Fatalf("unexpected primary container: %s", m.PrimaryContainer("paddleocr-vl"))
	}
	names := m.ContainerNames("paddleocr-vl")
	if len(names) != 2 || names[1] != "paddleocr-vl-vlm-server" {
		t.Fatalf("unexpected container names: %#v", names)
	}
}

func TestMaskEnvForMasksDeclaredCredentialKeys(t *testing.T) {
	sm := &ServiceManifest{
		API:     APISpec{APIKeyEnv: "MODEL_ACCESS"},
		Network: NetworkSpec{HealthAuthEnv: "HEALTH_BEARER"},
	}
	masked := MaskEnvFor(map[string]string{
		"MODEL_ACCESS":  "sk-live",
		"HEALTH_BEARER": "probe",
		"SVC_PORT":      "8000",
	}, sm)
	if masked["MODEL_ACCESS"] != "***" || masked["HEALTH_BEARER"] != "***" {
		t.Fatalf("declared credential keys not masked: %v", masked)
	}
	if masked["SVC_PORT"] != "8000" {
		t.Fatalf("unexpected masking: %v", masked)
	}
	if got := MaskEnvFor(map[string]string{"MODEL_ACCESS": "sk-live"}, nil)["MODEL_ACCESS"]; got != "sk-live" {
		t.Fatalf("nil manifest should only mask by name, got %q", got)
	}
}
