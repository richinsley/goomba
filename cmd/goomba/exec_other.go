//go:build !unix

package main

import (
	"errors"
	"fmt"
)

func execProgram(exe string, args, env []string) error {
	return fmt.Errorf("run %s: %w on this platform", exe, errors.ErrUnsupported)
}
