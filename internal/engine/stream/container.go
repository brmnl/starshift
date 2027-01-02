package stream

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/brmnl/starshift/internal/engine"
)

const (
	// snapshotter is the value of the driver type that states the
	// containerd image store (F-580).
	snapshotter = "io.containerd.snapshotter.v1"
	driverType  = "driver-type"

	// labelFilter is the name of the filter that selects objects by a
	// label, and labelSeparator stands between the key and the value.
	labelFilter    = "label"
	labelSeparator = "="

	// maxLog is the number of bytes that ContainerLogs reads. The engine
	// cuts a line of a log into pieces of some kibibytes, so the limit
	// lies far above the last lines that a procedure asks for.
	maxLog = 32 << 20
)

// missing returns the answer for a request that names no object: no
// object of an engine has an empty identifier, and the library would
// refuse to send such a request.
func missing(object object, id string) error {
	return subject{object: object, id: id}.missing()
}

// labelFilters returns the filters that select the objects which carry
// all the labels with their values.
func labelFilters(labels map[string]string) client.Filters {
	filters := client.Filters{}
	for key, value := range labels {
		filters.Add(labelFilter, key+labelSeparator+value)
	}
	return filters
}

// Info returns the identifier and the version of the engine, and what
// the checks of a server read: the host name, the kernel release, the
// version of the control groups, the security options as the daemon
// lists them (F-950) and the state of the swarm. The insecure registries
// are the registries that the daemon lists with their addresses as not
// secure, and the address ranges that it lists, in one list (F-951).
//
// It sends a second request, for the version, whose answer names the
// product and its components (F-960). An engine that answers that request
// with an error is no error of Info: the product and the components stay
// empty, and the check of the engine reports them as not stated. An
// engine that does not answer it is an error.
func (e *Engine) Info(ctx context.Context) (engine.Info, error) {
	ctx, c, err := e.begin(ctx, "Info")
	if err != nil {
		return engine.Info{}, err
	}
	defer c.end()
	result, err := e.client.Info(ctx, client.InfoOptions{})
	if err != nil {
		return engine.Info{}, c.fail(ctx, err)
	}
	info := engine.Info{
		ID:              result.Info.ID,
		Version:         result.Info.ServerVersion,
		Name:            result.Info.Name,
		Kernel:          result.Info.KernelVersion,
		CgroupVersion:   result.Info.CgroupVersion,
		SecurityOptions: slices.Clone(result.Info.SecurityOptions),
		Swarm:           string(result.Info.Swarm.LocalNodeState),
		OperatingSystem: result.Info.OperatingSystem,
		OSType:          result.Info.OSType,
		Architecture:    result.Info.Architecture,
		CPUs:            result.Info.NCPU,
		Memory:          result.Info.MemTotal,
		DataRoot:        result.Info.DockerRootDir,
		CgroupDriver:    result.Info.CgroupDriver,
		StorageDriver:   result.Info.Driver,
		LoggingDriver:   result.Info.LoggingDriver,
		LiveRestore:     result.Info.LiveRestoreEnabled,
		Warnings:        slices.Clone(result.Info.Warnings),
	}
	if backend := result.Info.FirewallBackend; backend != nil {
		info.FirewallBackend = backend.Driver
	}
	for _, pair := range result.Info.DriverStatus {
		if pair[0] == driverType && pair[1] == snapshotter {
			info.ContainerdImageStore = true
		}
	}
	if registries := result.Info.RegistryConfig; registries != nil {
		for _, index := range registries.IndexConfigs {
			if index != nil && !index.Secure {
				info.InsecureRegistries = append(info.InsecureRegistries, index.Name)
			}
		}
		for _, prefix := range registries.InsecureRegistryCIDRs {
			info.InsecureRegistries = append(info.InsecureRegistries, prefix.String())
		}
		slices.Sort(info.InsecureRegistries)
	}
	version, err := e.client.ServerVersion(ctx, client.ServerVersionOptions{})
	if err != nil {
		var refused *engine.ResponseError
		if failure := c.fail(ctx, err); !errors.As(failure, &refused) {
			return engine.Info{}, failure
		}
		return info, nil
	}
	info.Platform = version.Platform.Name
	for _, component := range version.Components {
		info.Components = append(info.Components, component.Name)
	}
	return info, nil
}

