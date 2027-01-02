package cli

import (
	"context"
	"io/fs"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/state"
)

// gateFiles is the directory of the gates of releases on a server: the
// content of each file by its name.
type gateFiles struct {
	directory string
	files     map[string]string
}

func (g gateFiles) ReadFile(_ context.Context, name string) ([]byte, error) {
	content, found := g.files[strings.TrimPrefix(name, g.directory+"/")]
	if !found {
		return nil, fs.ErrNotExist
	}
	return []byte(content), nil
}

func (g gateFiles) ReadDir(_ context.Context, name string) ([]string, error) {
	if name != g.directory {
		return nil, fs.ErrNotExist
	}
	var names []string
	for file := range g.files {
		names = append(names, file)
	}
	return names, nil
}

// What status reports of a gate: an entry that was started, and every
// entry of a gate that cannot be read or is that of another release. A
// gate that records every entry of its release as completed holds none
// with an unknown outcome.
//
// Spec: OPR-002, HKS-015, STA-024
func TestOpenEntries(t *testing.T) {
	t.Parallel()
	started := `[{"name": "migrate", "where": "operator", "run": null, "state": "started", "operation": "3f9a1c2b5d6e7f8091a2b3c4d5e6f708", "time": "2026-12-29T14:30:31Z"}]`
	for name, tt := range map[string]struct {
		content string
		// open states that an entry is reported, and entry its name.
		open  bool
		entry string
	}{
		"started":          {`{"format": 1, "subject": "` + releaseQ + `", "servers": ["web1"], "entries": ` + started + `}`, true, "migrate"},
		"cannot be read":   {`{"format": 1, "subj`, true, ""},
		"another release":  {`{"format": 1, "subject": "` + releaseP + `", "servers": ["web1"], "entries": []}`, true, ""},
		"completed as one": {`{"format": 1, "subject": "` + releaseQ + `", "servers": ["web1"], "entries": [], "completed": true}`, false, ""},
	} {
		t.Run(label(name), func(t *testing.T) {
			t.Parallel()
			namespace, err := state.NewNamespace("myapp", "default")
			if err != nil {
				t.Fatalf("NewNamespace: got %v, want no error", err)
			}
			got, err := openEntries(t.Context(), gateFiles{directory: namespace.HooksDir(), files: map[string]string{releaseQ + ".json": tt.content}}, namespace)
			if err != nil || (len(got) == 1) != tt.open || len(got) > 1 {
				t.Fatalf("open entries: got %+v and %v, want one: %t", got, err, tt.open)
			}
			if tt.open && (got[0].name != tt.entry || got[0].release != releaseQ) {
				t.Errorf("open entry: got %+v, want %q of the release %s", got[0], tt.entry, releaseQ)
			}
		})
	}
}
