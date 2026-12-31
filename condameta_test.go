package goomba

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/richinsley/goomba/link"
	"github.com/richinsley/goomba/record"
)

func TestFillFromIndex(t *testing.T) {
	for _, tc := range []struct {
		index   string
		want    record.PackageRecord
		wantErr bool
	}{
		{`{}`, record.PackageRecord{}, false},
		{`{"timestamp": 1700000000123, "license": "MIT", "track_features": "a,b c", "features": "f"}`,
			record.PackageRecord{Timestamp: 1700000000123, License: "MIT", TrackFeatures: []string{"a", "b", "c"}, Features: "f"}, false},
		{`{"timestamp": 1700000000}`, record.PackageRecord{Timestamp: 1700000000000}, false},
		{`{"timestamp": 1.7e12}`, record.PackageRecord{Timestamp: 1700000000000}, false},
		{`{"track_features": ["x", " ", "y"]}`, record.PackageRecord{TrackFeatures: []string{"x", "y"}}, false},
		{`{"track_features": "", "license": null, "timestamp": null}`, record.PackageRecord{}, false},
		{`{"timestamp": "soon"}`, record.PackageRecord{}, true},
		{`{"timestamp": 1.5}`, record.PackageRecord{}, true},
		{`{"license": 3}`, record.PackageRecord{}, true},
		{`{"track_features": {"a": 1}}`, record.PackageRecord{}, true},
		{`{"features": ["x"]}`, record.PackageRecord{}, true},
	} {
		var index map[string]json.RawMessage
		must(t, json.Unmarshal([]byte(tc.index), &index))
		var got record.PackageRecord
		err := fillFromIndex(&got, index)
		if (err != nil) != tc.wantErr {
			t.Errorf("%s: err = %v", tc.index, err)
			continue
		}
		if err == nil && fmt.Sprint(got) != fmt.Sprint(tc.want) {
			t.Errorf("%s: got %+v, want %+v", tc.index, got, tc.want)
		}
		if err != nil && !errors.Is(err, link.ErrInvalidPackage) {
			t.Errorf("%s: err %v does not wrap ErrInvalidPackage", tc.index, err)
		}
	}
}

func TestRequestedSpec(t *testing.T) {
	u := newUserSpecs([]string{"python=3.11", "numpy>=1.2,<2", "py*", "bad spec (((", "python 3.11.*"})
	for name, want := range map[string]string{
		"python": "python=3.11", // the last match wins, in canonical form
		"numpy":  `numpy[version=">=1.2,<2"]`,
		"pyyaml": "py*",
		"bad":    "",
		"zlib":   "",
	} {
		if got := u.requested(name); got != want {
			t.Errorf("requested(%s) = %q, want %q", name, got, want)
		}
	}
	if fmt.Sprint(u.text) != `[python=3.11 numpy[version=">=1.2,<2"] py* bad spec ((( python=3.11]` {
		t.Errorf("history specs %q", u.text)
	}
}

func FuzzFillFromIndex(f *testing.F) {
	for _, s := range []string{
		`{}`, `{"timestamp": 1700000000123, "license": "MIT", "track_features": "a,b c", "features": "f"}`,
		`{"timestamp": 1.7e12}`, `{"track_features": ["x", " ", "y"]}`, `{"timestamp": "soon"}`,
		`{"timestamp": 1e300}`, `{"license": null}`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		var index map[string]json.RawMessage
		if json.Unmarshal(data, &index) != nil {
			return
		}
		var r record.PackageRecord
		if err := fillFromIndex(&r, index); err != nil {
			return
		}
		for _, tf := range r.TrackFeatures {
			if tf == "" || strings.TrimSpace(tf) != tf {
				t.Errorf("track feature %q", tf)
			}
		}
		if r.Timestamp < 0 && index["timestamp"] != nil && !strings.HasPrefix(strings.TrimSpace(string(index["timestamp"])), "-") {
			t.Errorf("timestamp %d from %s", r.Timestamp, index["timestamp"])
		}
	})
}
