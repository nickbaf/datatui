package main

import (
	"debug/buildinfo"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
	"time"
)

func TestResolveVersion(t *testing.T) {
	bi := func(v string) func() (*debug.BuildInfo, bool) {
		return func() (*debug.BuildInfo, bool) { return &debug.BuildInfo{Main: debug.Module{Version: v}}, true }
	}
	none := func() (*debug.BuildInfo, bool) { return nil, false }
	cases := []struct {
		ldflags string
		read    func() (*debug.BuildInfo, bool)
		want    string
	}{
		{"v1.2.3", bi("v9.9.9"), "v1.2.3"}, // -ldflags wins
		{"dev", bi("v1.4.0"), "v1.4.0"},    // go install module@v1.4.0
		{"dev", bi("(devel)"), "dev"},
		{"dev", bi(""), "dev"},
		{"dev", none, "dev"},
	}
	for _, c := range cases {
		if got := resolveVersion(c.ldflags, c.read); got != c.want {
			t.Errorf("resolveVersion(%q) = %q, want %q", c.ldflags, got, c.want)
		}
	}
}

// A plain build (what `go install module@vX` does) embeds the module version
// in build info; --version must report it rather than "dev".
func TestVersionFallsBackToBuildInfo(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	bin := filepath.Join(t.TempDir(), "datatui")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	bi, err := buildinfo.ReadFile(bin)
	if err != nil {
		t.Fatal(err)
	}
	modVer := bi.Main.Version
	if modVer == "" || modVer == "(devel)" {
		t.Skipf("no module version stamped (%q)", modVer)
	}
	out, err := exec.Command(bin, "--version").Output()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(out)); !strings.Contains(got, modVer) {
		t.Fatalf("--version = %q; build info has module version %q", got, modVer)
	}
}

func TestSinceFlagMapping(t *testing.T) {
	if got := dockerSince(0); got != "0" {
		t.Errorf("dockerSince(0) = %q, want \"0\" (docker's all-history spelling)", got)
	}
	if got := dockerSince(10 * time.Minute); got != "10m0s" {
		t.Errorf("dockerSince(10m) = %q", got)
	}
	if got := k8sSince(0); got >= 0 {
		t.Errorf("k8sSince(0) = %v, want negative (all history)", got)
	}
	if got := k8sSince(time.Hour); got != time.Hour {
		t.Errorf("k8sSince(1h) = %v", got)
	}
}

// captureStderr runs f with os.Stderr redirected and returns what it wrote.
func captureStderr(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = w
	f()
	w.Close()
	os.Stderr = old
	out, _ := io.ReadAll(r)
	return string(out)
}

func TestFlagErrorNotReportedTwice(t *testing.T) {
	for _, args := range [][]string{{"--bogus"}, {"docker", "--since=abc"}} {
		var err error
		out := captureStderr(t, func() { err = run(args) })
		if err == nil {
			t.Fatalf("%v: expected error", args)
		}
		// main prints err itself; run must not have printed it (or usage) already.
		if out != "" {
			t.Fatalf("%v: run wrote to stderr before main prints the error:\n%s", args, out)
		}
		if !strings.Contains(err.Error(), "datatui -h") {
			t.Errorf("%v: error %q lacks a usage hint", args, err)
		}
	}
	out := captureStderr(t, func() {
		if err := run([]string{"-h"}); err != nil {
			t.Errorf("-h: %v", err)
		}
	})
	if !strings.Contains(out, "USAGE") {
		t.Fatalf("-h did not print usage:\n%s", out)
	}
}
