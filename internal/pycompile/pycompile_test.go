package pycompile

import "testing"

func TestPythonAtLeast(t *testing.T) {
	for v, want := range map[string]bool{"3.11": true, "3.6": true, "3.13t": true, "4.0": true, "3.5": false, "2.7": false, "3": false, "x.y": false} {
		if got := pythonAtLeast(v, 3, 6); got != want {
			t.Errorf("pythonAtLeast(%q, 3, 6) = %v", v, got)
		}
	}
	if !pythonAtLeast("3.4", 3, 4) || pythonAtLeast("3.3", 3, 4) {
		t.Error("pythonAtLeast 3.4")
	}
}
