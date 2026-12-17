package main

import (
	"bytes"
	"context"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runMain(t *testing.T, dir string, args ...string) (int, string, string) {
	t.Helper()
	t.Chdir(dir)
	t.Setenv("GITHUB_ACTIONS", "")
	var out, errOut bytes.Buffer
	code := Main(context.Background(), args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestVersionAndHelp(t *testing.T) {
	if code, out, _ := runMain(t, t.TempDir(), "-version"); code != 0 || out != "ferret dev\n" {
		t.Fatalf("version: %d %q", code, out)
	}
	if code, out, _ := runMain(t, t.TempDir(), "-h"); code != 0 || !strings.Contains(out, "Usage:") ||
		!strings.Contains(out, "Exit status:") {
		t.Fatalf("help: %d %q", code, out)
	}
	for _, args := range [][]string{
		{"-nope"}, {"-accept", "abc"}, {"-accept", "403x"}, {"-accept", "42"},
		{"-concurrency", "0"}, {"-per-host", "-1"}, {"-retries", "-2"},
	} {
		code, _, errOut := runMain(t, t.TempDir(), args...)
		if code != 2 || !strings.Contains(errOut, "ferret") {
			t.Errorf("%v: exit %d, stderr %q", args, code, errOut)
		}
	}
}

func TestUsageListsEveryFlag(t *testing.T) {
	fs := flag.NewFlagSet("ferret", flag.ContinueOnError)
	defineFlags(fs)
	fs.VisitAll(func(f *flag.Flag) {
		if !strings.Contains(usage, "\n  -"+f.Name+" ") {
			t.Errorf("-%s is missing from the usage text", f.Name)
		}
	})
}

func TestFlagsAfterPaths(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.md"), []byte("[web](https://site.dev/x) [b](b.md)\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "-odd.md"), []byte("ok\n"), 0o644)
	code, out, _ := runMain(t, dir, "a.md", "-offline", "-format", "github")
	if code != 1 || !strings.Contains(out, "::error file=a.md,line=1,col=31") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	code, out, _ = runMain(t, dir, "-offline", "--", "-odd.md")
	if code != 0 || !strings.Contains(out, "in 1 file") {
		t.Fatalf("after --: exit %d:\n%s", code, out)
	}
}

func TestOfflineRunWithConfigFile(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Hi\n[a](a.md) [b](missing.md) [c](https://site.dev/x)\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "a.md"), []byte("ok\n"), 0o644)

	code, out, _ := runMain(t, dir, "-offline")
	if code != 1 || !strings.Contains(out, "2:15     ✗ missing.md  file not found: missing.md") {
		t.Fatalf("exit %d:\n%s", code, out)
	}

	os.WriteFile(filepath.Join(dir, ".ferret.json"), []byte(`{"ignore": ["missing"]}`), 0o644)
	code, out, _ = runMain(t, dir, "-offline", "-format", "github")
	if code != 0 || out != "Checked 1 link in 2 files: all good. (2 skipped)\n" {
		t.Fatalf("with config, exit %d:\n%q", code, out)
	}

	os.WriteFile(filepath.Join(dir, ".ferret.json"), []byte(`{"ignored": []}`), 0o644)
	if code, _, errOut := runMain(t, dir, "-offline"); code != 2 || !strings.Contains(errOut, "unknown field") {
		t.Fatalf("bad config: %d %q", code, errOut)
	}
	if code, _, errOut := runMain(t, dir, "-config", "nope.json"); code != 2 || errOut == "" {
		t.Fatalf("missing config: %d %q", code, errOut)
	}
}
