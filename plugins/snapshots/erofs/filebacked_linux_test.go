/*
   Copyright The containerd Authors.

   Licensed under the Apache License, Version 2.0 (the "License");
   you may not use this file except in compliance with the License.
   You may obtain a copy of the License at

       http://www.apache.org/licenses/LICENSE-2.0

   Unless required by applicable law or agreed to in writing, software
   distributed under the License is distributed on an "AS IS" BASIS,
   WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
   See the License for the specific language governing permissions and
   limitations under the License.
*/

package erofs

import (
	"os"
	"slices"
	"testing"
)

// Layer mounts drop the loop option exactly when the kernel mounts erofs
// blobs directly from files; the option order and the rest of the mount are
// unchanged either way.
func TestErofsMountLoopGating(t *testing.T) {
	for _, tc := range []struct {
		name       string
		fileBacked bool
		wantLoop   bool
	}{
		{"loop kernels keep loop", false, true},
		{"file-backed kernels drop loop", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &snapshotter{fileBackedMounts: tc.fileBacked, dmverityMode: "off"}
			m, err := s.createErofsMount("/nonexistent/layer.erofs")
			if err != nil {
				t.Fatal(err)
			}
			if m.Type != "erofs" || !slices.Contains(m.Options, "ro") {
				t.Fatalf("unexpected mount: %+v", m)
			}
			if got := slices.Contains(m.Options, "loop"); got != tc.wantLoop {
				t.Errorf("loop option present=%v, want %v (options %v)", got, tc.wantLoop, m.Options)
			}
		})
	}
}

// The probe must never leave artifacts in the snapshotter root, whatever the
// kernel answers.
func TestSupportsFileBackedErofsCleanup(t *testing.T) {
	root := t.TempDir()
	got := supportsFileBackedErofs(root)
	t.Logf("kernel file-backed erofs support: %v", got)
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		names := make([]string, len(entries))
		for i, e := range entries {
			names[i] = e.Name()
		}
		t.Errorf("probe left artifacts behind: %v", names)
	}
}
