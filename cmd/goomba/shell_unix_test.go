//go:build unix

package main

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// shellEnv makes environments with a program "which-env" and activation
// scripts, one of them at a path a shell would trip over.
func shellEnv(t *testing.T, prefix string) {
	t.Helper()
	write := func(name, text string, mode os.FileMode) {
		p := filepath.Join(prefix, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	write("conda-meta/history", "==> x <==\n", 0o644)
	write("bin/which-env", "#!/bin/sh\necho \"$CONDA_DEFAULT_ENV|$1\"\n", 0o755)
	write("bin/not-a-program", "x", 0o644)
	write("etc/conda/activate.d/a.sh", "export FROM_SCRIPT=1\n", 0o644)
	write("etc/conda/deactivate.d/a.sh", "unset FROM_SCRIPT\n", 0o644)
}

func TestRun(t *testing.T) {
	root := t.TempDir()
	prefix := filepath.Join(root, "envs", "demo")
	shellEnv(t, prefix)
	var exe string
	var argv, env []string
	c := &cli{
		environ: func() []string {
			return []string{"GOOMBA_ROOT=" + root, "KEEP=1", "PATH=/old/bin:relative:/usr/bin", "CONDA_PREFIX=/old"}
		},
		exec: func(e string, a, v []string) error { exe, argv, env = e, a, v; return nil },
	}
	// Flags after the program's name are the program's.
	if code, _, stderr := runCLI(t, c, "run", "-n", "demo", "which-env", "-n", "--", "x"); code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if exe != filepath.Join(prefix, "bin", "which-env") || strings.Join(argv, " ") != "which-env -n -- x" {
		t.Errorf("runs %s %q", exe, argv)
	}
	want := []string{"GOOMBA_ROOT=" + root, "KEEP=1", "PATH=" + prefix + "/bin:relative:/usr/bin", "CONDA_PREFIX=" + prefix, "CONDA_DEFAULT_ENV=demo", "CONDA_SHLVL=1"}
	if strings.Join(env, "\n") != strings.Join(want, "\n") {
		t.Errorf("environment:\n%s\nwant:\n%s", strings.Join(env, "\n"), strings.Join(want, "\n"))
	}
	for _, args := range [][]string{
		{"run", "-n", "demo", "not-a-program"},
		{"run", "-n", "demo", "no-such-program"},
		{"run", "-n", "other", "which-env"},
	} {
		exe = ""
		if code, _, _ := runCLI(t, c, args...); code != exitFailure || exe != "" {
			t.Errorf("%q: exit %d, runs %q", args, code, exe)
		}
	}
}

// The code activate prints does what it says in real shells, and nothing
// in a path or a name is expanded.
func TestActivateInShells(t *testing.T) {
	base := t.TempDir()
	odd := filepath.Join(base, "it's $(touch pwned) `id`")
	shellEnv(t, odd)
	shellEnv(t, filepath.Join(base, "envs", "demo"))
	var environ []string
	c := &cli{environ: func() []string { return environ }}
	for _, shell := range []string{"sh", "bash", "zsh"} {
		path, err := exec.LookPath(shell)
		if err != nil {
			t.Logf("no %s", shell)
			continue
		}
		for _, scripts := range []bool{false, true} {
			environ = []string{"GOOMBA_ROOT=" + base, "PATH=/usr/bin:/bin"}
			code := func(args ...string) string {
				t.Helper()
				status, stdout, stderr := runCLI(t, c, args...)
				if status != exitOK {
					t.Fatalf("%q: %s", args, stderr)
				}
				return stdout
			}
			flags := []string{}
			if scripts {
				flags = []string{"--run-scripts"}
			}
			one := code(append([]string{"activate", odd}, flags...)...)
			environ = append(environ, "CONDA_PREFIX="+odd, "PATH="+odd+"/bin:/usr/bin:/bin")
			if scripts {
				environ = append(environ, "_GOOMBA_SCRIPTS=1")
			}
			two := code(append([]string{"activate", "demo"}, flags...)...)
			environ = append(environ, "CONDA_PREFIX="+filepath.Join(base, "envs", "demo"), "PATH="+base+"/envs/demo/bin:/usr/bin:/bin")
			off := code("deactivate")
			show := `echo "$CONDA_PREFIX|$PATH|$PS1|${FROM_SCRIPT-none}"` + "\n"
			cmd := exec.Command(path)
			cmd.Dir = base
			cmd.Env = []string{"PATH=/usr/bin:/bin"}
			quoted := func(s string) string { return "eval " + shellQuote(s) + "\n" }
			cmd.Stdin = strings.NewReader("set -u\nPS1='$ '\n" + quoted(one) + "echo \"$CONDA_PREFIX|${FROM_SCRIPT-none}\"\n" + quoted(two) + "which-env x\n" + show + quoted(off) + `echo "${CONDA_PREFIX-unset}|$PATH|$PS1|${FROM_SCRIPT-none}"` + "\n")
			out, err := cmd.CombinedOutput()
			from := "none"
			if scripts {
				from = "1"
			}
			demo := filepath.Join(base, "envs", "demo")
			want := odd + "|" + from + "\ndemo|x\n" + demo + "|" + demo + "/bin:/usr/bin:/bin|(demo) $ |" + from + "\nunset|/usr/bin:/bin|$ |none\n"
			if err != nil || string(out) != want {
				t.Errorf("%s, scripts %v: %v\n%s\nwant:\n%s", shell, scripts, err, out, want)
			}
		}
	}
	if _, err := os.Lstat(filepath.Join(base, "pwned")); err == nil {
		t.Error("a path was run as code")
	}
	// The usage must not be evaluated.
	if code, stdout, _ := runCLI(t, c, "activate", "-h"); code == exitOK || stdout != "" {
		t.Errorf("activate -h: exit %d, stdout %q", code, stdout)
	}
}

// TestExecSignalsChild is the child of TestExecSignals.
func TestExecSignalsChild(t *testing.T) {
	if os.Getenv("GOOMBA_TEST_EXEC") == "" {
		t.Skip("child of TestExecSignals")
	}
	_, stop := signalContext(context.Background(), io.Discard)
	defer stop()
	t.Fatal(execProgram("/bin/sh", []string{"sh", "-c", os.Getenv("GOOMBA_TEST_EXEC")}, os.Environ()))
}

// A program goomba run starts must not inherit the signals goomba ignores
// or catches: "goomba run yes | head" has to end quietly, by the signal.
func TestExecSignals(t *testing.T) {
	for name, sig := range map[string]syscall.Signal{"PIPE": syscall.SIGPIPE, "TERM": syscall.SIGTERM, "HUP": syscall.SIGHUP} {
		cmd := exec.Command(os.Args[0], "-test.run=^TestExecSignalsChild$")
		cmd.Env = append(os.Environ(), "GOOMBA_TEST_EXEC=kill -s "+name+" $$; echo survived")
		out, err := cmd.CombinedOutput()
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Errorf("SIG%s: %v: %s", name, err, out)
			continue
		}
		if st := ee.Sys().(syscall.WaitStatus); !st.Signaled() || st.Signal() != sig {
			t.Errorf("SIG%s: %v: %s", name, err, out)
		}
	}
}