// ContainerList returns the containers in every state that carry the
// labels.
func (e *Engine) ContainerList(ctx context.Context, labels map[string]string) ([]engine.ContainerSummary, error) {
	ctx, c, err := e.begin(ctx, "ContainerList")
	if err != nil {
		return nil, err
	}
	defer c.end()
	result, err := e.client.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: labelFilters(labels)})
	if err != nil {
		return nil, c.fail(ctx, err)
	}
	summaries := make([]engine.ContainerSummary, 0, len(result.Items))
	for _, item := range result.Items {
		summaries = append(summaries, summaryOf(item))
	}
	return summaries, nil
}

// ContainerInspect returns one container.
func (e *Engine) ContainerInspect(ctx context.Context, id string) (engine.Container, error) {
	if id == "" {
		return engine.Container{}, missing(objectContainer, id)
	}
	ctx, c, err := e.begin(ctx, "ContainerInspect")
	if err != nil {
		return engine.Container{}, err
	}
	defer c.end()
	result, err := e.client.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return engine.Container{}, c.fail(ctx, err, expectation{missing: []subject{{objectContainer, id}}})
	}
	inspected, err := containerOf(result.Container)
	if err != nil {
		return engine.Container{}, c.noAnswer(ctx, err)
	}
	return inspected, nil
}

// ContainerCreate creates a container and returns its identifier.
func (e *Engine) ContainerCreate(ctx context.Context, spec engine.ContainerSpec) (string, error) {
	if spec.Image == "" {
		return "", missing(objectImage, spec.Image)
	}
	options, err := createOptions(spec)
	if err != nil {
		return "", err
	}
	ctx, c, err := e.begin(ctx, "ContainerCreate")
	if err != nil {
		return "", err
	}
	defer c.end()
	result, err := e.client.ContainerCreate(ctx, options)
	if err != nil {
		return "", c.fail(ctx, err, expectation{
			missing:   []subject{{objectImage, spec.Image}},
			conflicts: []engine.ConflictReason{engine.ConflictNameInUse},
		})
	}
	return result.ID, nil
}

// ContainerStart starts a container.
func (e *Engine) ContainerStart(ctx context.Context, id string) error {
	if id == "" {
		return missing(objectContainer, id)
	}
	ctx, c, err := e.begin(ctx, "ContainerStart")
	if err != nil {
		return err
	}
	defer c.end()
	if _, err := e.client.ContainerStart(ctx, id, client.ContainerStartOptions{}); err != nil {
		return c.fail(ctx, err, expectation{missing: []subject{{objectContainer, id}}})
	}
	return nil
}

// ContainerKill sends a signal to a container.
func (e *Engine) ContainerKill(ctx context.Context, id, signal string) error {
	if id == "" {
		return missing(objectContainer, id)
	}
	ctx, c, err := e.begin(ctx, "ContainerKill")
	if err != nil {
		return err
	}
	defer c.end()
	if _, err := e.client.ContainerKill(ctx, id, client.ContainerKillOptions{Signal: signal}); err != nil {
		return c.fail(ctx, err, expectation{
			missing:   []subject{{objectContainer, id}},
			conflicts: []engine.ConflictReason{engine.ConflictNotRunning},
		})
	}
	return nil
}

// ContainerUpdate sets the restart policy of a container. The request
// carries the policy alone; an empty policy reaches the engine as it is
// and changes nothing there (F-087).
func (e *Engine) ContainerUpdate(ctx context.Context, id string, policy engine.RestartPolicy) error {
	if id == "" {
		return missing(objectContainer, id)
	}
	ctx, c, err := e.begin(ctx, "ContainerUpdate")
	if err != nil {
		return err
	}
	defer c.end()
	_, err = e.client.ContainerUpdate(ctx, id, client.ContainerUpdateOptions{
		RestartPolicy: &container.RestartPolicy{Name: container.RestartPolicyMode(policy)},
	})
	if err != nil {
		return c.fail(ctx, err, expectation{missing: []subject{{objectContainer, id}}})
	}
	return nil
}

// ContainerWait waits until a container does not run and returns its exit
// status. The engine answers at once and sends the exit status when the
// container has stopped (F-512); when the context ends before that, the
// stream is closed and the wait ends.
func (e *Engine) ContainerWait(ctx context.Context, id string) (int, error) {
	if id == "" {
		return 0, missing(objectContainer, id)
	}
	ctx, c, err := e.begin(ctx, "ContainerWait")
	if err != nil {
		return 0, err
	}
	defer c.end()
	expected := expectation{missing: []subject{{objectContainer, id}}}
	waiting := e.client.ContainerWait(ctx, id, client.ContainerWaitOptions{})
	select {
	case response := <-waiting.Result:
		return waited(c, response)
	case err := <-waiting.Error:
		return 0, c.fail(ctx, err, expected)
	case <-ctx.Done():
	}
	// The goroutine of the library that reads the answer ends when the
	// stream is closed: it then has the answer or an error.
	c.end()
	select {
	case response := <-waiting.Result:
		return waited(c, response)
	case err := <-waiting.Error:
		return 0, c.fail(ctx, err, expected)
	}
}

