package settings

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestACPMigrationLoadAndReload(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	original := []byte(`{"aiAgentCommand":"agent","aiAgentArgs":["a b", ""],"aiAgentModel":"old"}`)
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	s := Load(path)
	check := func(p Prefs) {
		t.Helper()
		if p.DefaultProvider != "legacy" || p.DefaultModel["legacy"] != "old" {
			t.Fatalf("migration: %#v", p)
		}
		var definition struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		}
		if err := json.Unmarshal(p.AgentACP["legacy"], &definition); err != nil || definition.Command != "agent" || len(definition.Args) != 2 || definition.Args[0] != "a b" || definition.Args[1] != "" {
			t.Fatalf("definition: %#v, %v", definition, err)
		}
	}
	check(s.Prefs)
	if got, err := os.ReadFile(path); err != nil || string(got) != string(original) {
		t.Fatalf("load changed file: %s, %v", got, err)
	}
	updated := append(original, '\n')
	if err := os.WriteFile(path, updated, 0600); err != nil {
		t.Fatal(err)
	}
	p, ok := s.Edited()
	if !ok {
		t.Fatal("reload not detected")
	}
	check(p)
	if got, err := os.ReadFile(path); err != nil || string(got) != string(updated) {
		t.Fatalf("reload changed file: %s, %v", got, err)
	}
	encoded, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"aiAgentProvider", "aiAgentCommand", "aiAgentArgs", "aiAgentModel"} {
		if _, exists := fields[key]; exists {
			t.Errorf("legacy key %s serialized", key)
		}
	}
}

func TestACPMigrationPreservesExisting(t *testing.T) {
	data := []byte(`{"agent_acp":{"legacy":{"command":"other","extra":true},"same":{"command":"agent","extra":true}},"default_provider":"legacy","default_model":{"same":"new"},"aiAgentProvider":"same","aiAgentCommand":"agent","aiAgentModel":"old"}`)
	p := Default().Prefs
	if err := json.Unmarshal(data, &p); err != nil {
		t.Fatal(err)
	}
	migrateACP(data, &p)
	if p.DefaultProvider != "legacy" || p.DefaultModel["same"] != "new" || len(p.AgentACP) != 2 || string(p.AgentACP["same"]) != `{"command":"agent","extra":true}` {
		t.Fatalf("overwritten: %#v", p)
	}

	data = []byte(`{"agent_acp":{"legacy":{"command":"other"}},"aiAgentProvider":"existing","aiAgentCommand":"agent","aiAgentModel":"old"}`)
	p = Default().Prefs
	if err := json.Unmarshal(data, &p); err != nil {
		t.Fatal(err)
	}
	migrateACP(data, &p)
	if p.DefaultProvider != "existing" || p.DefaultModel["legacy-2"] != "old" || string(p.AgentACP["legacy"]) != `{"command":"other"}` || len(p.AgentACP["legacy-2"]) == 0 {
		t.Fatalf("collision: %#v", p)
	}
}
