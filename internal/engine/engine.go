// Package engine is the one interface of starshift to Docker Engine. No
// other package talks to the engine: every request that a procedure of
// docs/design/design.md sends is a method of Engine.
//
// A method means what the request of the Engine API with the same name
// means, so that an implementation over the API maps each method to one
// request. Facts about the behaviour of the engine are cited as F-nnn from
// docs/design/assumptions.md.
//
// # Rules for every method
//
// A method takes the context of the request first. Every request has a
// deadline (design, section 2, item 7), which the context carries.
//
// A method names a container by its identifier, never by its name
// (design, rule R1). A network is named by its identifier as well. A
// volume is named by its name, which is its only identifier (F-669), and
// an image by a reference.
//
// A method returns one of the error types of this package, so that a
// caller tells the cases apart with errors.As: NotFoundError,
// NoSuchImageError, ConflictError, ResponseError and NoAnswerError. After a
// NoAnswerError the request may or may not have been carried out, and for
// some requests it may still be carried out later (design, section 2, item
// 7).
package engine

import (
	"context"
	"io"
)

// Engine is the Docker Engine of one server.
type Engine interface {
	// Info returns the identifier and the version of the engine (GET
	// /info, F-112). The identifier is compared with VERSION before the
	// first changing request (design, section 2, item 5).
	Info(ctx context.Context) (Info, error)

	// ContainerList returns the containers in every state that carry all
	// the given labels with the given values (GET /containers/json). Without
	// labels it returns every container of the server. It is the
	// observation of design, section 4.1: containers are found by their
	// labels, which are fixed for the life of a container (F-113).
	ContainerList(ctx context.Context, labels map[string]string) ([]ContainerSummary, error)

	// ContainerInspect returns one container (GET /containers/{id}/json).
	// The state, the exit status and the start time stay readable on a
	// container that has exited until it is removed (F-121). A container
	// that does not exist is a NotFoundError (404, F-740).
	ContainerInspect(ctx context.Context, id string) (Container, error)

	// ContainerCreate creates a container and returns its identifier (POST
	// /containers/create; design, rule R3, step 2). The container gets all
	// its networks and their aliases at creation (F-175, F-186). A name in
	// use is a ConflictError with the reason ConflictNameInUse (409,
	// F-116). An image that the server does not hold is a NoSuchImageError
	// (404, F-547): the request pulls nothing. Nothing starts the
	// container but ContainerStart (F-085). After a NoAnswerError the
	// container may exist (F-514).
	ContainerCreate(ctx context.Context, spec ContainerSpec) (string, error)

	// ContainerStart starts a container that ContainerCreate returned (POST
	// /containers/{id}/start; design, rule R3, step 4). Host ports are
	// bound during the start (F-552); when a port is in use the request
	// fails and the container stays in the state created (F-558). A
	// container that was removed is a NotFoundError (F-534). After a
	// NoAnswerError the container may run (F-513).
	ContainerStart(ctx context.Context, id string) error

	// ContainerKill sends a signal to a container (POST
	// /containers/{id}/kill; design, rule R4, step 3). The signal is
	// written with its prefix, for example SIGTERM. The stop signal of the
	// container, SIGKILL, and any signal for a container without a stop
	// signal cancel the restart manager (F-522, F-523), also in the state
	// restarting, where no signal is sent (F-671). A container that does
	// not run is a ConflictError with the reason ConflictNotRunning (409,
	// F-672), a container that does not exist a NotFoundError (F-672). The
	// request runs to completion when its client is gone (F-511).
	ContainerKill(ctx context.Context, id, signal string) error

	// ContainerUpdate sets the restart policy of a container (POST
	// /containers/{id}/update; design, rule R4, step 2). The policy applies
	// to a stopped container too (F-086) and to the live restart manager
	// (F-536). An empty policy changes nothing: restarts are switched off
	// with RestartNo (F-087). A container that does not exist is a
	// NotFoundError (404, F-741). The request runs to completion when its
	// client is gone (F-519).
	ContainerUpdate(ctx context.Context, id string, policy RestartPolicy) error

	// ContainerWait waits until a container does not run and returns its
	// exit status (POST /containers/{id}/wait; design, rule R4, step 4).
	// It returns at once for a container that does not run, also for one
	// that was never started (F-530). The caller bounds the wait with the
	// deadline of ctx; when it passes, the error is a NoAnswerError that
	// wraps the cause, only the observation has ended and the container is
	// not affected (F-512). A container that does not exist is a
	// NotFoundError at once (404, F-742).
	ContainerWait(ctx context.Context, id string) (int, error)

	// ContainerRemove removes a container (DELETE /containers/{id};
	// design, rule R2, step 3). With Force one request kills and removes a
	// container that runs, and the answer means that the container is gone
	// (F-658): every process in it has ended, also one started by exec
	// (F-665), and a start that arrives later fails (F-534). With Volumes
	// the anonymous volumes of the container are removed and no other
	// volume (F-654). A container that does not exist is a NotFoundError
	// (404, F-656), which a caller counts as removed. A removal that
	// another request already performs is a ConflictError with the reason
	// ConflictRemovalInProgress (409, F-657), which a caller repeats.
	// Without Force a container that runs is a ConflictError with the
	// reason ConflictRunning (409, F-656). The request runs to completion
	// when its client is gone (F-515).
	ContainerRemove(ctx context.Context, id string, options RemoveOptions) error

	// ContainerLogs returns the last tail lines of the log of a container,
	// as the engine wrote them and with its timestamps (GET
	// /containers/{id}/logs; design, rule R2, step 2). It works for a
	// container that has stopped with the logging drivers json-file and
	// local (F-673). A driver that cannot be read is a ResponseError with
	// the status 501 (F-674), a container that is being removed a
	// ConflictError (409, F-675), and a container that does not exist a
	// NotFoundError (404, F-743).
	ContainerLogs(ctx context.Context, id string, tail int) ([]byte, error)

	// ContainerMemory returns the memory that a running container uses, in
	// bytes and without the file cache that the kernel can give back (GET
	// /containers/{id}/stats, one reading; F-2910). A container that does not
	// run uses none. One that does not exist is a NotFoundError.
	ContainerMemory(ctx context.Context, id string) (int64, error)

	// ContainerFollow copies the log of a container to the streams, from
	// its beginning and as the engine writes it, until the container has
	// stopped and its log has ended (GET /containers/{id}/logs with
	// follow; design, section 9.1, step 2). What the process wrote to its
	// standard output reaches Stdout, and what it wrote to its standard
	// error Stderr, each without a timestamp (F-985). For a container that
	// has stopped it copies the whole log and returns (F-673). The caller
	// bounds the request with ctx; when ctx ends, only the copy ends, the
	// error is a NoAnswerError that wraps the cause, and the container is
	// not affected (F-986). A driver that cannot be read is a
	// ResponseError with the status 501 (F-674), and a container that does
	// not exist a NotFoundError (404, F-743). An error of a stream that
	// takes the copy ends it and is returned as it is.
	ContainerFollow(ctx context.Context, id string, streams Streams) error

	// ContainerTail copies the selected part of the log of a container to
	// the streams, every line with the timestamp of the engine and one
	// space before it (GET /containers/{id}/logs with timestamps;
	// docs/spec/14-operations.md, OPR-016 to OPR-019). What the process
	// wrote to its standard output reaches Stdout, and what it wrote to
	// its standard error Stderr (F-1032). Without Follow the request
	// returns when the selection has been copied, for a container in any
	// state (F-673). With Follow it stays open for the lines that the
	// container writes later and returns when the container has stopped
	// (F-985); when ctx ends before, only the copy ends, the error is a
	// NoAnswerError that wraps the cause, and the container is not
	// affected (F-986). A driver that cannot be read is a ResponseError
	// with the status 501 (F-674), and a container that does not exist a
	// NotFoundError (404, F-743). An error of a stream that takes the copy
	// ends it and is returned as it is.
	ContainerTail(ctx context.Context, id string, selection LogSelection, streams Streams) error

	// ContainerStatPath describes a path in the file system of a container
	// (HEAD /containers/{id}/archive; design, rule R3, step 3). A symbolic
	// link is reported as the link itself, with its resolved target
	// (F-076, F-077). A container that does not exist is a NotFoundError
	// (404, F-744).
	ContainerStatPath(ctx context.Context, id, path string) (PathStat, error)

	// ContainerUpload extracts a tar archive into the directory path of a
	// container (PUT /containers/{id}/archive; design, rule R3, step 3;
	// docs/design/ingress.md, section 6). It works before the first start
	// (F-069) and on a container that runs or has stopped (F-070). The
	// archive may be compressed (F-080). A container that does not exist
	// is a NotFoundError (404, F-745).
	ContainerUpload(ctx context.Context, id, path string, archive io.Reader) error

	// ContainerReadFile returns the content of a regular file in the file
	// system of a container, at most limit bytes of it, with the
	// description of the path (GET /containers/{id}/archive; design, rule
	// R3, step 3). It works on a container that was created and never
	// started, as the upload does (F-069, F-1202). A path that is no
	// regular file, such as a symbolic link or a directory, gives its
	// description and no content. A file larger than limit gives its first
	// limit bytes, and Size tells the two apart. A container that does not
	// exist is a NotFoundError, and a path that does not exist in a
	// container a ResponseError with the status 404 (F-1202).
	ContainerReadFile(ctx context.Context, id, path string, limit int64) (PathStat, []byte, error)

	// ExecCreate prepares a process in a container that runs and returns
	// the identifier of the exec (POST /containers/{id}/exec). A container
	// that does not exist is a NotFoundError, one that does not run a
	// ConflictError with the reason ConflictNotRunning (F-659).
	ExecCreate(ctx context.Context, container string, spec ExecSpec) (string, error)

	// ExecStart starts the process of an exec, sends it the standard input
	// of streams until its end or until the output of the process has
	// ended, closes an input that is an io.Closer then, and copies its output there until its streams close (POST
	// /exec/{id}/start, F-660). It returns no exit status: that is read
	// with ExecInspect after the stream ended (F-662). An exec that is not
	// known, or whose container was removed, is a NotFoundError, and a
	// container that does not run a ConflictError (F-664). An exec that
	// was started before is not refused: the engine writes its message
	// into the standard output of streams, and the request ends without
	// an error, so a caller starts an exec once (F-664). The process is
	// not ended when its client is gone (F-516): after a NoAnswerError it
	// may run, and run on.
	ExecStart(ctx context.Context, id string, streams Streams) error

	// ExecInspect returns the state of an exec (GET /exec/{id}/json,
	// F-662). The record of an exec is kept for a few minutes after its
	// process ended and only while its container exists (F-663); after
	// that, and after a forced removal of the container (F-665), the
	// answer is a NotFoundError and the outcome of the process is unknown.
	ExecInspect(ctx context.Context, id string) (Exec, error)

	// NetworkCreate creates a network and returns its identifier (POST
	// /networks/create; design, section 7.1, phase prepare). A name in use
	// is a ConflictError with the reason ConflictNameInUse (409, F-677).
	NetworkCreate(ctx context.Context, spec NetworkSpec) (string, error)

	// NetworkList returns the networks that carry all the given labels
	// with the given values, or every network without labels (GET
	// /networks). The ingress networks of a server are found this way
	// (docs/design/ingress.md, section 7.1).
	NetworkList(ctx context.Context, labels map[string]string) ([]Network, error)

	// NetworkConnect attaches a container to a network (POST
	// /networks/{id}/connect; docs/design/ingress.md, section 7.5). It
	// gives no gateway priority, so the other endpoints of the container
	// stay as they are (F-681). A container that runs and is attached
	// already is a ResponseError with the status 403 (F-679). A container
	// that does not exist is a NotFoundError (404, F-746), and so is a
	// network that does not exist when the container runs (F-747); for a
	// container that does not run, the engine accepts such a network
	// (F-748). The outcome after a NoAnswerError is not known (F-518): the
	// caller inspects the container in every case.
	NetworkConnect(ctx context.Context, network, container string) error

	// NetworkDisconnect detaches a container from a network (POST
	// /networks/{id}/disconnect; docs/design/ingress.md, section 7.5). A
	// container that is not attached is a ResponseError with the status
	// 500, a network or container that does not exist a NotFoundError
	// (F-680). The request runs to completion when its client is gone
	// (F-519).
	NetworkDisconnect(ctx context.Context, network, container string) error

	// NetworkRemove removes a network (DELETE /networks/{id}). A network
	// with attached endpoints is a ResponseError with the status 403, a
	// network that does not exist a NotFoundError (F-678).
	NetworkRemove(ctx context.Context, id string) error

	// VolumeCreate creates a volume (POST /volumes/create; design, section
	// 5.4, step 2). Under the name of an existing volume it returns that
	// volume with its own labels and without an error (F-667), so a caller
	// checks the labels of the answer.
	VolumeCreate(ctx context.Context, spec VolumeSpec) (Volume, error)

	// VolumeInspect returns one volume (GET /volumes/{name}; design,
	// section 5.4, step 2).
	VolumeInspect(ctx context.Context, name string) (Volume, error)

	// VolumeList returns the volumes that carry all the given labels with
	// the given values, or every volume without labels (GET /volumes).
	VolumeList(ctx context.Context, labels map[string]string) ([]Volume, error)

	// VolumeSizes returns the size in bytes of every volume for which the
	// engine reports one, by the name of the volume (GET /system/df with
	// the type volume; F-2008). The engine reads every volume of the
	// server for it, so the answer can take long and a caller sets a
	// deadline of its own. A volume of a driver that reports no size is
	// not in the answer.
	VolumeSizes(ctx context.Context) (map[string]int64, error)

	// VolumeRemove deletes a volume by its name (DELETE /volumes/{name};
	// design, section 9.4). No other procedure sends this request (design,
	// invariant 8). A volume that a container references, in whatever
	// state, is refused with a ConflictError of the reason ConflictInUse
	// (F-539).
	VolumeRemove(ctx context.Context, name string) error

	// ImagePull pulls an image by a reference that names a digest (POST
	// /images/create; design, rule R3, step 2, and section 7.1, phase
	// preflight), with the credentials of its registry, which the request
	// carries and the server does not keep (F-258). The pull is cancelled
	// when its client is gone (F-517), so a pull without an answer is
	// repeated. The image is then held under the reference that was
	// pulled, and a second pull changes nothing (F-549, F-952). A digest
	// or a repository that the registry does not hold is a ResponseError
	// with the status 404, and never a NoSuchImageError; a registry that
	// cannot be reached is a ResponseError with the status 500 (F-952). A
	// failure that the engine reports while it pulls is a ResponseError
	// without a status.
	ImagePull(ctx context.Context, reference string, auth RegistryAuth) error

	// ImageResolve asks the registry of a reference which image the
	// reference names, through the daemon of the server and without a
	// pull (GET /distribution/{name}/json, F-912), with the credentials
	// of the registry. The answer lists platforms for an image index
	// only: for a single image manifest it lists none (F-953). A tag, a
	// digest and a repository that the registry does not hold are a
	// ResponseError with the status 404, and a registry that cannot be
	// reached or whose certificate the daemon cannot verify is one with
	// the status 500 (F-953, F-957). What the engine answers to
	// credentials that a registry refuses is documented and not
	// established by a test (F-604).
	ImageResolve(ctx context.Context, reference string, auth RegistryAuth) (Descriptor, error)

	// ImageInspect returns an image that the server holds (GET
	// /images/{name}/json; design, section 5.4, step 2), with its
	// platform and with the health check that it declares (F-954). An
	// image that was pulled by digest has the reference of the pull as
	// its one reference (F-959). An image that the server does not hold
	// is a NoSuchImageError (F-785).
	ImageInspect(ctx context.Context, reference string) (Image, error)

	// ImageTag gives an image that the server holds, named by source, the
	// further reference target, a repository with a tag (POST
	// /images/{name}/tag; docs/spec/03-build-and-images.md, IMG-035).
	// The image keeps its other references, and a tag that the image
	// carries already changes nothing (F-1114). A tag that names another
	// image is moved to this one without an error, so a caller that must
	// never move a tag looks it up first (F-1114). An image that the
	// server does not hold is a NoSuchImageError (404, F-1115).
	ImageTag(ctx context.Context, source, target string) error

	// ImageRemove deletes an image by a reference, without force (DELETE
	// /images/{name}; design, section 7.2, rule 5). While other references
	// to the image exist, only the reference is removed (F-541). The last
	// reference of an image that a container uses is refused with a
	// ConflictError of the reason ConflictInUse (409, F-542).
	ImageRemove(ctx context.Context, reference string) error
}

// RemoveOptions are the options of a container removal.
type RemoveOptions struct {
	// Force kills a container that runs before it removes it.
	Force bool
	// Volumes removes the anonymous volumes of the container.
	Volumes bool
}
