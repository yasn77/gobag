package skills

import (
	"os"
	"testing"
)

func TestSkillsLifecycle(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()

	targets, err := ResolveTargets("all", "user", "", home, work)
	if err != nil || len(targets) != 4 {
		t.Fatalf("ResolveTargets(user, all) = %d, err=%v", len(targets), err)
	}
	for _, tg := range targets {
		if tg.Installed {
			t.Fatalf("expected uninstalled initially: %+v", tg)
		}
	}

	installed, err := Install(targets)
	if err != nil || len(installed) != 4 {
		t.Fatalf("Install failed: %d %v", len(installed), err)
	}

	// Re-resolve shows installed & up to date
	rechecked, err := ResolveTargets("all", "user", "", home, work)
	if err != nil {
		t.Fatal(err)
	}
	for _, tg := range rechecked {
		if !tg.Installed || !tg.UpToDate {
			t.Fatalf("expected installed & up to date: %+v", tg)
		}
	}

	// Modify one installed skill to simulate stale version, then run Update
	if err := os.WriteFile(rechecked[0].SkillFile, []byte("outdated skill"), 0o644); err != nil {
		t.Fatal(err)
	}
	stale, err := ResolveTargets("all", "user", "", home, work)
	if err != nil || stale[0].UpToDate {
		t.Fatalf("expected stale skill detection: %+v %v", stale[0], err)
	}
	updated, err := Update(stale)
	if err != nil || len(updated) != 1 || !updated[0].UpToDate {
		t.Fatalf("Update failed: %+v %v", updated, err)
	}

	// Remove all
	fresh, _ := ResolveTargets("all", "user", "", home, work)
	removed, err := Remove(fresh)
	if err != nil || len(removed) != 4 {
		t.Fatalf("Remove failed: %d %v", len(removed), err)
	}

	// Project scope & custom dir & invalid inputs
	projTargets, err := ResolveTargets("agents", "project", "", home, work)
	if err != nil || len(projTargets) != 1 {
		t.Fatalf("project scope failed: %+v %v", projTargets, err)
	}
	customTargets, err := ResolveTargets("", "", t.TempDir(), home, work)
	if err != nil || len(customTargets) != 1 {
		t.Fatalf("custom dir failed: %+v %v", customTargets, err)
	}
	if _, err := ResolveTargets("bogus", "user", "", home, work); err == nil {
		t.Fatal("expected error for unknown agent")
	}
	if _, err := ResolveTargets("all", "badscope", "", home, work); err == nil {
		t.Fatal("expected error for invalid scope")
	}
	// Empty defaults + no-op Update and Remove on uninstalled targets
	defTargets, err := ResolveTargets("", "", "", home, work)
	if err != nil || len(defTargets) != 4 {
		t.Fatalf("default ResolveTargets failed: %d %v", len(defTargets), err)
	}
	if up, err := Update(defTargets); err != nil || len(up) != 0 {
		t.Fatalf("no-op Update = %d %v", len(up), err)
	}
	if rm, err := Remove(defTargets); err != nil || len(rm) != 0 {
		t.Fatalf("no-op Remove = %d %v", len(rm), err)
	}
}
