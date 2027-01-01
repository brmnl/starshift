package deploy

import (
	"errors"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/script/scripttest"
)

// A delivered image gets the tag of its version once; a second image of
// the same version gets the tag of its release digest, and a tag is never
// moved: where both tags name other images, nothing is tagged and the
// step is refused. The deletion of an image removes its stable tags with
// it, so that no image stays under a stable tag alone (F-541).
//
// Cases IMG-035-3, IMG-035-5, IMG-043-6.
//
// Spec: IMG-035, IMG-043
func TestStableTag(t *testing.T) {
	t.Parallel()
	scripttest.Require(t)
	w := newWorld(t)
	ctx := t.Context()
	digest := func(c string) string { return "sha256:" + strings.Repeat(c, 64) }
	first := "127.0.0.1:15050/shop/app@" + digest("4")
	second := "127.0.0.1:15050/shop/app@" + digest("5")
	third := "127.0.0.1:15050/shop/app@" + digest("6")
	repository := StableRepository(w.namespace, "shop/app")
	if want := "starshift.invalid/shop-production/shop/app"; repository != want {
		t.Fatalf("StableRepository: got %q, want %q", repository, want)
	}
	for _, reference := range []string{first, second, third} {
		w.server.AddImage(model.Image{}, reference)
	}
	// Another party tagged a further image with the tag of the release
	// digest of the third.
	w.server.AddImage(model.Image{}, repository+":sha256-"+strings.Repeat("6", 64))
	server := w.direct(1)
	tagOf := func(reference string) (string, error) {
		t.Helper()
		image, held, err := server.ImageHeld(ctx, reference)
		if err != nil || !held {
			t.Fatalf("ImageHeld(%s): got %t and %v, want the image", reference, held, err)
		}
		return server.StableTag(ctx, image, reference, repository, "1.4.0")
	}
	versionTag := repository + ":1.4.0"
	digestTag := repository + ":sha256-" + strings.Repeat("5", 64)
	for _, test := range []struct {
		reference, want string
	}{
		{first, versionTag},
		// The image carries its tag: nothing changes.
		{first, versionTag},
		{second, digestTag},
		{second, digestTag},
	} {
		if got, err := tagOf(test.reference); err != nil || got != test.want {
			t.Errorf("StableTag(%s): got %q and %v, want %q", test.reference, got, err, test.want)
		}
	}
	for reference, tag := range map[string]string{first: versionTag, second: digestTag} {
		image, _ := w.server.ImageInspect(ctx, reference)
		tagged, err := w.server.ImageInspect(ctx, tag)
		if err != nil || tagged.ID != image.ID {
			t.Errorf("image of the tag %s: got %+v and %v, want the image of %s", tag, tagged, err, reference)
		}
		if tags := stableTags(image); len(tags) != 1 || tags[0] != tag {
			t.Errorf("stable tags of %s: got %q, want the one tag %s", reference, tags, tag)
		}
	}
	_, err := tagOf(third)
	var refused *exit.StructuredError
	if !errors.As(err, &refused) || refused.Code != exit.ImageDeliveryRefused || refused.Class != exit.Refused {
		t.Errorf("StableTag of a third image whose tags name other images: got %v, want the refusal %s with exit class 4", err, exit.ImageDeliveryRefused)
	}
	if image, _ := w.server.ImageInspect(ctx, third); len(stableTags(image)) != 0 {
		t.Errorf("stable tags of the third image: got %q, want none", stableTags(image))
	}

	// The deletion of an image removes its stable tag first.
	if gone, err := server.RemoveImage(ctx, first); err != nil || !gone {
		t.Errorf("RemoveImage(%s): got %t and %v, want true and no error", first, gone, err)
	}
	for _, reference := range []string{first, versionTag} {
		var absent *engine.NoSuchImageError
		if _, err := w.server.ImageInspect(ctx, reference); !errors.As(err, &absent) {
			t.Errorf("ImageInspect(%s) after the deletion: got %v, want a NoSuchImageError", reference, err)
		}
	}
}
