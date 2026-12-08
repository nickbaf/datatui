package main

// Guards for the repository's build and release tooling (Makefile, CI
// workflows, GoReleaser config). These read the files as text so they run
// without the tools installed; when goreleaser is on PATH the real
// `goreleaser check` is run too.

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

func readRepoFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// makeTarget returns the recipe lines of a Makefile target.
func makeTarget(t *testing.T, mk, name string) string {
	t.Helper()
	i := strings.Index(mk, "\n"+name+":")
	if i < 0 {
		t.Fatalf("Makefile has no %q target", name)
	}
	body := mk[i+1:]
	if j := strings.Index(body, "\n\n"); j >= 0 {
		body = body[:j]
	}
	return body
}

// makeVar returns the value of a `NAME ?= value` / `NAME := value` assignment.
func makeVar(t *testing.T, mk, name string) string {
	t.Helper()
	m := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(name) + `\s*[?:]?=\s*(\S+)\s*$`).FindStringSubmatch(mk)
	if m == nil {
		t.Fatalf("Makefile does not define %s", name)
	}
	return m[1]
}

// .golangci.yml and the PR template both promise that `make lint` runs
// golangci-lint, so the local target must match what CI enforces.
func TestMakeLintRunsGolangciLint(t *testing.T) {
	cfg := readRepoFile(t, ".golangci.yml")
	if !strings.Contains(cfg, "make lint") {
		t.Skip("config no longer references make lint")
	}
	body := makeTarget(t, readRepoFile(t, "Makefile"), "lint")
	if !strings.Contains(body, "golangci-lint") {
		t.Fatalf(".golangci.yml says 'Run with make lint' but the lint target never runs golangci-lint:\n%s", body)
	}
}

// Linters must be pinned so a new upstream release cannot break CI on an
// unchanged commit, and CI must use the same versions as `make lint`.
func TestLintToolsArePinned(t *testing.T) {
	mk := readRepoFile(t, "Makefile")
	ci := readRepoFile(t, ".github/workflows/ci.yml")
	for file, s := range map[string]string{"Makefile": mk, "ci.yml": ci} {
		if strings.Contains(s, "@latest") {
			t.Errorf("%s installs a tool @latest; pin a version", file)
		}
		if regexp.MustCompile(`(?m)^\s*version:\s*['"]?latest['"]?\s*$`).MatchString(s) {
			t.Errorf("%s uses `version: latest`; pin a version", file)
		}
	}

	sc := makeVar(t, mk, "STATICCHECK_VERSION")
	if !strings.Contains(ci, "honnef.co/go/tools/cmd/staticcheck@"+sc) {
		t.Errorf("ci.yml staticcheck is not pinned to the Makefile's %s", sc)
	}
	gl := makeVar(t, mk, "GOLANGCI_LINT_VERSION")
	if !regexp.MustCompile(`(?m)^\s*version:\s*['"]?` + regexp.QuoteMeta(gl) + `['"]?\s*$`).MatchString(ci) {
		t.Errorf("ci.yml golangci-lint is not pinned to the Makefile's %s", gl)
	}
}

// GoReleaser v2.10+ deprecated `brews` for prebuilt binaries; `goreleaser
// check` then exits non-zero. The tap must be published as a cask, and the
// cask must strip macOS quarantine because the binaries are unsigned.
func TestGoreleaserUsesHomebrewCasks(t *testing.T) {
	cfg := readRepoFile(t, ".goreleaser.yaml")
	if regexp.MustCompile(`(?m)^brews:`).MatchString(cfg) {
		t.Error(".goreleaser.yaml uses the deprecated `brews` block; use `homebrew_casks`")
	}
	if !regexp.MustCompile(`(?m)^homebrew_casks:`).MatchString(cfg) {
		t.Fatal(".goreleaser.yaml has no `homebrew_casks` block")
	}
	if !regexp.MustCompile(`(?m)^\s+install_steps:`).MatchString(cfg) || !strings.Contains(cfg, "com.apple.quarantine") {
		t.Error("homebrew cask does not remove the macOS quarantine attribute (hooks.post.install_steps) from the unsigned binary")
	}
	if regexp.MustCompile(`(?m)^\s+(install|uninstall):`).MatchString(cfg) {
		t.Error("homebrew cask uses deprecated hooks install/uninstall; use install_steps/uninstall_steps")
	}
}

func TestGoreleaserCheck(t *testing.T) {
	bin, err := exec.LookPath("goreleaser")
	if err != nil {
		t.Skip("goreleaser not installed")
	}
	out, err := exec.Command(bin, "check").CombinedOutput()
	if err != nil {
		t.Fatalf("goreleaser check failed: %v\n%s", err, out)
	}
}
