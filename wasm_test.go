package main_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestWASMCompile(t *testing.T) {
	outWasm := filepath.Join(t.TempDir(), "plugin.wasm")
	cmd := exec.CommandContext(context.Background(), "go", "build", "-buildmode=c-shared", "-o", outWasm, ".")
	cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile urmail-ai wasip1: %v\n%s", err, string(out))
	}

	wasmBytes, err := os.ReadFile(outWasm)
	if err != nil {
		t.Fatalf("read compiled wasm: %v", err)
	}
	magic := []byte{0x00, 'a', 's', 'm'}
	if len(wasmBytes) < len(magic) || !bytes.Equal(wasmBytes[:len(magic)], magic) {
		t.Fatalf("compiled binary missing WASM magic header (size=%d)", len(wasmBytes))
	}
}

func TestManifestValid(t *testing.T) {
	raw, err := os.ReadFile("manifest.json")
	if err != nil {
		t.Fatalf("read manifest.json: %v", err)
	}

	var m struct {
		SchemaVersion int    `json:"schema_version"`
		ID            string `json:"id"`
		Name          string `json:"name"`
		Version       string `json:"version"`
		Kind          string `json:"kind"`
		Publisher     string `json:"publisher"`
		I18n          map[string]struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Readme      string `json:"readme"`
		} `json:"i18n"`
		Wasm          *struct {
			MemoryMaxMB   int `json:"memory_max_mb"`
			CallTimeoutMS int `json:"call_timeout_ms"`
			MaxInstances  int `json:"max_instances"`
		} `json:"wasm"`
		NavPlacement string `json:"nav_placement"`
		HomeWidgets  []struct {
			ID             string          `json:"id"`
			DefaultEnabled bool            `json:"default_enabled"`
			ConfigSchema   json.RawMessage `json:"config_schema"`
		} `json:"home_widgets"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal manifest.json: %v", err)
	}

	if m.ID != "urmail-ai" {
		t.Fatalf("manifest.id = %q, want %q", m.ID, "urmail-ai")
	}
	if m.Version == "" {
		t.Fatal("manifest.version must be non-empty")
	}
	if m.Kind != "plugin" {
		t.Fatalf("manifest.kind = %q, want %q", m.Kind, "plugin")
	}
	if m.Publisher != "urmail-official" {
		t.Fatalf("manifest.publisher = %q, want %q", m.Publisher, "urmail-official")
	}
	if m.Name == "" {
		t.Fatal("manifest.name must be non-empty")
	}
	if m.Wasm == nil || m.Wasm.MemoryMaxMB <= 0 || m.Wasm.CallTimeoutMS <= 0 || m.Wasm.MaxInstances <= 0 {
		t.Fatalf("unexpected wasm config: %+v", m.Wasm)
	}
	if m.Version != "2.2.1" {
		t.Fatalf("manifest.version = %q, want %q", m.Version, "2.2.1")
	}
	for _, loc := range []string{"zh-CN", "en"} {
		meta, ok := m.I18n[loc]
		if !ok || meta.Name == "" || meta.Description == "" || meta.Readme == "" {
			t.Fatalf("manifest.i18n[%q] incomplete: %+v", loc, meta)
		}
	}
	if m.NavPlacement != "settings_only" {
		t.Fatalf("manifest.nav_placement = %q, want %q", m.NavPlacement, "settings_only")
	}
	if len(m.HomeWidgets) == 0 || m.HomeWidgets[0].ID != "ai_summary_card" || !m.HomeWidgets[0].DefaultEnabled || len(m.HomeWidgets[0].ConfigSchema) == 0 {
		t.Fatalf("unexpected home_widgets: %+v", m.HomeWidgets)
	}
}

func TestI18nCatalogsMatch(t *testing.T) {
	enRaw, err := os.ReadFile(filepath.Join("i18n", "en.json"))
	if err != nil {
		t.Fatalf("read i18n/en.json: %v", err)
	}
	var enMap map[string]string
	if err := json.Unmarshal(enRaw, &enMap); err != nil {
		t.Fatalf("unmarshal i18n/en.json: %v", err)
	}
	if len(enMap) == 0 {
		t.Fatal("i18n/en.json must not be empty")
	}

	zhPath := filepath.Join("i18n", "zh-CN.json")
	zhRaw, err := os.ReadFile(zhPath)
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		t.Fatalf("read %s: %v", zhPath, err)
	}
	var zhMap map[string]string
	if err := json.Unmarshal(zhRaw, &zhMap); err != nil {
		t.Fatalf("unmarshal %s: %v", zhPath, err)
	}

	for k := range enMap {
		if _, ok := zhMap[k]; !ok {
			t.Errorf("key %q present in i18n/en.json but missing from i18n/zh-CN.json", k)
		}
	}
	for k := range zhMap {
		if _, ok := enMap[k]; !ok {
			t.Errorf("key %q present in i18n/zh-CN.json but missing from i18n/en.json", k)
		}
	}
	for _, required := range []string{
		"plugin.ai.action.test",
		"plugin.ai.action.test_ok",
		"plugin.urmail_ai.slot.app",
		"plugin.urmail-ai.widget.title",
		"plugin.urmail-ai.widget.config.show_quick_prompts.title",
		"plugin.urmail-ai.widget.empty.title",
		"plugin.urmail-ai.widget.empty.description",
		"plugin.urmail-ai.widget.empty.action",
		"plugin.urmail-ai.widget.quota_value_limited",
		"plugin.urmail-ai.widget.quota_value_unlimited",
		"plugin.urmail-ai.widget.quota_subtitle",
		"plugin.urmail-ai.widget.item.provider_model",
		"plugin.urmail-ai.widget.item.summarize",
		"plugin.urmail-ai.widget.item.draft",
		"plugin.urmail-ai.widget.item.phishing",
		"plugin.urmail-ai.widget.action.open_mail",
		"plugin.urmail-ai.widget.action.settings",
	} {
		if _, ok := enMap[required]; !ok {
			t.Errorf("required key %q missing from i18n/en.json", required)
		}
		if _, ok := zhMap[required]; !ok {
			t.Errorf("required key %q missing from i18n/zh-CN.json", required)
		}
	}
}
