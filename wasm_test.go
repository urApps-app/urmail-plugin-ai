package main_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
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
	exports, err := parseWASMExports(wasmBytes)
	if err != nil {
		t.Fatalf("parse wasm exports: %v", err)
	}
	for _, sym := range []string{"on_ai_task", "handle_http", "on_event", "on_action", "on_tick", "on_config_changed", "on_activate", "on_deactivate"} {
		if !exports[sym] {
			t.Errorf("compiled wasm missing required export %q", sym)
		}
	}
}

func parseWASMExports(raw []byte) (map[string]bool, error) {
	if len(raw) < 8 || !bytes.Equal(raw[:4], []byte("\x00asm")) {
		return nil, os.ErrInvalid
	}
	readULEB := func(pos int) (uint32, int, bool) {
		var val uint32
		var shift uint
		for pos < len(raw) && shift < 35 {
			b := raw[pos]
			pos++
			val |= uint32(b&0x7f) << shift
			if b&0x80 == 0 {
				return val, pos, true
			}
			shift += 7
		}
		return 0, pos, false
	}
	exports := make(map[string]bool)
	pos := 8
	for pos < len(raw) {
		secID := raw[pos]
		pos++
		secLen, nextPos, ok := readULEB(pos)
		if !ok {
			return nil, os.ErrInvalid
		}
		pos = nextPos
		end := pos + int(secLen)
		if end > len(raw) {
			return nil, os.ErrInvalid
		}
		if secID == 7 {
			count, p, ok := readULEB(pos)
			if !ok {
				return nil, os.ErrInvalid
			}
			for i := uint32(0); i < count; i++ {
				nameLen, np, ok := readULEB(p)
				if !ok || np+int(nameLen) > end {
					return nil, os.ErrInvalid
				}
				name := string(raw[np : np+int(nameLen)])
				p = np + int(nameLen)
				if p >= end {
					return nil, os.ErrInvalid
				}
				p++
				_, idxNext, ok := readULEB(p)
				if !ok {
					return nil, os.ErrInvalid
				}
				p = idxNext
				exports[name] = true
			}
			return exports, nil
		}
		pos = end
	}
	return exports, nil
}

var semverRE = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

type schemaAction struct {
	ID       string `json:"id"`
	LabelKey string `json:"label_key"`
}

type schemaSection struct {
	ID       string         `json:"id"`
	TitleKey string         `json:"title_key"`
	Fields   []string       `json:"fields"`
	XActions []schemaAction `json:"x-actions"`
}

type schemaProperty struct {
	Type           string            `json:"type"`
	TitleKey       string            `json:"title_key"`
	DescriptionKey string            `json:"description_key"`
	PlaceholderKey string            `json:"placeholder_key"`
	Enum           []string          `json:"enum"`
	XEnumLabelKeys map[string]string `json:"x-enum-label-keys"`
}

