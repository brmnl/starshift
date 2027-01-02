package deploy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/brmnl/starshift/internal/engine"
)

// stepRemoveVolume is the step that deletes a volume, as an *UnknownError
// names it.
const stepRemoveVolume = "remove_volume"

// VolumeCreated returns the time at which a volume was created, as its
// label states it. It returns the zero time for a volume without the
// label, such as one of an earlier version: the labels of a volume cannot
// be changed, so the label is never added later, and its absence is no
// finding (docs/spec/00-overview.md, section 4.4).
func VolumeCreated(labels map[string]string) time.Time {
	created, err := time.Parse(time.RFC3339, labels[LabelCreated])
	if err != nil {
		return time.Time{}
	}
	return created.UTC()
}

// volumeHash returns the definition hash of a managed volume: the hash of
// what it is created from, which is its name in Docker, the driver local
// and no driver options (DAT-022; docs/spec/00-overview.md, section 4.4).
// Nothing compares it: a volume without the label, or with the hash of
// another version, is the same volume.
func volumeHash(name string) string {
	sum := sha256.Sum256([]byte("volume|driver=local|options=none|name=" + name))
	return "1:" + hex.EncodeToString(sum[:])
}

// RemoveVolume deletes a volume by its name, its only identifier (design,
// section 9.4). Only the command "volume remove" calls it. volume is the
// volume as the command read it under its lock: one that carries other
// labels now is another volume, and stays.
//
// gone is true when the server holds no volume of the name any more, also
// where it held none before the request. An *UnknownError states that the
// lock or the connection was lost; with Changed the deletion was
// requested and its outcome is not known. Every other error states that
// the volume is as it was.
func (s *Server) RemoveVolume(ctx context.Context, volume engine.Volume) (gone bool, err error) {
	// A request that was sent is not cut off: its own deadline bounds it.
	ctx = context.WithoutCancel(ctx)
	if err := s.change(ctx, stepRemoveVolume); err != nil {
		return false, err
	}
	var missing *engine.NotFoundError
	var unanswered *engine.NoAnswerError
	requestCtx, cancel := s.Clock.WithTimeout(ctx, requestTimeout)
	held, err := s.Engine.VolumeInspect(requestCtx, volume.Name)
	cancel()
	switch {
	case errors.As(err, &missing):
		return true, nil
	case errors.As(err, &unanswered):
		return false, &UnknownError{Server: s.Name, Step: stepRemoveVolume, Cause: err}
	case err != nil:
		return false, fmt.Errorf("the volume %s could not be read before its deletion: %w", volume.Name, err)
	case !maps.Equal(held.Labels, volume.Labels):
		return false, fmt.Errorf("the volume %s carries other labels than before: it is another volume", volume.Name)
	}
	if err := s.change(ctx, stepRemoveVolume); err != nil {
		return false, err
	}
	requestCtx, cancel = s.Clock.WithTimeout(ctx, requestTimeout)
	defer cancel()
	err = s.Engine.VolumeRemove(requestCtx, volume.Name)
	var conflict *engine.ConflictError
	var refused *engine.ResponseError
	switch {
	case err == nil, errors.As(err, &missing):
		return true, nil
	case errors.As(err, &conflict), errors.As(err, &refused) && refused.Status < 500:
		return false, err
	}
	// Without an answer the engine can still carry the request out, and
	// an engine that failed on its way can have deleted a part.
	return false, &UnknownError{Server: s.Name, Step: stepRemoveVolume, Changed: true, Cause: err}
}
