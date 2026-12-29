package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const copiedHeader = "// Code copied from the core by tools/corecopy.sh. DO NOT EDIT.\n"

// coreDir is the core checkout corecopy reads: $ANTRESOL_CORE, else the
// core repository this module sits in (git's top level holding addonkit/),
// else "" (none).
func coreDir() string {
	if d := os.Getenv("ANTRESOL_CORE"); d != "" {
		return d
	}
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return ""
	}
	top := strings.TrimSpace(string(out))
	if _, err := os.Stat(filepath.Join(top, "addonkit", "go.mod")); err != nil {
		return ""
	}
	return top
}

// TestCorecopyInSync: internal/corecopy is what tools/corecopy.sh makes of
// the core checkout today.
func TestCorecopyInSync(t *testing.T) {
	core := coreDir()
	if core == "" {
		t.Skip("no core checkout (ANTRESOL_CORE)")
	}
	if fi, err := os.Stat(filepath.Join(core, "internal")); err != nil || !fi.IsDir() {
		t.Skipf("no core checkout at %s (ANTRESOL_CORE)", core)
	}
	out, err := exec.Command("sh", "tools/corecopy.sh", "--check", core).CombinedOutput()
	if err != nil {
		t.Fatalf("corecopy --check: %v\n%s", err, out)
	}
}

// fakeModule makes a module dir with this tools/corecopy.sh and the given
// list, and a core dir with the given internal/ files.
func fakeModule(t *testing.T, list string, core map[string]string) (mod, coreRoot string) {
	t.Helper()
	root := t.TempDir()
	mod, coreRoot = filepath.Join(root, "mod"), filepath.Join(root, "core")
	script, err := os.ReadFile("tools/corecopy.sh")
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(mod, "tools/corecopy.sh"), string(script))
	write(t, filepath.Join(mod, "tools/corecopy.list"), list)
	for name, body := range core {
		write(t, filepath.Join(coreRoot, "internal", name), body)
	}
	return mod, coreRoot
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func corecopy(t *testing.T, mod string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("sh", append([]string{filepath.Join(mod, "tools/corecopy.sh")}, args...)...)
	cmd.Dir = t.TempDir() // the script must not depend on the caller's directory
	cmd.Env = append(os.Environ(), "ANTRESOL_CORE=")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestCorecopyClosure(t *testing.T) {
	mod, core := fakeModule(t, "a/*.go\n", map[string]string{
		"a/a.go": "package a\n\nimport \"github.com/antresol-app/antresol/internal/b\"\n\nvar X = b.Y\n",
		"b/b.go": "package b\n\nvar Y = 1\n",
	})
	out, err := corecopy(t, mod, core)
	if err == nil || !strings.Contains(out, "internal/b") {
		t.Fatalf("want a closure failure naming internal/b, got %v:\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(mod, "internal/corecopy")); !os.IsNotExist(err) {
		t.Fatalf("a refused copy wrote internal/corecopy: %v", err)
	}
}

func TestCorecopyDropsSourcesTag(t *testing.T) {
	mod, core := fakeModule(t, "# helpers\na/*.go b/b.go\n", map[string]string{
		"a/a.go":      "//go:build sources\n\n// Package a is a.\npackage a\n\nimport \"github.com/antresol-app/antresol/internal/b\"\n\nvar X = b.Y\n",
		"a/a_test.go": "package a\n",
		"a/u_unix.go": "//go:build unix\n\npackage a\n",
		"b/b.go":      "package b\n\nvar Y = 1\n",
	})
	if out, err := corecopy(t, mod, core); err != nil {
		t.Fatalf("corecopy: %v\n%s", err, out)
	}
	got, err := os.ReadFile(filepath.Join(mod, "internal/corecopy/a/a.go"))
	if err != nil {
		t.Fatal(err)
	}
	want := copiedHeader + "\n// Package a is a.\npackage a\n\nimport \"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/b\"\n\nvar X = b.Y\n"
	if string(got) != want {
		t.Fatalf("a.go:\n%s\nwant:\n%s", got, want)
	}
	if u, _ := os.ReadFile(filepath.Join(mod, "internal/corecopy/a/u_unix.go")); string(u) != copiedHeader+"\n//go:build unix\n\npackage a\n" {
		t.Fatalf("u_unix.go keeps its other build line:\n%s", u)
	}
	if _, err := os.Stat(filepath.Join(mod, "internal/corecopy/a/a_test.go")); !os.IsNotExist(err) {
		t.Fatalf("a test file was copied: %v", err)
	}
	if out, err := corecopy(t, mod, "--check", core); err != nil {
		t.Fatalf("--check right after a copy: %v\n%s", err, out)
	}
	// drift: the core changes, the copy does not
	write(t, filepath.Join(core, "internal/b/b.go"), "package b\n\nvar Y = 2\n")
	if out, err := corecopy(t, mod, "--check", core); err == nil || !strings.Contains(out, "b/b.go") {
		t.Fatalf("--check after a core change: want a failure naming b/b.go, got %v:\n%s", err, out)
	}
}

// A file the sources build leaves out (//go:build !sources) or a build line
// that only partly names sources is refused: it needs a conscious choice.
func TestCorecopyRefusesOtherSourcesLines(t *testing.T) {
	for _, line := range []string{"//go:build !sources", "//go:build sources && unix"} {
		mod, core := fakeModule(t, "a/*.go\n", map[string]string{"a/a.go": line + "\n\npackage a\n"})
		if out, err := corecopy(t, mod, core); err == nil || !strings.Contains(out, "a/a.go") {
			t.Fatalf("%s: want a refusal naming a/a.go, got %v:\n%s", line, err, out)
		}
	}
}

// Files the family alone named in the core are never copied: a glob passes
// over them, naming one is refused.
func TestCorecopyFamilyOnlyFiles(t *testing.T) {
	core := map[string]string{
		"events/bus.go":           "package events\n",
		"events/types_full.go":    "//go:build sources\n\npackage events\n",
		"library/model.go":        "package library\n",
		"library/torrent_full.go": "//go:build sources\n\npackage library\n",
	}
	mod, root := fakeModule(t, "events/*.go library/*.go\n", core)
	if out, err := corecopy(t, mod, root); err != nil {
		t.Fatalf("globs: %v\n%s", err, out)
	}
	for _, f := range []string{"events/types_full.go", "library/torrent_full.go"} {
		if _, err := os.Stat(filepath.Join(mod, "internal/corecopy", f)); !os.IsNotExist(err) {
			t.Fatalf("%s copied: %v", f, err)
		}
	}
	if _, err := os.Stat(filepath.Join(mod, "internal/corecopy/events/bus.go")); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"events/types_full.go", "library/torrent_full.go"} {
		mod, root := fakeModule(t, "events/bus.go library/model.go "+f+"\n", core)
		if out, err := corecopy(t, mod, root); err == nil || !strings.Contains(out, f) {
			t.Fatalf("naming %s: want a refusal, got %v:\n%s", f, err, out)
		}
	}
}

func TestCorecopyGlobMatchingNothing(t *testing.T) {
	mod, core := fakeModule(t, "a/*.go nope/*.go\n", map[string]string{"a/a.go": "package a\n"})
	if out, err := corecopy(t, mod, core); err == nil || !strings.Contains(out, "nope/*.go") {
		t.Fatalf("want a failure naming nope/*.go, got %v:\n%s", err, out)
	}
}
