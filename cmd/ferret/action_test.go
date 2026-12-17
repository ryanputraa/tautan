package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// actionStep returns the shell script of the named step in action.yml.
func actionStep(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "action.yml"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	inStep := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "- name: ") {
			inStep = trimmed == "- name: "+name
			continue
		}
		if !inStep || !strings.HasPrefix(trimmed, "run:") {
			continue
		}
		if v := strings.TrimSpace(strings.TrimPrefix(trimmed, "run:")); v != "|" {
			return v
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		var script []string
		for _, l := range lines[i+1:] {
			if strings.TrimSpace(l) != "" && len(l)-len(strings.TrimLeft(l, " ")) <= indent {
				break
			}
			script = append(script, strings.TrimSpace(l))
		}
		return strings.Join(script, "\n")
	}
	t.Fatalf("no step %q with a run script in action.yml", name)
	return ""
}

// The action splits its args input on spaces, but a pattern in it must reach Ferret as written,
// not be expanded by the shell into the files it happens to match.
func TestActionPassesPatternsThrough(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the action's shell steps are tested on Unix")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}
	script := actionStep(t, "Check links")
	dir := t.TempDir()
	for _, name := range []string{"a.md", "b.md"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(bash, "-c", `ferret() { printf '%s\n' "$@"; }`+"\n"+script)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "ARGS=-offline -exclude *.md -ignore ^https://x\\.dev/.* .")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	got := strings.Split(strings.TrimSpace(string(out)), "\n")
	want := []string{"-offline", "-exclude", "*.md", "-ignore", `^https://x\.dev/.*`, "."}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ferret got %q, want %q", got, want)
	}
}