// waited returns the exit status that the answer to a wait states. An
// answer that carries an error of the engine in the place of a status has
// no fact: it is returned with the status of the answer.
func waited(c *call, response container.WaitResponse) (int, error) {
	if response.Error != nil {
		return 0, &engine.ResponseError{Status: int(c.status.Load()), Message: response.Error.Message}
	}
	return int(response.StatusCode), nil
}

// ContainerRemove removes a container.
func (e *Engine) ContainerRemove(ctx context.Context, id string, options engine.RemoveOptions) error {
	if id == "" {
		return missing(objectContainer, id)
	}
	ctx, c, err := e.begin(ctx, "ContainerRemove")
	if err != nil {
		return err
	}
	defer c.end()
	_, err = e.client.ContainerRemove(ctx, id, client.ContainerRemoveOptions{Force: options.Force, RemoveVolumes: options.Volumes})
	if err != nil {
		return c.fail(ctx, err, expectation{
			missing:   []subject{{objectContainer, id}},
			conflicts: []engine.ConflictReason{engine.ConflictRemovalInProgress, engine.ConflictRunning},
		})
	}
	return nil
}

// ContainerLogs returns the last tail lines of the log of a container,
// with the timestamps of the engine. The engine sends the two output
// streams as frames (F-111); the lines of both are returned in the order
// of the frames.
func (e *Engine) ContainerLogs(ctx context.Context, id string, tail int) ([]byte, error) {
	if id == "" {
		return nil, missing(objectContainer, id)
	}
	ctx, c, err := e.begin(ctx, "ContainerLogs")
	if err != nil {
		return nil, err
	}
	defer c.end()
	logs, err := e.client.ContainerLogs(ctx, id, client.ContainerLogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Timestamps: true,
		Tail:       strconv.Itoa(tail),
	})
	if err != nil {
		return nil, c.fail(ctx, err, expectation{missing: []subject{{objectContainer, id}}})
	}
	lines := &bounded{limit: maxLog}
	err = demultiplex(lines, lines, logs)
	// The stream of the call is closed when the method returns. What the
	// close of the body says adds nothing to the error of the read.
	_ = logs.Close()
	if err != nil {
		return nil, c.noAnswer(ctx, err)
	}
	return lines.buffer.Bytes(), nil
}

// maxStats bounds the answer with the use of a container.
const maxStats = 1 << 20

// ContainerMemory returns the memory that a container uses without the file
// cache that the kernel can give back. The engine answers once, without the
// pause of a second reading, and states zero for a container that does not run
// (F-2910).
func (e *Engine) ContainerMemory(ctx context.Context, id string) (int64, error) {
	if id == "" {
		return 0, missing(objectContainer, id)
	}
	ctx, c, err := e.begin(ctx, "ContainerMemory")
	if err != nil {
		return 0, err
	}
	defer c.end()
	answer, err := e.client.ContainerStats(ctx, id, client.ContainerStatsOptions{})
	if err != nil {
		return 0, c.fail(ctx, err, expectation{missing: []subject{{objectContainer, id}}})
	}
	var stats container.StatsResponse
	err = json.NewDecoder(io.LimitReader(answer.Body, maxStats)).Decode(&stats)
	_ = answer.Body.Close()
	if err != nil {
		return 0, c.noAnswer(ctx, err)
	}
	used := stats.MemoryStats.Usage
	// The name of the cache differs between the two versions of the control
	// groups.
	for _, name := range []string{"total_inactive_file", "inactive_file"} {
		if cache, stated := stats.MemoryStats.Stats[name]; stated {
			if cache < used {
				used -= cache
			}
			break
		}
	}
	return int64(min(used, math.MaxInt64)), nil
}

