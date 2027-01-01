package operation

import (
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
)

// A rollback that would create a stateful service again from its record
// is refused when the image declares a volume path that the recorded
// definition does not cover.
//
// Spec: DAT-030
func TestRollback_StatefulVolumePathNotCovered(t *testing.T) {
	t.Parallel()
	w, target := twoVersionsWithDatabase(t)
	w.holdsDeclared("/var/lib/postgresql/data", "/archive")
	w.loseDatabase()
	volumes := w.volumes(web1)
	result, events := w.rollbackOnce(3, target, secretOfDatabase)
	errs := events.errorsOf()
	if result.Class != exit.Refused || len(errs) != 1 || errs[0].Code != exit.VolumePathNotCovered || !strings.HasSuffix(errs[0].Message, `: "/archive"`) {
		t.Fatalf("rollback: got the class %d with %s, want 4 with %s for /archive", result.Class, codes(result), exit.VolumePathNotCovered)
	}
	if got := w.volumes(web1); got != volumes {
		t.Errorf("volumes: got %s, want %s", got, volumes)
	}
}
