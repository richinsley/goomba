//go:build !linux && !darwin

package staging

import (
	"context"
	"errors"
	"os"
)

const Supported = false

func Exchange(a, b string) error                       { return errors.ErrUnsupported }
func Clone(ctx context.Context, src, dst string) error { return errors.ErrUnsupported }
func Sync(*os.File) error                              { return errors.ErrUnsupported }
