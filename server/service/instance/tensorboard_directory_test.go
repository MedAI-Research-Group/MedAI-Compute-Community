package instance

import "testing"

func TestTensorBoardDirectory(t *testing.T) {
	for _, tc := range []struct {
		project, dir string
		ok           bool
	}{
		{"/data/p", "/data/medai-a.events", true},
		{"/data/p", "/data/p/runs/a", true},
		{"/data/p", "/data/peer/runs/a", false},
		{"/data", "/data/medai-b.events", false},
		{"/data", "/data/medai-b.events/nested", false},
		{"/data", "/data", false},
		{"/data", "/data/p/../secret", false},
	} {
		if tensorBoardDirectory(tc.project, "a", tc.dir) != tc.ok {
			t.Error(tc)
		}
	}
}
