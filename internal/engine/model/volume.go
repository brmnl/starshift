package model

import (
	"cmp"
	"context"
	"slices"

	"github.com/brmnl/starshift/internal/engine"
)

// volume is one volume of the model.
type volume struct {
	name   string
	seq    int
	labels map[string]string
	// size is the number of bytes that the volume holds, or -1 where the
	// daemon reports none.
	size int64
}

// volumeInUse reports whether a container, in whatever state, references
// the volume: the daemon counts the references of stopped containers too
// (F-539).
func (s *Server) volumeInUse(name string) bool {
	for _, c := range s.containers {
		for _, mount := range c.mounts {
			if mount.Type == engine.MountVolume && mount.Source == name {
				return true
			}
		}
	}
	return false
}

// VolumeCreate creates a volume, or returns the volume that has the name.
func (s *Server) VolumeCreate(ctx context.Context, spec engine.VolumeSpec) (engine.Volume, error) {
	if err := s.enter(ctx, "VolumeCreate"); err != nil {
		return engine.Volume{}, err
	}
	defer s.mu.Unlock()
	// A volume that is created without a name gets a generated name and
	// the label of an anonymous volume (F-669).
	if spec.Name == "" {
		v := s.volumes[s.anonymousVolume()]
		return engine.Volume{Name: v.name, Labels: copyLabels(v.labels)}, nil
	}
	// Under the name of an existing volume the answer is that volume,
	// with its own labels; the labels of the request are ignored without
	// an error (F-667).
	v, exists := s.volumes[spec.Name]
	if !exists {
		s.seq++
		v = &volume{name: spec.Name, seq: s.seq, labels: copyLabels(spec.Labels)}
		s.volumes[v.name] = v
	}
	return engine.Volume{Name: v.name, Labels: copyLabels(v.labels)}, nil
}

// VolumeInspect returns a volume.
func (s *Server) VolumeInspect(ctx context.Context, name string) (engine.Volume, error) {
	const request = "VolumeInspect"
	if err := s.enter(ctx, request); err != nil {
		return engine.Volume{}, err
	}
	defer s.mu.Unlock()
	// An unknown volume answers 404 (F-784).
	v, ok := s.volumes[name]
	if !ok {
		return engine.Volume{}, &engine.NotFoundError{Kind: engine.KindVolume, ID: name}
	}
	return engine.Volume{Name: v.name, Labels: copyLabels(v.labels)}, nil
}

// VolumeList returns the volumes that carry the labels, in the order of
// their creation.
func (s *Server) VolumeList(ctx context.Context, labels map[string]string) ([]engine.Volume, error) {
	if err := s.enter(ctx, "VolumeList"); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	var found []*volume
	for _, v := range s.volumes {
		if matches(v.labels, labels) {
			found = append(found, v)
		}
	}
	slices.SortFunc(found, func(a, b *volume) int { return cmp.Compare(a.seq, b.seq) })
	volumes := make([]engine.Volume, 0, len(found))
	for _, v := range found {
		volumes = append(volumes, engine.Volume{Name: v.name, Labels: copyLabels(v.labels)})
	}
	return volumes, nil
}

// SetVolumeSize sets the number of bytes that a volume holds. With -1 the
// daemon reports no size for it.
func (s *Server) SetVolumeSize(name string, size int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v, ok := s.volumes[name]; ok {
		v.size = size
	}
}

// VolumeSizes returns the size of every volume for which the daemon
// reports one (F-2008).
func (s *Server) VolumeSizes(ctx context.Context) (map[string]int64, error) {
	if err := s.enter(ctx, "VolumeSizes"); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	sizes := map[string]int64{}
	for _, v := range s.volumes {
		if v.size >= 0 {
			sizes[v.name] = v.size
		}
	}
	return sizes, nil
}

// VolumeRemove deletes a volume by its name, its only identifier (F-669).
func (s *Server) VolumeRemove(ctx context.Context, name string) error {
	const request = "VolumeRemove"
	if err := s.enter(ctx, request); err != nil {
		return err
	}
	defer s.mu.Unlock()
	// An unknown volume answers 404 (F-784).
	v, ok := s.volumes[name]
	if !ok {
		return &engine.NotFoundError{Kind: engine.KindVolume, ID: name}
	}
	// The daemon refuses the deletion of a volume that a container
	// references, in whatever state (F-539), with the status 409 (F-784).
	if s.volumeInUse(v.name) {
		return &engine.ConflictError{Reason: engine.ConflictInUse, Message: "remove " + v.name + ": volume is in use"}
	}
	delete(s.volumes, v.name)
	return nil
}
