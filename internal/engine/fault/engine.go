package fault

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/brmnl/starshift/internal/engine"
)

// wrapped is the engine of one server behind an injector.
type wrapped struct {
	injector *Injector
	server   string
	inner    engine.Engine
}

var _ engine.Engine = (*wrapped)(nil)

// Engine returns the engine of a server as the run sees it: every request
// is a step boundary. After an interruption a request fails with an
// engine.NoAnswerError that wraps ErrProcessDied or ErrConnectionLost.
func (i *Injector) Engine(server string, inner engine.Engine) engine.Engine {
	return &wrapped{injector: i, server: server, inner: inner}
}

// The classes of a request. A request that changes nothing only reads. A
// request of the class late changes the server and may be carried out
// after its client is gone (design, section 2, item 7): create and start
// (F-514, F-513), kill, policy update and remove (F-511, F-519, F-515),
// network connect and disconnect (F-518, F-519), exec start (F-516), an
// archive upload that the daemon received in full (F-830) and the removal
// of a volume (F-831). A wait and a pull are cancelled with their client
// (F-512, F-517).
const (
	reads   = 0
	changes = 1
	late    = 2
)

// request returns the call of a request to the engine of the server.
func (w *wrapped) request(op string, class int, call Call) Call {
	call.Server = w.server
	call.Interface = EngineRequest
	call.Op = op
	call.Changes = class != reads
	call.Late = class == late
	return call
}

// send passes a request through the injector and returns its answer, or
// the error of the interruption.
func send[T any](ctx context.Context, w *wrapped, call Call, request func(context.Context) (T, error)) (T, error) {
	var answer T
	var err error
	cause := w.injector.step(ctx, call, func(ctx context.Context) (string, error) {
		answer, err = request(ctx)
		created, _ := any(answer).(string)
		return created, err
	})
	switch {
	case errors.Is(cause, ErrLockLost):
		var none T
		return none, fmt.Errorf("%s: %w", call.Op, cause)
	case cause != nil:
		var none T
		return none, &engine.NoAnswerError{Request: call.Op, Err: cause}
	}
	return answer, err
}

// sendOnly passes a request without a result through the injector.
func sendOnly(ctx context.Context, w *wrapped, call Call, request func(context.Context) error) error {
	_, err := send(ctx, w, call, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, request(ctx)
	})
	return err
}

func (w *wrapped) Info(ctx context.Context) (engine.Info, error) {
	return send(ctx, w, w.request("Info", reads, Call{}), w.inner.Info)
}

func (w *wrapped) ContainerList(ctx context.Context, labels map[string]string) ([]engine.ContainerSummary, error) {
	return send(ctx, w, w.request("ContainerList", reads, Call{}), func(ctx context.Context) ([]engine.ContainerSummary, error) {
		return w.inner.ContainerList(ctx, labels)
	})
}

func (w *wrapped) ContainerInspect(ctx context.Context, id string) (engine.Container, error) {
	return send(ctx, w, w.request("ContainerInspect", reads, Call{Container: id}), func(ctx context.Context) (engine.Container, error) {
		return w.inner.ContainerInspect(ctx, id)
	})
}

func (w *wrapped) ContainerCreate(ctx context.Context, spec engine.ContainerSpec) (string, error) {
	call := w.request("ContainerCreate", late, Call{Image: spec.Image, Labels: spec.Labels})
	return send(ctx, w, call, func(ctx context.Context) (string, error) {
		return w.inner.ContainerCreate(ctx, spec)
	})
}

func (w *wrapped) ContainerStart(ctx context.Context, id string) error {
	return sendOnly(ctx, w, w.request("ContainerStart", late, Call{Container: id}), func(ctx context.Context) error {
		return w.inner.ContainerStart(ctx, id)
	})
}

func (w *wrapped) ContainerKill(ctx context.Context, id, signal string) error {
	return sendOnly(ctx, w, w.request("ContainerKill", late, Call{Container: id}), func(ctx context.Context) error {
		return w.inner.ContainerKill(ctx, id, signal)
	})
}

func (w *wrapped) ContainerUpdate(ctx context.Context, id string, policy engine.RestartPolicy) error {
	return sendOnly(ctx, w, w.request("ContainerUpdate", late, Call{Container: id}), func(ctx context.Context) error {
		return w.inner.ContainerUpdate(ctx, id, policy)
	})
}

