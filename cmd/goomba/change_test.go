package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChangeUsage(t *testing.T) {
	p := filepath.Join(t.TempDir(), "env")
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"update", "-p", p}, "name at least one"},
		{[]string{"update", "-p", p, "--all", "x"}, "mutually exclusive"},
		{[]string{"remove", "x"}, "no environment is active"},
		{[]string{"remove", "-p", p, "-n", "x", "x"}, "-n and -p"},
		{[]string{"install", "-n", "../x", "x"}, "not an environment name"},
		{[]string{"install", "-n", "x", "x"}, "GOOMBA_ROOT"},
	} {
		code, stdout, stderr := runCLI(t, &cli{}, tc.args...)
		if code != exitUsage || !strings.Contains(stderr, tc.want) || stdout != "" {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", tc.args, code, stdout, stderr)
		}
		if strings.Contains(stderr, "goomba lock") {
			t.Errorf("%q: the usage of other commands is shown", tc.args)
		}
	}
}

// TestNamedEnvironment takes a named environment through its life with the
// commands a user types.
func TestNamedEnvironment(t *testing.T) {
	ch := newSpecChannel(t)
	c, _ := ch.cli(t)
	root := filepath.Join(t.TempDir(), "root")
	env := []string{"GOOMBA_ROOT=" + root, "PATH=/usr/bin:/bin"}
	c.environ = func() []string { return env }
	ok := func(want string, args ...string) string {
		t.Helper()
		code, stdout, stderr := runCLI(t, c, args...)
		if code != exitOK || !strings.Contains(stdout+stderr, want) {
			t.Fatalf("%q: exit %d, want %q in:\n%s%s", args, code, want, stdout, stderr)
		}
		return stdout
	}
	ok("no environments", "env", "list")
	ok("created", "create", "-y", "-n", "demo", "-c", ch.url, "ca-certificates")
	ok("demo", "env", "list")
	ok("nothing to change", "install", "-n", "demo", "ca-certificates")
	ok("dry run", "remove", "-n", "demo", "--dry-run", "ca-certificates")
	env = append(env, "CONDA_PREFIX="+filepath.Join(root, "envs", "demo"))
	ok("* demo", "env", "list")
	var list []listEntry
	if err := json.Unmarshal([]byte(ok("", "list", "--json")), &list); err != nil || len(list) == 0 {
		t.Fatalf("list --json: %v, %v", list, err)
	}
	found := false
	for _, e := range list {
		found = found || e.Name == "ca-certificates" && e.RequestedSpec == "ca-certificates" && e.SHA256 != ""
	}
	if !found {
		t.Errorf("list --json: %+v", list)
	}
	ok("changed", "remove", "ca-certificates")
	if out := ok("", "list"); strings.Contains(out, "ca-certificates") {
		t.Errorf("it is still there:\n%s", out)
	}
	code, _, stderr := runCLI(t, c, "env", "remove", "-n", "demo")
	if code != exitUsage || !strings.Contains(stderr, "--yes") {
		t.Errorf("env remove without --yes: exit %d, %s", code, stderr)
	}
	ok("demo", "env", "list")
	ok("removed", "env", "remove", "-n", "demo", "--yes")
	ok("no environments", "env", "list")
	ok("ca-certificates", "search", "-c", ch.url, "ca-certificates")
	if code, _, stderr := runCLI(t, c, "search", "-c", ch.url, "ca-certificates>=2099"); code != exitFailure || !strings.Contains(stderr, "nothing matches") {
		t.Errorf("search: exit %d, %s", code, stderr)
	}
	ok("root directory", "info")
}

// Packages pip installed for the old Python are named after a minor upgrade.
func TestWarnLeftBehind(t *testing.T) {
	p := t.TempDir()
	site := filepath.Join(p, "lib", "python3.12", "site-packages")
	if err := os.MkdirAll(filepath.Join(site, "cowsay-6.1.dist-info"), 0o755); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	c := &cli{stderr: &b}
	c.warnLeftBehind(p, "3.12", "3.12")
	c.warnLeftBehind(p, "3.11", "3.12")
	if b.Len() != 0 {
		t.Errorf("warned without a reason: %s", b.String())
	}
	c.warnLeftBehind(p, "3.12", "3.13")
	if !strings.HasSuffix(b.String(), ": cowsay\n") {
		t.Errorf("warning: %q", b.String())
	}
}
