//go:build !linux && !darwin

package goomba

import (
	"context"
	"errors"
	"os"
)

const haveExchange = false

func exchangeDirs(a, b string) error                       { return errors.ErrUnsupported }
func cloneTree(ctx context.Context, src, dst string) error { return errors.ErrUnsupported }
func syncTree(*os.File) error                              { return errors.ErrUnsupported }