func (w *wrapped) ContainerWait(ctx context.Context, id string) (int, error) {
	return send(ctx, w, w.request("ContainerWait", reads, Call{Container: id}), func(ctx context.Context) (int, error) {
		return w.inner.ContainerWait(ctx, id)
	})
}

func (w *wrapped) ContainerRemove(ctx context.Context, id string, options engine.RemoveOptions) error {
	return sendOnly(ctx, w, w.request("ContainerRemove", late, Call{Container: id}), func(ctx context.Context) error {
		return w.inner.ContainerRemove(ctx, id, options)
	})
}

func (w *wrapped) ContainerLogs(ctx context.Context, id string, tail int) ([]byte, error) {
	return send(ctx, w, w.request("ContainerLogs", reads, Call{Container: id}), func(ctx context.Context) ([]byte, error) {
		return w.inner.ContainerLogs(ctx, id, tail)
	})
}

func (w *wrapped) ContainerMemory(ctx context.Context, id string) (int64, error) {
	return send(ctx, w, w.request("ContainerMemory", reads, Call{Container: id}), func(ctx context.Context) (int64, error) {
		return w.inner.ContainerMemory(ctx, id)
	})
}

func (w *wrapped) ContainerTail(ctx context.Context, id string, selection engine.LogSelection, streams engine.Streams) error {
	return sendOnly(ctx, w, w.request("ContainerTail", reads, Call{Container: id}), func(ctx context.Context) error {
		return w.inner.ContainerTail(ctx, id, selection, streams)
	})
}

func (w *wrapped) ContainerFollow(ctx context.Context, id string, streams engine.Streams) error {
	return sendOnly(ctx, w, w.request("ContainerFollow", reads, Call{Container: id}), func(ctx context.Context) error {
		return w.inner.ContainerFollow(ctx, id, streams)
	})
}

func (w *wrapped) ContainerStatPath(ctx context.Context, id, path string) (engine.PathStat, error) {
	return send(ctx, w, w.request("ContainerStatPath", reads, Call{Container: id}), func(ctx context.Context) (engine.PathStat, error) {
		return w.inner.ContainerStatPath(ctx, id, path)
	})
}

func (w *wrapped) ContainerReadFile(ctx context.Context, id, path string, limit int64) (engine.PathStat, []byte, error) {
	type read struct {
		stat    engine.PathStat
		content []byte
	}
	got, err := send(ctx, w, w.request("ContainerReadFile", reads, Call{Container: id}), func(ctx context.Context) (read, error) {
		stat, content, err := w.inner.ContainerReadFile(ctx, id, path, limit)
		return read{stat: stat, content: content}, err
	})
	return got.stat, got.content, err
}

func (w *wrapped) ContainerUpload(ctx context.Context, id, path string, archive io.Reader) error {
	return sendOnly(ctx, w, w.request("ContainerUpload", late, Call{Container: id}), func(ctx context.Context) error {
		return w.inner.ContainerUpload(ctx, id, path, archive)
	})
}

func (w *wrapped) ExecCreate(ctx context.Context, container string, spec engine.ExecSpec) (string, error) {
	return send(ctx, w, w.request("ExecCreate", reads, Call{Container: container}), func(ctx context.Context) (string, error) {
		return w.inner.ExecCreate(ctx, container, spec)
	})
}

func (w *wrapped) ExecStart(ctx context.Context, id string, streams engine.Streams) error {
	return sendOnly(ctx, w, w.request("ExecStart", late, Call{Exec: id}), func(ctx context.Context) error {
		return w.inner.ExecStart(ctx, id, streams)
	})
}

func (w *wrapped) ExecInspect(ctx context.Context, id string) (engine.Exec, error) {
	return send(ctx, w, w.request("ExecInspect", reads, Call{Exec: id}), func(ctx context.Context) (engine.Exec, error) {
		return w.inner.ExecInspect(ctx, id)
	})
}

func (w *wrapped) NetworkCreate(ctx context.Context, spec engine.NetworkSpec) (string, error) {
	return send(ctx, w, w.request("NetworkCreate", changes, Call{}), func(ctx context.Context) (string, error) {
		return w.inner.NetworkCreate(ctx, spec)
	})
}

