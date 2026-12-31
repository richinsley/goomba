package linkplan

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/richinsley/goomba/record"
)

// fuzzRecords decodes data into a small package graph: the first byte picks
// the number of packages and their noarch kinds, each following pair of
// bytes adds a dependency (with a version constraint, a virtual package or
// an unknown name now and then).
func fuzzRecords(data []byte) []*record.PackageRecord {
	if len(data) == 0 {
		return nil
	}
	n := 1 + int(data[0])%10
	recs := make([]*record.PackageRecord, n)
	for i := range recs {
		recs[i] = &record.PackageRecord{Name: fmt.Sprintf("p%d", i), Version: "1", Build: "0"}
		if len(data) > 1 && data[1]>>(i%8)&1 == 1 {
			recs[i].Noarch = "python"
		}
	}
	for k := 2; k+1 < len(data) && k < 80; k += 2 {
		from, to := int(data[k])%n, int(data[k+1])
		dep := fmt.Sprintf("p%d", to%n)
		switch to / n % 5 {
		case 1:
			dep += " >=1"
		case 2:
			dep = "__glibc >=2.17"
		case 3:
			dep = "unknown"
		case 4:
			dep = strings.ToUpper(dep)
		}
		if to/n%7 == 6 {
			recs[from].Constrains = append(recs[from].Constrains, fmt.Sprintf("p%d <2", to%n))
			continue
		}
		recs[from].Depends = append(recs[from].Depends, dep)
	}
	return recs
}

func FuzzPlan(f *testing.F) {
	f.Add([]byte{3, 0b010, 0, 1, 1, 0})                           // python <-> pip
	f.Add([]byte{4, 0, 0, 1, 1, 2, 2, 3, 3, 0})                   // platform cycle
	f.Add([]byte{5, 0b11010, 0, 1, 1, 3, 3, 4, 4, 1, 2, 0, 0, 2}) // mixed
	f.Add([]byte{9, 0xff, 1, 2, 3, 4, 5, 6, 7, 8, 8, 1, 6, 66})
	f.Fuzz(func(t *testing.T, data []byte) {
		recs := fuzzRecords(data)
		if recs == nil {
			return
		}
		sorted, p := mustPlan(t, recs)
		checkPlan(t, sorted, p)
		want := fmt.Sprint(linkOrder(sorted, p), p.Moved, p.Graph.Layers(DimConstrains))
		// The plan depends neither on the package order nor on the order
		// of depends entries.
		rev := make([]*record.PackageRecord, len(recs))
		for i, r := range recs {
			c := *r
			c.Depends = slices.Clone(r.Depends)
			slices.Reverse(c.Depends)
			rev[len(recs)-1-i] = &c
		}
		sorted2, p2 := mustPlan(t, rev)
		if got := fmt.Sprint(linkOrder(sorted2, p2), p2.Moved, p2.Graph.Layers(DimConstrains)); got != want {
			t.Fatalf("plan depends on input order:\n%s\n%s", want, got)
		}
	})
}
