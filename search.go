package goomba

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/richinsley/goomba/record"
	"github.com/richinsley/goomba/spec"
)

// Search returns the packages of opt's channels that match the one spec in
// opt.Specs, oldest version first. The spec must name one package. Channel
// priority is strict, as for Lock: the first channel that has the package
// answers. Whether a package could be installed on this machine is not
// checked. Errors are Lock's; nothing found is no error. Search is safe for
// concurrent use.
func Search(ctx context.Context, opt LockOptions) ([]*record.PackageRecord, error) {
	if opt.Virtual == nil {
		opt.Virtual = []*record.PackageRecord{} // not used
	}
	r, err := newLockRequest(opt)
	if err != nil {
		return nil, err
	}
	if len(opt.Specs) != 1 {
		return nil, fmt.Errorf("goomba: %w: search takes one spec", ErrInvalidOptions)
	}
	ms, err := spec.ParseMatchSpec(opt.Specs[0])
	if err != nil {
		return nil, fmt.Errorf("goomba: %w: spec %q: %v", ErrInvalidOptions, opt.Specs[0], err)
	}
	if !ms.Name.IsExact() {
		return nil, fmt.Errorf("goomba: %w: spec %q does not name one package", ErrInvalidOptions, opt.Specs[0])
	}
	src, err := r.openChannels(ctx, "", func(e Event) {
		if opt.Progress != nil {
			opt.Progress(e)
		}
	})
	if err != nil {
		return nil, err
	}
	recs, err := src.Records(ctx, ms.Name.String())
	if err != nil {
		return nil, fmt.Errorf("goomba: %w", err)
	}
	type found struct {
		rec *record.PackageRecord
		v   spec.Version
	}
	var out []found
	for _, rec := range recs {
		v, err := spec.ParseVersion(rec.Version)
		if err != nil || !ms.MatchesVersion(rec, v) {
			continue // the solver cannot use a version that does not parse either
		}
		out = append(out, found{rec, v})
	}
	slices.SortStableFunc(out, func(a, b found) int {
		if c := a.v.Compare(b.v); c != 0 {
			return c
		}
		if a.rec.BuildNumber != b.rec.BuildNumber {
			if a.rec.BuildNumber < b.rec.BuildNumber {
				return -1
			}
			return 1
		}
		return strings.Compare(a.rec.Build+"\x00"+a.rec.Fn, b.rec.Build+"\x00"+b.rec.Fn)
	})
	list := make([]*record.PackageRecord, len(out))
	for i, f := range out {
		list[i] = f.rec
	}
	return list, nil
}
