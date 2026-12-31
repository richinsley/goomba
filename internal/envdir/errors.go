package envdir

import (
	"errors"
	"fmt"

	"github.com/richinsley/goomba/internal/safedir"
)

// Package goomba exports these errors, and describes them, as
// ErrPrefixNotEmpty, ErrUnsafePrefix, ErrPrefixLocked, ErrIncomplete and
// ErrNotIncomplete.
var (
	ErrNotEmpty      = errors.New("prefix exists and is not an empty directory")
	ErrUnsafe        = errors.New("prefix is not private to the current user")
	ErrLocked        = errors.New("prefix is locked by another process")
	ErrIncomplete    = errors.New("prefix holds an interrupted installation")
	ErrNotIncomplete = errors.New("prefix holds no interrupted installation")
)

// ErrReplaced reports a prefix, or a directory above it, that another process
// removed or replaced just as it was being locked: looking again gives a
// proper answer.
var ErrReplaced = errors.New("prefix was replaced while it was being locked")

// WrapError wraps an error about the prefix p: a safedir refusal as
// ErrUnsafe.
func WrapError(p string, err error) error {
	if errors.Is(err, safedir.ErrUnsafe) {
		return fmt.Errorf("goomba: %w: %w", ErrUnsafe, err)
	}
	return fmt.Errorf("goomba: prefix %s: %w", p, err)
}