// ContainerFollow copies the log of a container to the streams, from its
// beginning, until the engine ends the stream: the container has stopped
// and its log has ended (F-985). The engine sends the two output streams
// as frames (F-111), without timestamps here. The stream of the call
// stays open while the container runs, so the end of the context closes
// it, which ends the copy (F-986).
func (e *Engine) ContainerFollow(ctx context.Context, id string, streams engine.Streams) error {
	if id == "" {
		return missing(objectContainer, id)
	}
	ctx, c, err := e.begin(ctx, "ContainerFollow")
	if err != nil {
		return err
	}
	defer c.end()
	logs, err := e.client.ContainerLogs(ctx, id, client.ContainerLogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Follow:     true,
	})
	if err != nil {
		return c.fail(ctx, err, expectation{missing: []subject{{objectContainer, id}}})
	}
	// The library ties the connection to the context only until the
	// engine has answered. From here on this function does: the end of
	// the context closes the stream, which ends the copy below.
	stop := context.AfterFunc(ctx, c.end)
	defer stop()
	stdout, stderr := streams.Stdout, streams.Stderr
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	taken := &taking{}
	err = cutShort(ctx, demultiplex(taken.over(stdout), taken.over(stderr), logs))
	// The stream of the call is closed when the method returns. What the
	// close of the body says adds nothing to the error of the copy.
	_ = logs.Close()
	switch {
	case err == nil:
		return nil
	case taken.err != nil:
		// The stream that takes the copy failed: the error is that of the
		// caller, and no answer of the engine is missing.
		return taken.err
	default:
		return c.noAnswer(ctx, err)
	}
}

// ContainerTail copies the selected part of the log of a container to the
// streams, with the timestamps of the engine. The bounds of the selection
// travel as seconds since the epoch with nine decimal places, which the
// engine reads to the nanosecond (F-1033). With Follow the stream of the
// call stays open while the container runs, so the end of the context
// closes it, which ends the copy (F-986).
func (e *Engine) ContainerTail(ctx context.Context, id string, selection engine.LogSelection, streams engine.Streams) error {
	if id == "" {
		return missing(objectContainer, id)
	}
	ctx, c, err := e.begin(ctx, "ContainerTail")
	if err != nil {
		return err
	}
	defer c.end()
	options := client.ContainerLogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Timestamps: true,
		Follow:     selection.Follow,
		Tail:       "all",
	}
	if selection.Tail >= 0 {
		options.Tail = strconv.Itoa(selection.Tail)
	}
	if !selection.Since.IsZero() {
		options.Since = epochSeconds(selection.Since)
	}
	if !selection.Until.IsZero() {
		options.Until = epochSeconds(selection.Until)
	}
	logs, err := e.client.ContainerLogs(ctx, id, options)
	if err != nil {
		return c.fail(ctx, err, expectation{missing: []subject{{objectContainer, id}}})
	}
	// The library ties the connection to the context only until the
	// engine has answered. From here on this function does: the end of
	// the context closes the stream, which ends the copy below.
	stop := context.AfterFunc(ctx, c.end)
	defer stop()
	stdout, stderr := streams.Stdout, streams.Stderr
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	taken := &taking{}
	err = cutShort(ctx, demultiplex(taken.over(stdout), taken.over(stderr), logs))
	// The stream of the call is closed when the method returns. What the
	// close of the body says adds nothing to the error of the copy.
	_ = logs.Close()
	switch {
	case err == nil:
		return nil
	case taken.err != nil:
		// The stream that takes the copy failed: the error is that of the
		// caller, and no answer of the engine is missing.
		return taken.err
	default:
		return c.noAnswer(ctx, err)
	}
}

// epochSeconds returns a time as the seconds since the epoch with nine
// decimal places, the form in which a request names a time.
func epochSeconds(at time.Time) string {
	return strconv.FormatInt(at.Unix(), 10) + "." + fmt.Sprintf("%09d", at.Nanosecond())
}

// taking notes the first error of a writer that takes a copy, so that it
// is told apart from an error of the stream that is read.
type taking struct {
	err error
}

// over returns a writer that writes to w and notes its first error.
func (t *taking) over(w io.Writer) io.Writer {
	return writerFunc(func(p []byte) (int, error) {
		n, err := w.Write(p)
		if err != nil && t.err == nil {
			t.err = err
		}
		return n, err
	})
}

