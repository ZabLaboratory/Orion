// Version gate (PRD-P0-3): the displayed Orion version must match VERSION.
//
// Orion has no --version flag and no ldflags version injection (Dockerfile
// builds with plain -trimpath -s -w), so the "displayed version" is the
// documented one: README.md header + Version table, and the CHANGELOG.md
// section that release.yml extracts as the GitHub Release body. A missing
// CHANGELOG section ships empty release notes — exactly what happened to
// v2.0.3 (tag pushed 2026-10-19, release body empty).
//
// This test is the Go counterpart of scripts/check-version.sh (same checks,
// runnable without git). Both must stay in sync.
package orion_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Dir(file)
}

func readFile(t *testing.T, root, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(data)
}

func TestVersionMatchesDisplayedVersion(t *testing.T) {
	root := repoRoot(t)

	version := strings.TrimSpace(readFile(t, root, "VERSION"))
	if version == "" {
		t.Fatal("VERSION is empty")
	}
	for _, part := range strings.Split(version, ".") {
		if len(part) == 0 {
			t.Fatalf("VERSION %q is not a bare x.y.z semver", version)
		}
		for _, r := range part {
			if r < '0' || r > '9' {
				t.Fatalf("VERSION %q is not a bare x.y.z semver", version)
			}
		}
	}
	if len(strings.Split(version, ".")) != 3 {
		t.Fatalf("VERSION %q is not a bare x.y.z semver", version)
	}

	readme := readFile(t, root, "README.md")
	if !strings.Contains(readme, "**Version : "+version+"**") {
		t.Errorf("README.md header does not state Version : %s", version)
	}
	if !strings.Contains(readme, "| Orion | **"+version+"**") {
		t.Errorf("README.md Version table does not list %s", version)
	}

	changelog := readFile(t, root, "CHANGELOG.md")
	if !strings.Contains(changelog, "## ["+version+"]") {
		t.Errorf("CHANGELOG.md has no '## [%s]' section (release would ship empty notes)", version)
	}

	for _, doc := range []string{
		"README.md", "docs/README.md", "ARCHITECTURE.md",
		"docs/architecture/overview.md", "CLAUDE.md",
		"WORK-ITEMS.md", "docs/WORK-ITEMS.md",
	} {
		if strings.Contains(readFile(t, root, doc), "dérive de version") {
			t.Errorf("%s still carries a stale 'dérive de version' note", doc)
		}
	}
}
