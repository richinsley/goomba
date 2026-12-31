//go:build unix

package main

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"
)

// execProgram replaces this process with the program exe. The program must
// not inherit goomba's signal settings: an ignored signal stays ignored.
func execProgram(exe string, args, env []string) error {
	signal.Reset()
	// Reset does not undo Ignore for SIGPIPE. A signal that is handled goes
	// back to its default in the new program.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
	if err := syscall.Exec(exe, args, env); err != nil {
		return fmt.Errorf("run %s: %w", exe, err)
	}
	return nil
}