// writerFunc is a function as a writer.
type writerFunc func(p []byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// bounded is a buffer that refuses to grow beyond its limit.
type bounded struct {
	buffer bytes.Buffer
	limit  int
}

func (b *bounded) Write(p []byte) (int, error) {
	if b.buffer.Len()+len(p) > b.limit {
		return 0, &FrameError{Reason: "the log is longer than " + strconv.Itoa(b.limit) + " bytes"}
	}
	return b.buffer.Write(p)
}

// ContainerStatPath describes a path in the file system of a container.
//
// The answer 404 to its request has no message, as no answer to a HEAD
// request has one, and it stands for a container that does not exist
// (F-744) and for a path that does not exist in a container (F-783)
// alike. After such an answer the method inspects the container, which
// tells the two apart: a container that does not exist is a
// NotFoundError, and a path that does not exist a ResponseError with the
// status 404.
func (e *Engine) ContainerStatPath(ctx context.Context, id, path string) (engine.PathStat, error) {
	if id == "" {
		return engine.PathStat{}, missing(objectContainer, id)
	}
	ctx, c, err := e.begin(ctx, "ContainerStatPath")
	if err != nil {
		return engine.PathStat{}, err
	}
	defer c.end()
	result, err := e.client.ContainerStatPath(ctx, id, client.ContainerStatPathOptions{Path: path})
	if err == nil {
		return engine.PathStat{Name: result.Stat.Name, Mode: result.Stat.Mode, LinkTarget: result.Stat.LinkTarget}, nil
	}
	if c.status.Load() != http.StatusNotFound {
		return engine.PathStat{}, c.fail(ctx, err)
	}
	c.end()
	second := &call{request: c.request}
	defer second.end()
	ctx = context.WithValue(ctx, callKey{}, second)
	if _, err := e.client.ContainerInspect(ctx, id, client.ContainerInspectOptions{}); err != nil {
		return engine.PathStat{}, second.fail(ctx, err, expectation{missing: []subject{{objectContainer, id}}})
	}
	return engine.PathStat{}, &engine.ResponseError{Status: http.StatusNotFound}
}

// ContainerReadFile returns the content of a regular file in a container,
// at most limit bytes of it, with the description of the path. The engine
// sends the path as a tar archive whose one entry is the file (F-1202).
// The description comes from the header of the answer; a path that is no
// regular file gives no content, and the archive is not read then.
func (e *Engine) ContainerReadFile(ctx context.Context, id, path string, limit int64) (engine.PathStat, []byte, error) {
	if id == "" {
		return engine.PathStat{}, nil, missing(objectContainer, id)
	}
	ctx, c, err := e.begin(ctx, "ContainerReadFile")
	if err != nil {
		return engine.PathStat{}, nil, err
	}
	defer c.end()
	result, err := e.client.CopyFromContainer(ctx, id, client.CopyFromContainerOptions{SourcePath: path})
	if err != nil {
		return engine.PathStat{}, nil, c.fail(ctx, err, expectation{missing: []subject{{objectContainer, id}}})
	}
	// The stream of the call is closed when the method returns. What the
	// close of the body says adds nothing to the result of the read.
	defer func() { _ = result.Content.Close() }()
	stat := engine.PathStat{Name: result.Stat.Name, Mode: result.Stat.Mode, LinkTarget: result.Stat.LinkTarget, Size: result.Stat.Size}
	if !stat.Mode.IsRegular() || limit <= 0 {
		return stat, nil, nil
	}
	archive := tar.NewReader(result.Content)
	header, err := archive.Next()
	if err != nil {
		return engine.PathStat{}, nil, c.noAnswer(ctx, err)
	}
	if header.Typeflag != tar.TypeReg {
		return stat, nil, nil
	}
	content, err := io.ReadAll(io.LimitReader(archive, limit))
	if err != nil {
		return engine.PathStat{}, nil, c.noAnswer(ctx, err)
	}
	return stat, content, nil
}

// ContainerUpload extracts a tar archive into the directory path of a
// container.
func (e *Engine) ContainerUpload(ctx context.Context, id, path string, archive io.Reader) error {
	if id == "" {
		return missing(objectContainer, id)
	}
	ctx, c, err := e.begin(ctx, "ContainerUpload")
	if err != nil {
		return err
	}
	defer c.end()
	_, err = e.client.CopyToContainer(ctx, id, client.CopyToContainerOptions{
		DestinationPath: path,
		Content:         archive,
		// A file of the archive may replace a directory of the container
		// and the other way round, as the request allows without the
		// parameter that the library adds otherwise.
		AllowOverwriteDirWithFile: true,
	})
	if err != nil {
		return c.fail(ctx, err, expectation{missing: []subject{{objectContainer, id}}})
	}
	return nil
}