type jsonSchemaDoc struct {
	XSections  []schemaSection           `json:"x-sections"`
	XActions   []schemaAction            `json:"x-actions"`
	Properties map[string]schemaProperty `json:"properties"`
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
		Icon          string `json:"icon"`
		Kind          string `json:"kind"`
		Publisher     string `json:"publisher"`
		Compatibility *struct {
			HostABI       string `json:"host_abi"`
			HostAPI       string `json:"host_api"`
			CoreSDK       string `json:"core_sdk"`
			UrmailVersion string `json:"urmail_version"`
			TestedUpTo    string `json:"tested_up_to"`
			UIContract    *int   `json:"ui_contract"`
		} `json:"compatibility"`
		I18n *struct {
			Textdomain string `json:"textdomain"`
			LocalesDir string `json:"locales_dir"`
		} `json:"i18n"`
		Wasm *struct {
			MemoryMaxMB   int `json:"memory_max_mb"`
			CallTimeoutMS int `json:"call_timeout_ms"`
			MaxInstances  int `json:"max_instances"`
		} `json:"wasm"`
		BackendHooks []json.RawMessage `json:"backend_hooks"`
		Hooks        []json.RawMessage `json:"hooks"`
		Routes       []json.RawMessage `json:"routes"`
		Frontend     json.RawMessage   `json:"frontend"`
		UISlots      json.RawMessage   `json:"ui_slots"`
		NavPlacement string            `json:"nav_placement"`
		CommandActs  json.RawMessage   `json:"command_actions"`
		HomeWidgets  json.RawMessage   `json:"home_widgets"`
		ConfigSchema jsonSchemaDoc     `json:"config_schema"`
		UserSchema   jsonSchemaDoc     `json:"user_settings_schema"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal manifest.json: %v", err)
	}

	if m.SchemaVersion != 5 {
		t.Fatalf("manifest.schema_version = %d, want 5", m.SchemaVersion)
	}
	if m.ID != "urmail-ai" {
		t.Fatalf("manifest.id = %q, want %q", m.ID, "urmail-ai")
	}
	if !semverRE.MatchString(m.Version) {
		t.Fatalf("manifest.version = %q, want MAJOR.MINOR.PATCH", m.Version)
	}
	if m.Version != "4.2.4" {
		t.Fatalf("manifest.version = %q, want %q", m.Version, "4.2.4")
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
	if m.Compatibility == nil ||
		m.Compatibility.CoreSDK != "^3.0.0" ||
		m.Compatibility.HostABI != "^3.0.0" ||
		m.Compatibility.HostAPI != "^1.0.0" ||
		m.Compatibility.UrmailVersion != ">=2.0.0 <3.0.0" ||
		m.Compatibility.TestedUpTo != "2.13.0" {
		t.Fatalf("unexpected compatibility config: %+v", m.Compatibility)
	}
	if m.Icon != "assets/icon.svg" {
		t.Fatalf("manifest.icon = %q, want %q", m.Icon, "assets/icon.svg")
	}
	if iconRaw, err := os.ReadFile(m.Icon); err != nil || !bytes.Contains(iconRaw, []byte("<svg")) {
		t.Fatalf("manifest.icon %q must exist and contain an SVG element (err=%v)", m.Icon, err)
	}
	if m.Compatibility.UIContract == nil || *m.Compatibility.UIContract != 2 {
		t.Fatalf("compatibility.ui_contract = %v, want 2", m.Compatibility.UIContract)
	}
	if m.Wasm == nil || m.Wasm.MemoryMaxMB <= 0 || m.Wasm.CallTimeoutMS <= 0 || m.Wasm.MaxInstances <= 0 {
		t.Fatalf("unexpected wasm config: %+v", m.Wasm)
	}
	if m.I18n == nil || m.I18n.Textdomain != "plugin:urmail-ai" || m.I18n.LocalesDir != "i18n" {
		t.Fatalf("unexpected i18n config: %+v", m.I18n)
	}
	if len(m.BackendHooks) > 0 || len(m.Frontend) > 0 || len(m.Hooks) > 0 || len(m.Routes) > 0 {
		t.Fatal("AI tasks must be exposed only through the v5 contract")
	}
	if len(m.ConfigSchema.XActions) > 0 {
		t.Fatal("config_schema must not declare duplicate root x-actions; keep test action in provider_credentials section only")
	}
	if len(m.ConfigSchema.XSections) == 0 || len(m.ConfigSchema.XSections[0].XActions) != 1 || m.ConfigSchema.XSections[0].XActions[0].ID != "test" {
		t.Fatalf("expected single test action in provider_credentials section, got %+v", m.ConfigSchema.XSections)
	}
	var declarations struct {
		Providers struct {
			Tasks []struct {
				TaskType string `json:"task_type"`
			} `json:"ai_tasks"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(raw, &declarations); err != nil {
		t.Fatal(err)
	}
	wanted := map[string]bool{"summary@1": true, "translate@1": true, "draft@1": true, "improve@1": true, "classify@1": true, "risk@1": true}
	for _, task := range declarations.Providers.Tasks {
		if !wanted[task.TaskType] {
			t.Fatalf("unexpected or duplicate task %q", task.TaskType)
		}
		delete(wanted, task.TaskType)
	}
	if len(wanted) > 0 {
		t.Fatalf("missing tasks %v", wanted)
	}
	if len(m.UISlots) > 0 || m.NavPlacement != "" || len(m.CommandActs) > 0 || len(m.HomeWidgets) > 0 {
		t.Fatal("deprecated v3 fields (ui_slots/nav_placement/command_actions/home_widgets) must be removed")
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
	if err != nil {
		t.Fatalf("read %s: %v", zhPath, err)
	}
	var zhMap map[string]string
	if err := json.Unmarshal(zhRaw, &zhMap); err != nil {
		t.Fatalf("unmarshal %s: %v", zhPath, err)
	}

	for k, v := range enMap {
		if strings.TrimSpace(v) == "" {
			t.Errorf("key %q has empty value in i18n/en.json", k)
		}
		if zv, ok := zhMap[k]; !ok {
			t.Errorf("key %q present in i18n/en.json but missing from i18n/zh-CN.json", k)
		} else if strings.TrimSpace(zv) == "" {
			t.Errorf("key %q has empty value in i18n/zh-CN.json", k)
		}
	}
	for k := range zhMap {
		if _, ok := enMap[k]; !ok {
			t.Errorf("key %q present in i18n/zh-CN.json but missing from i18n/en.json", k)
		}
	}

	requireKey := func(key string) {
		t.Helper()
		if _, ok := enMap[key]; !ok {
			t.Errorf("required key %q missing from i18n/en.json", key)
		}
		if _, ok := zhMap[key]; !ok {
			t.Errorf("required key %q missing from i18n/zh-CN.json", key)
		}
	}

	for _, required := range []string{
		"plugin.urmail-ai.name",
		"plugin.urmail-ai.description",
		"plugin.urmail-ai.readme",
		"plugin.ai.action.test",
		"plugin.ai.action.test_ok",
		"error.AI_PERSONAL_BYOK_DISABLED",
		"error.AI_ENDPOINT_FORBIDDEN",
	} {
		requireKey(required)
	}

	manifestRaw, err := os.ReadFile("manifest.json")
	if err != nil {
		t.Fatalf("read manifest.json: %v", err)
	}
	var manifest struct {
		Actions      []schemaAction `json:"actions"`
		ConfigSchema jsonSchemaDoc  `json:"config_schema"`
		UserSchema   jsonSchemaDoc  `json:"user_settings_schema"`
	}
	if err := json.Unmarshal(manifestRaw, &manifest); err != nil {
		t.Fatalf("unmarshal manifest.json: %v", err)
	}

	for _, act := range manifest.Actions {
		if act.LabelKey == "" {
			t.Errorf("action %q missing label_key", act.ID)
			continue
		}
		requireKey(act.LabelKey)
	}

	verifySchema := func(name string, doc jsonSchemaDoc, requireDesc bool) {
		for _, sec := range doc.XSections {
			if sec.TitleKey == "" {
				t.Errorf("%s section %q missing title_key", name, sec.ID)
			} else {
				requireKey(sec.TitleKey)
			}
			for _, act := range sec.XActions {
				if act.LabelKey == "" {
					t.Errorf("%s section %q action %q missing label_key", name, sec.ID, act.ID)
				} else {
					requireKey(act.LabelKey)
				}
			}
		}
		for field, prop := range doc.Properties {
			if prop.TitleKey == "" {
				t.Errorf("%s property %q missing title_key", name, field)
			} else {
				requireKey(prop.TitleKey)
			}
			if requireDesc {
				if prop.DescriptionKey == "" {
					t.Errorf("%s property %q missing description_key", name, field)
				} else {
					requireKey(prop.DescriptionKey)
				}
			} else if prop.DescriptionKey != "" {
				requireKey(prop.DescriptionKey)
			}
			if prop.PlaceholderKey != "" {
				requireKey(prop.PlaceholderKey)
			}
			for _, opt := range prop.Enum {
				key, ok := prop.XEnumLabelKeys[opt]
				if !ok || key == "" {
					t.Errorf("%s property %q enum option %q missing x-enum-label-keys entry", name, field, opt)
					continue
				}
				requireKey(key)
			}
		}
	}

	verifySchema("config_schema", manifest.ConfigSchema, true)
	verifySchema("user_settings_schema", manifest.UserSchema, false)
}
