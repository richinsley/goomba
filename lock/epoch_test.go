package lock

import (
	"bytes"
	"strings"
	"testing"

	"github.com/richinsley/goomba/record"
)

const (
	epochChannel = "https://conda.anaconda.org/conda-forge"
	epochFn      = "x264-1!164.3095-h166bdaf_2.tar.bz2"
	epochEscaped = epochChannel + "/linux-64/x264-1%21164.3095-h166bdaf_2.tar.bz2"
	epochPlain   = epochChannel + "/linux-64/" + epochFn
)

func epochRecord(u string) *record.PackageRecord {
	return &record.PackageRecord{
		Name: "x264", Version: "1!164.3095", Build: "h166bdaf_2", BuildNumber: 2,
		Subdir: "linux-64", Fn: epochFn, URL: u, SHA256: strings.Repeat("a", 64),
	}
}

// TestEpochURL covers versions with an epoch, whose file names channel
// indexes percent-encode: either spelling gives the same lockfile.
func TestEpochURL(t *testing.T) {
	var want []byte
	for _, u := range []string{epochPlain, epochEscaped} {
		l, err := FromRecords("linux-64", []string{epochChannel}, []string{"x264"}, nil, []*record.PackageRecord{epochRecord(u)})
		if err != nil {
			t.Fatalf("FromRecords(%s): %v", u, err)
		}
		if got := l.Packages[0].URL; got != epochPlain {
			t.Errorf("url = %q, want %q", got, epochPlain)
		}
		if r := l.Records()[0]; r.Fn != epochFn || r.URL != epochPlain {
			t.Errorf("record fn %q url %q", r.Fn, r.URL)
		}
		var b bytes.Buffer
		if err := l.Write(&b); err != nil {
			t.Fatal(err)
		}
		if _, err := Read(bytes.NewReader(b.Bytes())); err != nil {
			t.Errorf("Read of a written lockfile: %v", err)
		}
		if want == nil {
			want = b.Bytes()
		} else if !bytes.Equal(want, b.Bytes()) {
			t.Errorf("the two spellings give different lockfiles")
		}
		// a lockfile itself has one spelling only
		if _, err := Read(strings.NewReader(strings.ReplaceAll(b.String(), "x264-1!164", "x264-1%21164"))); err == nil {
			t.Error("Read accepted a percent-encoded URL")
		}
	}
}

// TestOtherEscapesRefused: only the epoch's "%21" is understood, and only in
// the file name.
func TestOtherEscapesRefused(t *testing.T) {
	for _, u := range []string{
		epochChannel + "/linux-64/x264-1%2521164.3095-h166bdaf_2.tar.bz2",
		epochChannel + "/linux-64/x264%2D1%21164.3095-h166bdaf_2.tar.bz2",
		epochChannel + "/linux-64%2Fx264-1%21164.3095-h166bdaf_2.tar.bz2",
		epochChannel + "/linux-64/%2e%2e%2fx264-1%21164.3095-h166bdaf_2.tar.bz2",
		epochChannel + "/linux-64/x264-1%21164.3095-h166bdaf_2.tar.bz2%00",
		epochChannel + "%21/linux-64/x264-1%21164.3095-h166bdaf_2.tar.bz2",
		epochChannel + "/linux-64/x264-1%21165.0-h166bdaf_2.tar.bz2",
	} {
		if _, err := FromRecords("linux-64", []string{epochChannel}, []string{"x264"}, nil, []*record.PackageRecord{epochRecord(u)}); err == nil {
			t.Errorf("FromRecords accepted %s", u)
		}
	}
}
