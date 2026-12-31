//go:build integration

package remote

import (
	"errors"
	"io/fs"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/script"
)

// A file of the state directory that is larger than one run of a script
// returns is written in one run and read again in pieces, over the
// connection and with the utilities of the test server: a record of
// several hundred kilobytes and one of the size that a project of several
// hundred services has, and a file of exactly the bound. A file above the
// bound is written and is not read. The reads change nothing.
//
// Spec: STA-001, HST-036, HST-037
func (w *world) testLargeFiles(t *testing.T) {
	t.Parallel()
	ctx := within(t, 4*time.Minute)
	s := w.newSite(t, w.direct(web1, 0))
	p := newPlace(ctx, t, s, web1)
	request := requestOf(t, newOperation(t))
	set := take(ctx, t, request, p.server())
	guard := set.Guards()[0]
	releases := request.Namespace.ReleasesDir()
	if err := guard.MakeDir(ctx, releases); err != nil {
		t.Fatalf("MakeDir %s: got %v, want no error", releases, err)
	}
	reader := script.Reader{Runner: p.runner, Root: p.root}

	files := []struct {
		name string
		path string
		size int
	}{
		{name: "empty", path: releases + "/1-20261229-143015-3f9a1c2b.json", size: 0},
		{name: "one_piece", path: releases + "/2-20261229-143015-3f9a1c2b.json", size: script.MaxRead},
		{name: "one_byte_more_than_a_piece", path: releases + "/3-20261229-143015-3f9a1c2b.json", size: script.MaxRead + 1},
		{name: "several_hundred_kilobytes", path: releases + "/4-20261229-143015-3f9a1c2b.json", size: 700001},
		{name: "record_of_several_hundred_services", path: releases + "/5-20261229-143015-3f9a1c2b.json", size: 4 << 20},
	}
	for _, tt := range files {
		t.Run(tt.name, func(t *testing.T) {
			content := allBytes(tt.size)
			if err := guard.WriteFile(ctx, tt.path, []byte(content)); err != nil {
				t.Fatalf("WriteFile of %d bytes: got %v, want no error", tt.size, err)
			}
			if stored, exists := p.read(ctx, tt.path); !exists || stored != content {
				t.Fatalf("file on the server: got %d bytes (exists: %t), want the %d bytes written", len(stored), exists, tt.size)
			}
			begin := time.Now()
			got, err := reader.ReadFile(ctx, tt.path)
			if err != nil || string(got) != content {
				t.Errorf("ReadFile: got %d bytes and %v, want the %d bytes written and no error", len(got), err, tt.size)
			}
			pieces := max(1, (tt.size+script.MaxRead-1)/script.MaxRead)
			t.Logf("read of %d bytes in %d pieces: %s", tt.size, pieces, time.Since(begin).Round(time.Millisecond))
		})
	}
	before := p.snapshot(ctx)
	for _, tt := range files {
		if _, err := reader.ReadFile(ctx, tt.path); err != nil {
			t.Errorf("second ReadFile of %s: got %v, want no error", tt.name, err)
		}
	}
	if names, err := reader.ReadDir(ctx, releases); err != nil || len(names) != len(files) {
		t.Errorf("ReadDir: got %d names and %v, want the %d files and no error", len(names), err, len(files))
	}
	p.unchanged(ctx, before)

	t.Run("exactly_the_bound", func(t *testing.T) {
		path := releases + "/6-20261229-143015-3f9a1c2b.json"
		content := allBytes(script.MaxFile)
		if err := guard.WriteFile(ctx, path, []byte(content)); err != nil {
			t.Fatalf("WriteFile of the bound: got %v, want no error", err)
		}
		begin := time.Now()
		got, err := reader.ReadFile(ctx, path)
		if err != nil || string(got) != content {
			t.Errorf("ReadFile of the bound: got %d bytes and %v, want the %d bytes written and no error", len(got), err, script.MaxFile)
		}
		t.Logf("read of %d bytes in %d pieces: %s", script.MaxFile, (script.MaxFile+script.MaxRead-1)/script.MaxRead, time.Since(begin).Round(time.Millisecond))
	})

	t.Run("above_the_bound", func(t *testing.T) {
		// The script that writes takes its content in one run and has no
		// bound of its own. What it wrote here cannot be read again,
		// which is why a run refuses a record of this size before it
		// writes it.
		path := releases + "/6-20261229-143015-3f9a1c2b.json"
		if err := guard.WriteFile(ctx, path, make([]byte, script.MaxFile+1)); err != nil {
			t.Fatalf("WriteFile of one byte more than the bound: got %v, want no error", err)
		}
		content, err := reader.ReadFile(ctx, path)
		var large *script.TooLargeError
		if !errors.As(err, &large) || large.Limit != script.MaxFile || large.Path != path || content != nil {
			t.Errorf("ReadFile above the bound: got %d bytes and %v, want no content and a TooLargeError with the limit %d", len(content), err, script.MaxFile)
		}
		if err := guard.RemoveFile(ctx, path); err != nil {
			t.Errorf("RemoveFile: got %v, want no error", err)
		}
		if _, err := reader.ReadFile(ctx, path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("ReadFile after the removal: got %v, want an error that wraps fs.ErrNotExist", err)
		}
	})

	if err := set.Release(ctx); err != nil {
		t.Errorf("Release: got %v, want no error", err)
	}
}
