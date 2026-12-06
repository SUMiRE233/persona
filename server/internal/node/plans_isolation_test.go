package node

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// X10: plan isolation writes a per-session plans directory under the cwd and a merged settings file whose
// plansDirectory is relative to the project root; an existing settings object is preserved.
func TestPrepareClaudePlansIsolation(t *testing.T) {
	cwd := t.TempDir()
	nodeDir := t.TempDir()
	const id = "session-abc123"

	// An existing launch settings file with env/hooks keys must be merged, not replaced.
	existing := filepath.Join(nodeDir, "existing-settings.json")
	if err := os.WriteFile(existing, []byte(`{"env":{"FOO":"bar"},"hooks":{"x":[]}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	settingsPath, plansDir, err := prepareClaudePlansIsolation(nodeDir, cwd, id, existing)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if settingsPath != claudePlanSettingsPath(nodeDir, id) {
		t.Fatalf("settings path = %q", settingsPath)
	}
	wantPlansDir := filepath.Join(cwd, ".persona", "plans", id)
	if plansDir != wantPlansDir {
		t.Fatalf("plans dir = %q, want %q", plansDir, wantPlansDir)
	}
	if info, err := os.Stat(plansDir); err != nil || !info.IsDir() {
		t.Fatalf("plans dir not created: %v", err)
	}

	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	var merged map[string]any
	if err := json.Unmarshal(raw, &merged); err != nil {
		t.Fatalf("settings JSON invalid: %v (%s)", err, raw)
	}
	if got := merged["plansDirectory"]; got != ".persona/plans/"+id {
		t.Fatalf("plansDirectory = %v, want relative .persona/plans/%s", got, id)
	}
	env, _ := merged["env"].(map[string]any)
	if env["FOO"] != "bar" {
		t.Fatalf("existing settings were not merged: %s", raw)
	}
	// The original shared settings file is untouched.
	if rawExisting, _ := os.ReadFile(existing); !strings.Contains(string(rawExisting), `"FOO"`) {
		t.Fatal("the original settings file must not be modified")
	}

	// The settings value is a relative path with forward slashes even on a Windows-style join.
	if strings.Contains(merged["plansDirectory"].(string), string(filepath.Separator)) && filepath.Separator != '/' {
		t.Fatalf("plansDirectory must use slashes: %v", merged["plansDirectory"])
	}
}

// Cleanup removes only the closed session's plan directory and settings file; a sibling active session survives.
func TestRemoveClaudePlansIsolationPrecise(t *testing.T) {
	cwd := t.TempDir()
	nodeDir := t.TempDir()
	closedID, activeID := "closed-session", "active-session"

	closedSettings, closedPlans, err := prepareClaudePlansIsolation(nodeDir, cwd, closedID, "")
	if err != nil {
		t.Fatal(err)
	}
	activeSettings, activePlans, err := prepareClaudePlansIsolation(nodeDir, cwd, activeID, "")
	if err != nil {
		t.Fatal(err)
	}
	// Simulate plan files left by Claude in each session directory.
	if err := os.WriteFile(filepath.Join(closedPlans, "plan-1.md"), []byte("closed plan"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(activePlans, "plan-2.md"), []byte("active plan"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := removeClaudePlansIsolation(nodeDir, cwd, closedID); err != nil {
		t.Fatalf("remove closed: %v", err)
	}
	if _, err := os.Stat(closedPlans); !os.IsNotExist(err) {
		t.Fatalf("closed session plans dir still exists: %v", err)
	}
	if _, err := os.Stat(closedSettings); !os.IsNotExist(err) {
		t.Fatalf("closed settings file still exists: %v", err)
	}
	if _, err := os.Stat(activePlans); err != nil {
		t.Fatalf("active session plans dir must survive: %v", err)
	}
	if _, err := os.Stat(activeSettings); err != nil {
		t.Fatalf("active session settings must survive: %v", err)
	}
	if raw, err := os.ReadFile(filepath.Join(activePlans, "plan-2.md")); err != nil || string(raw) != "active plan" {
		t.Fatalf("active session plan file lost: %s %v", raw, err)
	}

	// Removing again is idempotent.
	if err := removeClaudePlansIsolation(nodeDir, cwd, closedID); err != nil {
		t.Fatalf("second remove: %v", err)
	}
}

func TestSafePlanID(t *testing.T) {
	cases := map[string]string{
		"abc123":               "abc123",
		"uuid-with-dashes":     "uuid-with-dashes",
		"weird/id with spaces": "weird_id_with_spaces",
		"":                     "session",
		"../../etc":            "______etc", // dots and separators are all neutralized
	}
	for in, want := range cases {
		if got := safePlanID(in); got != want {
			t.Errorf("safePlanID(%q) = %q, want %q", in, got, want)
		}
	}
}

// Empty inputs are a no-op rather than creating paths relative to the working directory.
func TestPrepareClaudePlansIsolationEmpty(t *testing.T) {
	if p, d, err := prepareClaudePlansIsolation(t.TempDir(), "", "id", ""); err != nil || p != "" || d != "" {
		t.Fatalf("empty cwd = (%q,%q,%v)", p, d, err)
	}
	if err := removeClaudePlansIsolation(t.TempDir(), "", "id"); err != nil {
		t.Fatalf("remove with empty cwd should only touch settings: %v", err)
	}
}
