package bench

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/alcorops/alcorops/internal/shared/protocol"
)

// RunnerConfig maps /data/ai/bench/runner.yaml.
type RunnerConfig struct {
	SchemaVersion  int    `yaml:"schema_version"`
	Engine         string `yaml:"engine"`
	EngineVersion  string `yaml:"engine_version"`
	BaseImage      string `yaml:"base_image"`
	RuntimePath    string `yaml:"runtime_path"`
	ModelsRoot     string `yaml:"models_root"`
	DefaultTimeout int    `yaml:"default_timeout"`
}

// LoadRunnerConfig reads and normalizes <benchRoot>/runner.yaml.
func LoadRunnerConfig(benchRoot string) (RunnerConfig, error) {
	p := filepath.Join(benchRoot, "runner.yaml")
	data, err := os.ReadFile(p)
	if err != nil {
		return RunnerConfig{}, fmt.Errorf("read runner.yaml: %w", err)
	}
	var cfg RunnerConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return RunnerConfig{}, fmt.Errorf("parse runner.yaml: %w", err)
	}
	if cfg.SchemaVersion == 0 {
		cfg.SchemaVersion = 1
	}
	if strings.TrimSpace(cfg.Engine) == "" {
		cfg.Engine = "evalscope"
	}
	if strings.TrimSpace(cfg.RuntimePath) == "" {
		cfg.RuntimePath = filepath.Join(benchRoot, "runtime")
	}
	if strings.TrimSpace(cfg.ModelsRoot) == "" {
		cfg.ModelsRoot = "/data/ai/models"
	}
	if cfg.DefaultTimeout <= 0 {
		cfg.DefaultTimeout = 3600
	}
	if strings.TrimSpace(cfg.BaseImage) == "" {
		return RunnerConfig{}, fmt.Errorf("runner.yaml missing base_image")
	}
	return cfg, nil
}

// LoadPresets loads <benchRoot>/presets/*.json, ignoring directories and dot-prefixed
// hidden files such as macOS AppleDouble (._*) entries.
func LoadPresets(benchRoot string) ([]protocol.BenchPreset, error) {
	dir := filepath.Join(benchRoot, "presets")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []protocol.BenchPreset{}, nil
		}
		return nil, fmt.Errorf("read presets dir: %w", err)
	}

	var presets []protocol.BenchPreset
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, fmt.Errorf("read preset %s: %w", name, err)
		}
		var doc struct {
			Name        string                   `json:"name"`
			Description string                   `json:"description"`
			Cases       []protocol.BenchCaseSpec `json:"cases"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			return nil, fmt.Errorf("parse preset %s: %w", name, err)
		}
		id := strings.TrimSuffix(name, ".json")
		displayName := strings.TrimSpace(doc.Name)
		if displayName == "" {
			displayName = id
		}
		cases := doc.Cases
		if cases == nil {
			cases = []protocol.BenchCaseSpec{}
		}
		presets = append(presets, protocol.BenchPreset{
			ID:          id,
			Name:        displayName,
			Description: strings.TrimSpace(doc.Description),
			Cases:       cases,
		})
	}

	order := map[string]int{
		"smoke":              0,
		"concurrency-matrix": 1,
		"long-context":       2,
	}
	sort.Slice(presets, func(i, j int) bool {
		oi, oki := order[presets[i].ID]
		oj, okj := order[presets[j].ID]
		if !oki {
			oi = 99
		}
		if !okj {
			oj = 99
		}
		if oi != oj {
			return oi < oj
		}
		return presets[i].ID < presets[j].ID
	})
	if presets == nil {
		presets = []protocol.BenchPreset{}
	}
	return presets, nil
}
