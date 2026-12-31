package main

import (
	"bytes"
	"context"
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
		{[]string{"remove", "-p", p, "x"}, "--dry-run"},
		{[]string{"update", "-p", p, "--all"}, "--dry-run"},
		{[]string{"install", "-p", p, "x"}, "--dry-run"},
		{[]string{"update", "--dry-run", "-p", p}, "name at least one"},
		{[]string{"update", "--dry-run", "-p", p, "--all", "x"}, "mutually exclusive"},
		{[]string{"remove", "--dry-run", "x"}, "-p"},
	} {
		var out, errb bytes.Buffer
		c := &cli{stdout: &out, stderr: &errb}
		if code := c.run(context.Background(), tc.args); code != 2 || !strings.Contains(errb.String(), tc.want) || out.Len() != 0 {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", tc.args, code, out.String(), errb.String())
		}
	}
}