func (w *wrapped) NetworkList(ctx context.Context, labels map[string]string) ([]engine.Network, error) {
	return send(ctx, w, w.request("NetworkList", reads, Call{}), func(ctx context.Context) ([]engine.Network, error) {
		return w.inner.NetworkList(ctx, labels)
	})
}

func (w *wrapped) NetworkConnect(ctx context.Context, network, container string) error {
	call := w.request("NetworkConnect", late, Call{Network: network, Container: container})
	return sendOnly(ctx, w, call, func(ctx context.Context) error {
		return w.inner.NetworkConnect(ctx, network, container)
	})
}

func (w *wrapped) NetworkDisconnect(ctx context.Context, network, container string) error {
	call := w.request("NetworkDisconnect", late, Call{Network: network, Container: container})
	return sendOnly(ctx, w, call, func(ctx context.Context) error {
		return w.inner.NetworkDisconnect(ctx, network, container)
	})
}

func (w *wrapped) NetworkRemove(ctx context.Context, id string) error {
	return sendOnly(ctx, w, w.request("NetworkRemove", changes, Call{Network: id}), func(ctx context.Context) error {
		return w.inner.NetworkRemove(ctx, id)
	})
}

func (w *wrapped) VolumeCreate(ctx context.Context, spec engine.VolumeSpec) (engine.Volume, error) {
	return send(ctx, w, w.request("VolumeCreate", changes, Call{Volume: spec.Name}), func(ctx context.Context) (engine.Volume, error) {
		return w.inner.VolumeCreate(ctx, spec)
	})
}

func (w *wrapped) VolumeInspect(ctx context.Context, name string) (engine.Volume, error) {
	return send(ctx, w, w.request("VolumeInspect", reads, Call{Volume: name}), func(ctx context.Context) (engine.Volume, error) {
		return w.inner.VolumeInspect(ctx, name)
	})
}

func (w *wrapped) VolumeList(ctx context.Context, labels map[string]string) ([]engine.Volume, error) {
	return send(ctx, w, w.request("VolumeList", reads, Call{}), func(ctx context.Context) ([]engine.Volume, error) {
		return w.inner.VolumeList(ctx, labels)
	})
}

func (w *wrapped) VolumeSizes(ctx context.Context) (map[string]int64, error) {
	return send(ctx, w, w.request("VolumeSizes", reads, Call{}), func(ctx context.Context) (map[string]int64, error) {
		return w.inner.VolumeSizes(ctx)
	})
}

func (w *wrapped) VolumeRemove(ctx context.Context, name string) error {
	return sendOnly(ctx, w, w.request("VolumeRemove", late, Call{Volume: name}), func(ctx context.Context) error {
		return w.inner.VolumeRemove(ctx, name)
	})
}

func (w *wrapped) ImagePull(ctx context.Context, reference string, auth engine.RegistryAuth) error {
	return sendOnly(ctx, w, w.request("ImagePull", changes, Call{Image: reference}), func(ctx context.Context) error {
		return w.inner.ImagePull(ctx, reference, auth)
	})
}

func (w *wrapped) ImageResolve(ctx context.Context, reference string, auth engine.RegistryAuth) (engine.Descriptor, error) {
	return send(ctx, w, w.request("ImageResolve", reads, Call{Image: reference}), func(ctx context.Context) (engine.Descriptor, error) {
		return w.inner.ImageResolve(ctx, reference, auth)
	})
}

func (w *wrapped) ImageInspect(ctx context.Context, reference string) (engine.Image, error) {
	return send(ctx, w, w.request("ImageInspect", reads, Call{Image: reference}), func(ctx context.Context) (engine.Image, error) {
		return w.inner.ImageInspect(ctx, reference)
	})
}

func (w *wrapped) ImageTag(ctx context.Context, source, target string) error {
	return sendOnly(ctx, w, w.request("ImageTag", changes, Call{Image: target}), func(ctx context.Context) error {
		return w.inner.ImageTag(ctx, source, target)
	})
}

func (w *wrapped) ImageRemove(ctx context.Context, reference string) error {
	return sendOnly(ctx, w, w.request("ImageRemove", changes, Call{Image: reference}), func(ctx context.Context) error {
		return w.inner.ImageRemove(ctx, reference)
	})
}
