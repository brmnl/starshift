package stream

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/transport"
)

const (
	containerID = "f8c4e829b7b9d4ceb9abb3e607862dd8e597804a13635bc69526f534fcc237d3"
	otherID     = "0000000000000000000000000000000000000000000000000000000000000000"

	// closedPort is an address of the machine itself on which nothing
	// listens.
	closedPort = "127.0.0.1:1"
)

// message returns the body of an error answer of the engine.
func message(text string) string {
	return `{"message":` + quoted(text) + `}` + "\n"
}

// quoted returns a text as a JSON string. The texts of the tests hold no
// character that needs more than a backslash.
func quoted(text string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(text) + `"`
}

// The error answers below are those that Docker Engine 29.8.2 and 29.10.2
// gave on the test server (docs/design/assumptions.md, at the facts that
// the cases name), with shortened identifiers where a message holds one
// that the request did not give.
func TestErrors_RecordedAnswers(t *testing.T) {
	ctx := context.Background()
	const exec = "POST /exec/" + containerID + "/start"
	tests := []struct {
		name    string
		request string
		reply   reply
		send    func(e *Engine) error
		want    error
	}{
		{
			// F-740.
			name: "inspect_of_a_container_that_does_not_exist", request: "GET /containers/" + containerID + "/json",
			reply: reply{status: 404, body: message("No such container: " + containerID)},
			send:  func(e *Engine) error { _, err := e.ContainerInspect(ctx, containerID); return err },
			want:  &engine.NotFoundError{Kind: engine.KindContainer, ID: containerID},
		},
		{
			// F-791: the message names the request first.
			name: "kill_of_a_container_that_does_not_exist", request: "POST /containers/" + containerID + "/kill",
			reply: reply{status: 404, body: message("cannot kill container: " + containerID + ": No such container: " + containerID)},
			send:  func(e *Engine) error { return e.ContainerKill(ctx, containerID, engine.SignalTerminate) },
			want:  &engine.NotFoundError{Kind: engine.KindContainer, ID: containerID},
		},
		{
			// F-672.
			name: "kill_of_a_container_that_does_not_run", request: "POST /containers/" + containerID + "/kill",
			reply: reply{status: 409, body: message("cannot kill container: " + containerID + ": container " + containerID + " is not running")},
			send:  func(e *Engine) error { return e.ContainerKill(ctx, containerID, engine.SignalTerminate) },
			want:  &engine.ConflictError{Reason: engine.ConflictNotRunning, Message: "cannot kill container: " + containerID + ": container " + containerID + " is not running"},
		},
		{
			// F-116.
			name: "creation_with_a_name_in_use", request: "POST /containers/create",
			reply: reply{status: 409, body: message(`Conflict. The container name "/web" is already in use by container "` + otherID + `". You have to remove (or rename) that container to be able to reuse that name.`)},
			send: func(e *Engine) error {
				_, err := e.ContainerCreate(ctx, engine.ContainerSpec{Name: "web", Image: "shop:1"})
				return err
			},
			want: &engine.ConflictError{Reason: engine.ConflictNameInUse, Message: `Conflict. The container name "/web" is already in use by container "` + otherID + `". You have to remove (or rename) that container to be able to reuse that name.`},
		},
		{
			// F-547.
			name: "creation_with_an_image_that_the_server_does_not_hold", request: "POST /containers/create",
			reply: reply{status: 404, body: message("No such image: shop:1")},
			send: func(e *Engine) error {
				_, err := e.ContainerCreate(ctx, engine.ContainerSpec{Name: "web", Image: "shop:1"})
				return err
			},
			want: &engine.NoSuchImageError{Reference: "shop:1"},
		},
		{
			// F-793.
			name: "creation_with_a_host_name_that_is_too_long", request: "POST /containers/create",
			reply: reply{status: 400, body: message(`hostname "hhh" is too long (maximum 64 bytes)`)},
			send: func(e *Engine) error {
				_, err := e.ContainerCreate(ctx, engine.ContainerSpec{Name: "web", Image: "shop:1"})
				return err
			},
			want: &engine.ResponseError{Status: 400, Message: `hostname "hhh" is too long (maximum 64 bytes)`},
		},
		{
			// F-780: an answer 404 that names no object of the request is
			// no NotFoundError.
			name: "start_with_a_network_that_does_not_exist", request: "POST /containers/" + containerID + "/start",
			reply: reply{status: 404, body: message("failed to set up container networking: network shop not found")},
			send:  func(e *Engine) error { return e.ContainerStart(ctx, containerID) },
			want:  &engine.ResponseError{Status: 404, Message: "failed to set up container networking: network shop not found"},
		},
		{
			// F-781.
			name: "start_with_a_port_in_use", request: "POST /containers/" + containerID + "/start",
			reply: reply{status: 500, body: message("failed to set up container networking: driver failed programming external connectivity on endpoint web (" + otherID + "): Bind for 127.0.0.1:8080 failed: port is already allocated")},
			send:  func(e *Engine) error { return e.ContainerStart(ctx, containerID) },
			want:  &engine.ResponseError{Status: 500, Message: "failed to set up container networking: driver failed programming external connectivity on endpoint web (" + otherID + "): Bind for 127.0.0.1:8080 failed: port is already allocated"},
		},
		{
			// F-792: the answer 304 is no error.
			name: "start_of_a_container_that_runs", request: "POST /containers/" + containerID + "/start",
			reply: reply{status: 304},
			send:  func(e *Engine) error { return e.ContainerStart(ctx, containerID) },
		},
		{
			// F-656.
			name: "removal_of_a_container_that_runs", request: "DELETE /containers/" + containerID,
			reply: reply{status: 409, body: message(`cannot remove container "` + containerID + `": container is running: stop the container before removing or force remove`)},
			send:  func(e *Engine) error { return e.ContainerRemove(ctx, containerID, engine.RemoveOptions{}) },
			want:  &engine.ConflictError{Reason: engine.ConflictRunning, Message: `cannot remove container "` + containerID + `": container is running: stop the container before removing or force remove`},
		},
		{
			// F-657.
			name: "removal_that_is_in_progress", request: "DELETE /containers/" + containerID,
			reply: reply{status: 409, body: message("removal of container " + containerID + " is already in progress")},
			send:  func(e *Engine) error { return e.ContainerRemove(ctx, containerID, engine.RemoveOptions{Force: true}) },
			want:  &engine.ConflictError{Reason: engine.ConflictRemovalInProgress, Message: "removal of container " + containerID + " is already in progress"},
		},
		{
			// F-656: a paused container has no reason of its own.
			name: "removal_of_a_container_that_is_paused", request: "DELETE /containers/" + containerID,
			reply: reply{status: 409, body: message(`cannot remove container "web": container is paused and must be unpaused first`)},
			send:  func(e *Engine) error { return e.ContainerRemove(ctx, containerID, engine.RemoveOptions{}) },
			want:  &engine.ConflictError{Reason: engine.ConflictOther, Message: `cannot remove container "web": container is paused and must be unpaused first`},
		},
		{
			// F-658.
			name: "forced_removal_that_cannot_kill", request: "DELETE /containers/" + containerID,
			reply: reply{status: 500, body: message("could not kill container: tried to kill container, but did not receive an exit event")},
			send:  func(e *Engine) error { return e.ContainerRemove(ctx, containerID, engine.RemoveOptions{Force: true}) },
			want:  &engine.ResponseError{Status: 500, Message: "could not kill container: tried to kill container, but did not receive an exit event"},
		},
		{
			// F-674.
			name: "log_that_cannot_be_read", request: "GET /containers/" + containerID + "/logs",
			reply: reply{status: 501, body: message("configured logging driver does not support reading")},
			send:  func(e *Engine) error { _, err := e.ContainerLogs(ctx, containerID, 10); return err },
			want:  &engine.ResponseError{Status: 501, Message: "configured logging driver does not support reading"},
		},
		{
			// F-2910.
			name: "memory_of_an_absent_container", request: "GET /containers/" + containerID + "/stats",
			reply: reply{status: 404, body: message("No such container: " + containerID)},
			send:  func(e *Engine) error { _, err := e.ContainerMemory(ctx, containerID); return err },
			want:  &engine.NotFoundError{Kind: engine.KindContainer, ID: containerID},
		},
		{
			// F-675.
			name: "log_of_a_container_that_is_being_removed", request: "GET /containers/" + containerID + "/logs",
			reply: reply{status: 409, body: message("can not get logs from container which is dead or marked for removal")},
			send:  func(e *Engine) error { _, err := e.ContainerLogs(ctx, containerID, 10); return err },
			want:  &engine.ConflictError{Reason: engine.ConflictOther, Message: "can not get logs from container which is dead or marked for removal"},
		},
		{
			// F-782.
			name: "upload_into_a_file", request: "PUT /containers/" + containerID + "/archive",
			reply: reply{status: 400, body: message("extraction point is not a directory")},
			send: func(e *Engine) error {
				return e.ContainerUpload(ctx, containerID, "/etc/passwd", strings.NewReader("archive"))
			},
			want: &engine.ResponseError{Status: 400, Message: "extraction point is not a directory"},
		},
		{
			// F-782: the path is no object of the engine.
			name: "upload_into_a_path_that_does_not_exist", request: "PUT /containers/" + containerID + "/archive",
			reply: reply{status: 404, body: message("Could not find the file /no/such in container " + containerID)},
			send: func(e *Engine) error {
				return e.ContainerUpload(ctx, containerID, "/no/such", strings.NewReader("archive"))
			},
			want: &engine.ResponseError{Status: 404, Message: "Could not find the file /no/such in container " + containerID},
		},
		{
			// F-659.
			name: "exec_in_a_container_that_does_not_run", request: "POST /containers/" + containerID + "/exec",
			reply: reply{status: 409, body: message("container " + containerID + " is not running")},
			send: func(e *Engine) error {
				_, err := e.ExecCreate(ctx, containerID, engine.ExecSpec{Command: []string{"true"}})
				return err
			},
			want: &engine.ConflictError{Reason: engine.ConflictNotRunning, Message: "container " + containerID + " is not running"},
		},
		{
			// F-659.
			name: "exec_in_a_container_that_restarts", request: "POST /containers/" + containerID + "/exec",
			reply: reply{status: 409, body: message("Container " + containerID + " is restarting, wait until the container is running")},
			send: func(e *Engine) error {
				_, err := e.ExecCreate(ctx, containerID, engine.ExecSpec{Command: []string{"true"}})
				return err
			},
			want: &engine.ConflictError{Reason: engine.ConflictNotRunning, Message: "Container " + containerID + " is restarting, wait until the container is running"},
		},
		{
			// F-664: the answer of a request that takes over its
			// connection has its status as every other answer.
			name: "start_of_an_exec_that_does_not_exist", request: exec,
			reply: reply{status: 404, body: message("No such exec instance: " + containerID)},
			send:  func(e *Engine) error { return e.ExecStart(ctx, containerID, engine.Streams{}) },
			want:  &engine.NotFoundError{Kind: engine.KindExec, ID: containerID},
		},
		{
			// F-664: the container of the exec is gone.
			name: "start_of_an_exec_whose_container_is_gone", request: exec,
			reply: reply{status: 404, body: message("No such container: " + containerID)},
			send:  func(e *Engine) error { return e.ExecStart(ctx, containerID, engine.Streams{}) },
			want:  &engine.NotFoundError{Kind: engine.KindContainer, ID: containerID},
		},
		{
			// F-664.
			name: "start_of_an_exec_in_a_container_that_does_not_run", request: exec,
			reply: reply{status: 409, body: message("container " + otherID + " is not running")},
			send:  func(e *Engine) error { return e.ExecStart(ctx, containerID, engine.Streams{}) },
			want:  &engine.ConflictError{Reason: engine.ConflictNotRunning, Message: "container " + otherID + " is not running"},
		},
		{
			// F-677.
			name: "network_with_a_name_in_use", request: "POST /networks/create",
			reply: reply{status: 409, body: message("network with name shop already exists")},
			send:  func(e *Engine) error { _, err := e.NetworkCreate(ctx, engine.NetworkSpec{Name: "shop"}); return err },
			want:  &engine.ConflictError{Reason: engine.ConflictNameInUse, Message: "network with name shop already exists"},
		},
		{
			// F-747.
			name: "connection_to_a_network_that_does_not_exist", request: "POST /networks/" + otherID + "/connect",
			reply: reply{status: 404, body: message("network " + otherID + " not found")},
			send:  func(e *Engine) error { return e.NetworkConnect(ctx, otherID, containerID) },
			want:  &engine.NotFoundError{Kind: engine.KindNetwork, ID: otherID},
		},
		{
			// F-746.
			name: "connection_of_a_container_that_does_not_exist", request: "POST /networks/" + otherID + "/connect",
			reply: reply{status: 404, body: message("No such container: " + containerID)},
			send:  func(e *Engine) error { return e.NetworkConnect(ctx, otherID, containerID) },
			want:  &engine.NotFoundError{Kind: engine.KindContainer, ID: containerID},
		},
		{
			// F-679.
			name: "connection_of_a_container_that_is_attached", request: "POST /networks/" + otherID + "/connect",
			reply: reply{status: 403, body: message("endpoint with name web already exists in network shop")},
			send:  func(e *Engine) error { return e.NetworkConnect(ctx, otherID, containerID) },
			want:  &engine.ResponseError{Status: 403, Message: "endpoint with name web already exists in network shop"},
		},
		{
			// F-680.
			name: "disconnection_of_a_container_that_is_not_attached", request: "POST /networks/" + otherID + "/disconnect",
			reply: reply{status: 500, body: message("container " + containerID + " is not connected to network shop")},
			send:  func(e *Engine) error { return e.NetworkDisconnect(ctx, otherID, containerID) },
			want:  &engine.ResponseError{Status: 500, Message: "container " + containerID + " is not connected to network shop"},
		},
		{
			// F-678.
			name: "removal_of_a_network_with_endpoints", request: "DELETE /networks/" + otherID,
			reply: reply{status: 403, body: message(`error while removing network: network shop has active endpoints (name:"web" id:"cae306e896c9")`)},
			send:  func(e *Engine) error { return e.NetworkRemove(ctx, otherID) },
			want:  &engine.ResponseError{Status: 403, Message: `error while removing network: network shop has active endpoints (name:"web" id:"cae306e896c9")`},
		},
		{
			// F-784.
			name: "inspect_of_a_volume_that_does_not_exist", request: "GET /volumes/shop-data",
			reply: reply{status: 404, body: message("get shop-data: no such volume")},
			send:  func(e *Engine) error { _, err := e.VolumeInspect(ctx, "shop-data"); return err },
			want:  &engine.NotFoundError{Kind: engine.KindVolume, ID: "shop-data"},
		},
		{
			// F-539, F-784.
			name: "removal_of_a_volume_in_use", request: "DELETE /volumes/shop-data",
			reply: reply{status: 409, body: message("remove shop-data: volume is in use - [" + containerID + "]")},
			send:  func(e *Engine) error { return e.VolumeRemove(ctx, "shop-data") },
			want:  &engine.ConflictError{Reason: engine.ConflictInUse, Message: "remove shop-data: volume is in use - [" + containerID + "]"},
		},
		{
			// F-785: the engine adds the tag that it assumes.
			name: "inspect_of_an_image_that_the_server_does_not_hold", request: "GET /images/shop/json",
			reply: reply{status: 404, body: message("No such image: shop:latest")},
			send:  func(e *Engine) error { _, err := e.ImageInspect(ctx, "shop"); return err },
			want:  &engine.NoSuchImageError{Reference: "shop"},
		},
		{
			// F-542.
			name: "removal_of_an_image_in_use", request: "DELETE /images/shop:1",
			reply: reply{status: 409, body: message("conflict: unable to delete shop:1 (must be forced) - container 7fcca0f744d9 is using its referenced image 32c128fc8791")},
			send:  func(e *Engine) error { return e.ImageRemove(ctx, "shop:1") },
			want:  &engine.ConflictError{Reason: engine.ConflictInUse, Message: "conflict: unable to delete shop:1 (must be forced) - container 7fcca0f744d9 is using its referenced image 32c128fc8791"},
		},
		{
			// An image store that is not the containerd image store
			// answers the removal of an image in use with another text:
			// no fact covers it, so the conflict has no reason.
			name: "conflict_with_a_message_that_no_fact_states", request: "DELETE /images/shop:1",
			reply: reply{status: 409, body: message("conflict: unable to remove repository reference")},
			send:  func(e *Engine) error { return e.ImageRemove(ctx, "shop:1") },
			want:  &engine.ConflictError{Reason: engine.ConflictOther, Message: "conflict: unable to remove repository reference"},
		},
		{
			// F-952.
			name: "pull_from_a_registry_that_refuses_the_connection", request: "POST /images/create",
			reply: reply{status: 500, body: message(`failed to resolve reference "` + pinnedImage + `": failed to do request: Head "https://` + registryAddress + `/v2/shop/web/manifests/` + imageDigest + `": dial tcp 192.0.2.1:443: connect: connection refused`)},
			send:  func(e *Engine) error { return e.ImagePull(ctx, pinnedImage, engine.RegistryAuth{}) },
			want:  &engine.ResponseError{Status: 500, Message: `failed to resolve reference "` + pinnedImage + `": failed to do request: Head "https://` + registryAddress + `/v2/shop/web/manifests/` + imageDigest + `": dial tcp 192.0.2.1:443: connect: connection refused`},
		},
		{
			// F-952: a digest that the registry does not hold is answered
			// before the pull begins, and it is no image that the server
			// lacks.
			name: "pull_by_a_digest_that_the_registry_does_not_hold", request: "POST /images/create",
			reply: reply{status: 404, body: message(`failed to resolve reference "` + pinnedImage + `": ` + pinnedImage + `: not found`)},
			send:  func(e *Engine) error { return e.ImagePull(ctx, pinnedImage, engine.RegistryAuth{}) },
			want:  &engine.ResponseError{Status: 404, Message: `failed to resolve reference "` + pinnedImage + `": ` + pinnedImage + `: not found`},
		},
		{
			// F-953: one answer for a tag, a digest and a repository that
			// the registry does not hold.
			name: "resolution_of_a_tag_that_the_registry_does_not_hold", request: "GET /distribution/" + taggedImage + "/json",
			reply: reply{status: 404, body: message("manifest unknown: manifest unknown")},
			send:  func(e *Engine) error { _, err := e.ImageResolve(ctx, taggedImage, engine.RegistryAuth{}); return err },
			want:  &engine.ResponseError{Status: 404, Message: "manifest unknown: manifest unknown"},
		},
		{
			// F-953.
			name: "resolution_in_a_registry_that_refuses_the_connection", request: "GET /distribution/" + taggedImage + "/json",
			reply: reply{status: 500, body: message(`Get "https://` + registryAddress + `/v2/": dial tcp 192.0.2.1:443: connect: connection refused`)},
			send:  func(e *Engine) error { _, err := e.ImageResolve(ctx, taggedImage, engine.RegistryAuth{}); return err },
			want:  &engine.ResponseError{Status: 500, Message: `Get "https://` + registryAddress + `/v2/": dial tcp 192.0.2.1:443: connect: connection refused`},
		},
		{
			// F-957: a registry whose certificate the daemon cannot verify.
			name: "resolution_in_a_registry_that_the_daemon_does_not_trust", request: "GET /distribution/" + taggedImage + "/json",
			reply: reply{status: 500, body: message(`Get "https://` + registryAddress + `/v2/": tls: failed to verify certificate: x509: certificate signed by unknown authority`)},
			send:  func(e *Engine) error { _, err := e.ImageResolve(ctx, taggedImage, engine.RegistryAuth{}); return err },
			want:  &engine.ResponseError{Status: 500, Message: `Get "https://` + registryAddress + `/v2/": tls: failed to verify certificate: x509: certificate signed by unknown authority`},
		},
		{
			// F-604: the answer that the API documents for credentials that
			// the registry refuses and for an image that it does not hold.
			name: "resolution_that_the_registry_refuses", request: "GET /distribution/" + taggedImage + "/json",
			reply: reply{status: 401, body: message("unauthorized: authentication required")},
			send:  func(e *Engine) error { _, err := e.ImageResolve(ctx, taggedImage, credentials()); return err },
			want:  &engine.ResponseError{Status: 401, Message: "unauthorized: authentication required"},
		},
		{
			// A failure that the engine reports in the progress of a
			// pull, after the status 200.
			name: "pull_that_fails_in_its_progress", request: "POST /images/create",
			reply: reply{status: 200, body: `{"status":"Pulling from shop/web"}` + "\n" + `{"errorDetail":{"message":"manifest unknown"},"error":"manifest unknown"}` + "\n"},
			send: func(e *Engine) error {
				return e.ImagePull(ctx, "registry.example.com/shop/web@sha256:"+containerID, engine.RegistryAuth{})
			},
			want: &engine.ResponseError{Message: "manifest unknown"},
		},
		{
			name: "pull", request: "POST /images/create",
			reply: reply{status: 200, body: `{"status":"Pulling from shop/web"}` + "\n" + `{"status":"Digest: sha256:` + containerID + `"}` + "\n"},
			send: func(e *Engine) error {
				return e.ImagePull(ctx, "registry.example.com/shop/web@sha256:"+containerID, engine.RegistryAuth{})
			},
		},
		{
			// An error answer without a message.
			name: "answer_without_a_message", request: "GET /info",
			reply: reply{status: 503, kind: "text/plain"},
			send:  func(e *Engine) error { _, err := e.Info(ctx); return err },
			want:  &engine.ResponseError{Status: 503},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newStandin(t, map[string]reply{test.request: test.reply})
			e := s.engine()
			got := test.send(e)
			if !sameError(got, test.want) {
				t.Errorf("error: got %#v (%v), want %#v", got, got, test.want)
			}
			if sent := s.sent(); len(sent) != 1 || sent[0] != test.request {
				t.Errorf("requests: got %q, want the one request %q", sent, test.request)
			}
			if used := e.pool.used(); used != 0 {
				t.Errorf("streams of the engine after the request: got %d, want none", used)
			}
		})
	}
}

// sameError reports whether an error is the wanted error of package
// engine, with every field.
func sameError(got, want error) bool {
	if want == nil || got == nil {
		return got == nil && want == nil
	}
	var (
		notFound, gotNotFound *engine.NotFoundError
		noImage, gotNoImage   *engine.NoSuchImageError
		conflict, gotConflict *engine.ConflictError
		response, gotResponse *engine.ResponseError
	)
	switch {
	case errors.As(want, &notFound):
		return errors.As(got, &gotNotFound) && *gotNotFound == *notFound
	case errors.As(want, &noImage):
		return errors.As(got, &gotNoImage) && *gotNoImage == *noImage
	case errors.As(want, &conflict):
		return errors.As(got, &gotConflict) && *gotConflict == *conflict
	case errors.As(want, &response):
		return errors.As(got, &gotResponse) && *gotResponse == *response
	default:
		return false
	}
}

// The path status asks a second question after an answer 404 without a
// message, which stands for a container and for a path alike (F-744,
// F-783).
func TestContainerStatPath_Missing(t *testing.T) {
	ctx := context.Background()
	const head, inspect = "HEAD /containers/" + containerID + "/archive", "GET /containers/" + containerID + "/json"
	t.Run("container", func(t *testing.T) {
		s := newStandin(t, map[string]reply{
			head:    {status: 404},
			inspect: {status: 404, body: message("No such container: " + containerID)},
		})
		_, err := s.engine().ContainerStatPath(ctx, containerID, "/etc")
		if !sameError(err, &engine.NotFoundError{Kind: engine.KindContainer, ID: containerID}) {
			t.Errorf("ContainerStatPath: got %v, want a NotFoundError for the container", err)
		}
	})
	t.Run("path", func(t *testing.T) {
		s := newStandin(t, map[string]reply{
			head:    {status: 404},
			inspect: {status: 200, body: `{"Id":"` + containerID + `","State":{},"Config":{},"HostConfig":{}}`},
		})
		_, err := s.engine().ContainerStatPath(ctx, containerID, "/no/such")
		if !sameError(err, &engine.ResponseError{Status: 404}) {
			t.Errorf("ContainerStatPath: got %v, want a ResponseError with the status 404", err)
		}
		if sent := s.sent(); len(sent) != 2 {
			t.Errorf("requests: got %q, want the path status and one inspection", sent)
		}
	})
}

// The read of a file takes the description of the path from the header
// of the answer and the content from the one entry of the archive, at
// most the limit. A path that is no regular file gives no content, a
// path that does not exist a ResponseError with the status 404, and a
// container that does not exist a NotFoundError (F-1202).
func TestContainerReadFile(t *testing.T) {
	ctx := context.Background()
	const get = "GET /containers/" + containerID + "/archive"
	archive := func(t *testing.T, name string, flag byte, content string) string {
		t.Helper()
		var out bytes.Buffer
		w := tar.NewWriter(&out)
		if err := w.WriteHeader(&tar.Header{Name: name, Typeflag: flag, Mode: 0o644, Size: int64(len(content))}); err != nil {
			t.Fatalf("WriteHeader: got %v, want no error", err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatalf("Write: got %v, want no error", err)
		}
		if err := w.Close(); err != nil {
			t.Fatalf("Close: got %v, want no error", err)
		}
		return out.String()
	}
	stat := func(name string, mode fs.FileMode, size int) map[string]string {
		encoded := fmt.Sprintf(`{"name":%q,"size":%d,"mode":%d,"mtime":"2027-01-01T00:00:00Z","linkTarget":""}`, name, size, uint32(mode))
		return map[string]string{"X-Docker-Container-Path-Stat": base64.StdEncoding.EncodeToString([]byte(encoded))}
	}
	const passwd = "root:x:0:0:root:/root:/bin/sh\napp:x:1000:1000::/home/app:/bin/sh\n" //nolint:gosec // The file is a user database of a test, and holds no credential.
	t.Run("regular_file", func(t *testing.T) {
		s := newStandin(t, map[string]reply{get: {status: 200, kind: "application/x-tar", header: stat("passwd", 0o644, len(passwd)), body: archive(t, "passwd", tar.TypeReg, passwd)}})
		got, content, err := s.engine().ContainerReadFile(ctx, containerID, "/etc/passwd", 1024)
		if err != nil || string(content) != passwd || got.Name != "passwd" || got.Size != int64(len(passwd)) || !got.Mode.IsRegular() {
			t.Errorf("ContainerReadFile: got %+v, %q and %v, want the file and its description", got, content, err)
		}
		if received := s.last(get); received.query.Get("path") != "/etc/passwd" {
			t.Errorf("query: got %q, want the path", received.query)
		}
	})
	t.Run("limit", func(t *testing.T) {
		s := newStandin(t, map[string]reply{get: {status: 200, kind: "application/x-tar", header: stat("passwd", 0o644, len(passwd)), body: archive(t, "passwd", tar.TypeReg, passwd)}})
		got, content, err := s.engine().ContainerReadFile(ctx, containerID, "/etc/passwd", 10)
		if err != nil || string(content) != passwd[:10] || got.Size != int64(len(passwd)) {
			t.Errorf("ContainerReadFile: got %+v, %q and %v, want the first 10 bytes and the size of the whole file", got, content, err)
		}
	})
	t.Run("symbolic_link", func(t *testing.T) {
		s := newStandin(t, map[string]reply{get: {status: 200, kind: "application/x-tar", header: stat("passwd", fs.ModeSymlink|0o777, 0), body: archive(t, "passwd", tar.TypeSymlink, "")}})
		got, content, err := s.engine().ContainerReadFile(ctx, containerID, "/etc/passwd", 1024)
		if err != nil || content != nil || got.Mode&fs.ModeSymlink == 0 {
			t.Errorf("ContainerReadFile: got %+v, %q and %v, want the description of the link and no content", got, content, err)
		}
	})
	t.Run("path_that_does_not_exist", func(t *testing.T) {
		s := newStandin(t, map[string]reply{get: {status: 404, body: message("Could not find the file /etc/passwd in container " + containerID)}})
		_, _, err := s.engine().ContainerReadFile(ctx, containerID, "/etc/passwd", 1024)
		var response *engine.ResponseError
		if !errors.As(err, &response) || response.Status != 404 {
			t.Errorf("ContainerReadFile: got %v, want a ResponseError with the status 404", err)
		}
	})
	t.Run("container_that_does_not_exist", func(t *testing.T) {
		s := newStandin(t, map[string]reply{get: {status: 404, body: message("No such container: " + containerID)}})
		_, _, err := s.engine().ContainerReadFile(ctx, containerID, "/etc/passwd", 1024)
		if !sameError(err, &engine.NotFoundError{Kind: engine.KindContainer, ID: containerID}) {
			t.Errorf("ContainerReadFile: got %v, want a NotFoundError for the container", err)
		}
	})
}

// No object of an engine has an empty identifier: the request is not
// sent.
func TestRequests_EmptyIdentifier(t *testing.T) {
	ctx := context.Background()
	s := newStandin(t, nil)
	e := s.engine()
	tests := map[string]func() error{
		"ContainerInspect": func() error { _, err := e.ContainerInspect(ctx, ""); return err },
		"ContainerStart":   func() error { return e.ContainerStart(ctx, "") },
		"ContainerRemove":  func() error { return e.ContainerRemove(ctx, "", engine.RemoveOptions{}) },
		"ExecStart":        func() error { return e.ExecStart(ctx, "", engine.Streams{}) },
		"NetworkRemove":    func() error { return e.NetworkRemove(ctx, "") },
		"VolumeInspect":    func() error { _, err := e.VolumeInspect(ctx, ""); return err },
	}
	for name, send := range tests {
		var notFound *engine.NotFoundError
		if err := send(); !errors.As(err, &notFound) || notFound.ID != "" {
			t.Errorf("%s without an identifier: got %v, want a NotFoundError", name, err)
		}
	}
	_, err := e.ContainerCreate(ctx, engine.ContainerSpec{Name: "web"})
	var noImage *engine.NoSuchImageError
	if !errors.As(err, &noImage) {
		t.Errorf("ContainerCreate without an image: got %v, want a NoSuchImageError", err)
	}
	if opened, _, _ := s.streams(); opened != 0 {
		t.Errorf("streams: got %d opened, want none", opened)
	}
}

// The variables of the operator machine that a client of Docker, a proxy
// or an exporter of traces reads have no effect: the request goes through
// the dialler, with the negotiated API version and without a header of a
// trace.
//
// Spec: HST-032, SEC-020
func TestEngine_EnvironmentHasNoEffect(t *testing.T) {
	for name, value := range map[string]string{
		"DOCKER_HOST":                 "tcp://" + closedPort,
		"DOCKER_CONTEXT":              "elsewhere",
		"DOCKER_API_VERSION":          "1.40",
		"DOCKER_TLS_VERIFY":           "1",
		"DOCKER_CERT_PATH":            t.TempDir(),
		"DOCKER_CONFIG":               t.TempDir(),
		"HTTP_PROXY":                  "http://" + closedPort,
		"HTTPS_PROXY":                 "http://" + closedPort,
		"ALL_PROXY":                   "http://" + closedPort,
		"http_proxy":                  "http://" + closedPort,
		"NO_PROXY":                    "",
		"OTEL_TRACES_EXPORTER":        "otlp",
		"OTEL_METRICS_EXPORTER":       "otlp",
		"OTEL_EXPORTER_OTLP_ENDPOINT": "http://" + closedPort,
		"OTEL_EXPORTER_OTLP_PROTOCOL": "http/protobuf",
		"OTEL_PROPAGATORS":            "tracecontext,baggage",
	} {
		t.Setenv(name, value)
	}
	s := newStandin(t, map[string]reply{
		"GET /info": {status: 200, body: `{"ID":"269b41fe-88d2-4969-8f17-c8eba55eaaca","ServerVersion":"29.10.2","DriverStatus":[["driver-type","io.containerd.snapshotter.v1"]]}`},
	})
	e := s.engine()
	info, err := e.Info(context.Background())
	want := engine.Info{ID: "269b41fe-88d2-4969-8f17-c8eba55eaaca", Version: "29.10.2", ContainerdImageStore: true}
	if err != nil || !reflect.DeepEqual(info, want) {
		t.Fatalf("Info with the variables set: got %+v and %v, want %+v", info, err, want)
	}
	if got := e.APIVersion(); got != apiVersion {
		t.Errorf("API version: got %s, want the negotiated version %s", got, apiVersion)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.paths) != 3 || s.paths[0] != pingPath || s.paths[1] != "/v"+apiVersion+"/info" || s.paths[2] != "/v"+apiVersion+"/version" {
		t.Errorf("paths of the requests: got %q, want the negotiation and the two requests of Info with the negotiated version", s.paths)
	}
	for _, header := range s.headers {
		if got := header.Get("User-Agent"); got != userAgent {
			t.Errorf("User-Agent: got %q, want %q", got, userAgent)
		}
		for _, name := range []string{"Traceparent", "Tracestate", "Baggage", "Proxy-Authorization", "Authorization"} {
			if got := header.Get(name); got != "" {
				t.Errorf("header %s: got %q, want no such header", name, got)
			}
		}
	}
}

// The API version is negotiated once for an Engine. A negotiation without
// an answer is made again by the next request.
func TestEngine_Negotiation(t *testing.T) {
	ctx := context.Background()
	const list = "GET /containers/json"
	t.Run("once", func(t *testing.T) {
		s := newStandin(t, map[string]reply{list: {status: 200, body: "[]"}})
		e := s.engine()
		var group sync.WaitGroup
		for range 6 {
			group.Go(func() {
				if _, err := e.ContainerList(ctx, nil); err != nil {
					t.Errorf("ContainerList: got %v, want no error", err)
				}
			})
		}
		group.Wait()
		if got := s.count("HEAD " + pingPath); got != 1 {
			t.Errorf("negotiations: got %d, want 1", got)
		}
		if got := len(s.sent()); got != 6 {
			t.Errorf("requests: got %d, want 6", got)
		}
	})
	t.Run("lower_version_of_the_engine", func(t *testing.T) {
		s := newStandin(t, map[string]reply{
			"HEAD " + pingPath:           {status: 200, kind: "text/plain", header: map[string]string{"Api-Version": "1.56"}},
			"GET /v1.56/containers/json": {status: 200, body: "[]"},
		})
		e := s.engine()
		if _, err := e.ContainerList(ctx, nil); err != nil || e.APIVersion() != "1.56" {
			t.Errorf("ContainerList: got %v and the version %s, want no error and the version 1.56 of the engine", err, e.APIVersion())
		}
	})
	t.Run("again_after_no_answer", func(t *testing.T) {
		gate := make(chan struct{})
		s := newStandin(t, map[string]reply{
			"HEAD " + pingPath: {silent: true, hold: gate},
			"GET " + pingPath:  {silent: true, hold: gate},
			list:               {status: 200, body: "[]"},
		})
		e := s.engine()
		short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()
		_, err := e.ContainerList(short, nil)
		var noAnswer *engine.NoAnswerError
		if !errors.As(err, &noAnswer) || !errors.Is(err, context.DeadlineExceeded) || noAnswer.Request != "ContainerList" {
			t.Errorf("ContainerList without an answer to the negotiation: got %v, want a NoAnswerError of the request that wraps the passed deadline", err)
		}
		if got := len(s.sent()); got != 0 {
			t.Errorf("requests after a failed negotiation: got %d, want none", got)
		}
		close(gate)
		s.mu.Lock()
		delete(s.replies, "HEAD "+pingPath)
		s.mu.Unlock()
		if _, err := e.ContainerList(ctx, nil); err != nil {
			t.Errorf("ContainerList after the failed negotiation: got %v, want no error", err)
		}
	})
}

// A followed log reaches the two streams of the caller by the stream of
// each frame, as the engine sends it, and the request ends when the
// engine ends the answer (F-985). The request asks for both output
// streams from the beginning of the log and for no timestamps. An error
// answer is that of the request for the last lines (F-674), and an error
// of a stream of the caller ends the copy and is returned as it is.
//
// Spec: TSK-010
func TestEngine_ContainerFollow(t *testing.T) {
	const logs = "GET /containers/" + containerID + "/logs"
	ctx := context.Background()
	body := frame(frameStdout, "first\n") + frame(frameStderr, "to error\n") + frame(frameStdout, "sec") + frame(frameStdout, "ond\n")
	t.Run("copied", func(t *testing.T) {
		s := newStandin(t, map[string]reply{logs: {status: 200, kind: multiplexed, body: body}})
		e := s.engine()
		var stdout, stderr strings.Builder
		if err := e.ContainerFollow(ctx, containerID, engine.Streams{Stdout: &stdout, Stderr: &stderr}); err != nil {
			t.Fatalf("ContainerFollow: got %v, want no error", err)
		}
		if stdout.String() != "first\nsecond\n" || stderr.String() != "to error\n" {
			t.Errorf("copied log: got %q and %q, want the frames of each stream in their order", stdout.String(), stderr.String())
		}
		query := s.last(logs).query.Encode()
		for _, want := range []string{"follow=1", "stdout=1", "stderr=1"} {
			if !strings.Contains(query, want) {
				t.Errorf("query of the request: got %q, want %s in it", query, want)
			}
		}
		if strings.Contains(query, "timestamps=1") || (strings.Contains(query, "tail=") && !strings.Contains(query, "tail=all")) {
			t.Errorf("query of the request: got %q, want the whole log without timestamps", query)
		}
		if used := e.pool.used(); used != 0 {
			t.Errorf("streams of the engine after the request: got %d, want none", used)
		}
	})
	t.Run("streams_that_are_not_connected", func(t *testing.T) {
		s := newStandin(t, map[string]reply{logs: {status: 200, kind: multiplexed, body: body}})
		if err := s.engine().ContainerFollow(ctx, containerID, engine.Streams{}); err != nil {
			t.Errorf("ContainerFollow without streams: got %v, want no error", err)
		}
	})
	t.Run("driver_that_cannot_be_read", func(t *testing.T) {
		s := newStandin(t, map[string]reply{logs: {status: 501, body: message("configured logging driver does not support reading")}})
		err := s.engine().ContainerFollow(ctx, containerID, engine.Streams{})
		var answered *engine.ResponseError
		if !errors.As(err, &answered) || answered.Status != 501 {
			t.Errorf("ContainerFollow with a driver that cannot be read: got %v, want a ResponseError with the status 501", err)
		}
	})
	t.Run("stream_of_the_caller_that_fails", func(t *testing.T) {
		s := newStandin(t, map[string]reply{logs: {status: 200, kind: multiplexed, body: body}})
		failed := errors.New("the stream of the test takes nothing")
		err := s.engine().ContainerFollow(ctx, containerID, engine.Streams{Stdout: writerFunc(func([]byte) (int, error) { return 0, failed })})
		var noAnswer *engine.NoAnswerError
		if !errors.Is(err, failed) || errors.As(err, &noAnswer) {
			t.Errorf("ContainerFollow to a stream that fails: got %v, want the error of the stream and no missing answer", err)
		}
	})
	t.Run("cut_frame", func(t *testing.T) {
		s := newStandin(t, map[string]reply{logs: {status: 200, kind: multiplexed, body: body[:10]}})
		err := s.engine().ContainerFollow(ctx, containerID, engine.Streams{})
		var noAnswer *engine.NoAnswerError
		if !errors.As(err, &noAnswer) {
			t.Errorf("ContainerFollow of an answer that ends inside a frame: got %v, want a NoAnswerError", err)
		}
	})
	if err := (&Engine{}).ContainerFollow(ctx, "", engine.Streams{}); err == nil {
		t.Errorf("ContainerFollow without an identifier: got no error, want one")
	}
}

// A request ends when its context ends: the stream is closed, its place
// is given back, and the error wraps the cause.
//
// Spec: HST-038
func TestEngine_Deadline(t *testing.T) {
	const wait = "POST /containers/" + containerID + "/wait"
	const logs = "GET /containers/" + containerID + "/logs"
	tests := []struct {
		name  string
		reply map[string]reply
		send  func(ctx context.Context, e *Engine) error
	}{
		{"no_answer", map[string]reply{"GET /info": {silent: true}}, func(ctx context.Context, e *Engine) error {
			_, err := e.Info(ctx)
			return err
		}},
		{"wait_that_was_answered_and_does_not_end", map[string]reply{wait: {raw: "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nTransfer-Encoding: chunked\r\n\r\n", hold: make(chan struct{})}}, func(ctx context.Context, e *Engine) error {
			_, err := e.ContainerWait(ctx, containerID)
			return err
		}},
		{"log_that_does_not_end", map[string]reply{logs: {raw: "HTTP/1.1 200 OK\r\nContent-Type: " + multiplexed + "\r\nTransfer-Encoding: chunked\r\n\r\n", hold: make(chan struct{})}}, func(ctx context.Context, e *Engine) error {
			_, err := e.ContainerLogs(ctx, containerID, 10)
			return err
		}},
		{"followed_log_that_does_not_end", map[string]reply{logs: {raw: "HTTP/1.1 200 OK\r\nContent-Type: " + multiplexed + "\r\nTransfer-Encoding: chunked\r\n\r\n", hold: make(chan struct{})}}, func(ctx context.Context, e *Engine) error {
			return e.ContainerFollow(ctx, containerID, engine.Streams{})
		}},
		{"exec_whose_process_does_not_end", map[string]reply{"POST /exec/" + containerID + "/start": {raw: upgraded(frame(frameStdout, "first\n")), hold: make(chan struct{})}}, func(ctx context.Context, e *Engine) error {
			return e.ExecStart(ctx, containerID, engine.Streams{})
		}},
		{"upload_that_is_not_read", map[string]reply{"PUT /containers/" + containerID + "/archive": {silent: true}}, func(ctx context.Context, e *Engine) error {
			return e.ContainerUpload(ctx, containerID, "/etc", strings.NewReader("archive"))
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newStandin(t, test.reply)
			e := s.engine()
			if _, err := e.ContainerList(context.Background(), nil); err == nil {
				t.Fatalf("ContainerList: got no error, want the answer of the stand-in for a request without one")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			began := time.Now()
			err := test.send(ctx, e)
			var noAnswer *engine.NoAnswerError
			if !errors.As(err, &noAnswer) || !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("request with a deadline: got %v, want a NoAnswerError that wraps the passed deadline", err)
			}
			if took := time.Since(began); took > 5*time.Second {
				t.Errorf("request with a deadline of 100ms: got it back after %s, want it back when the deadline passed", took)
			}
			if used := e.pool.used(); used != 0 {
				t.Errorf("streams of the engine after the request: got %d, want none", used)
			}
			if _, open, _ := s.streams(); open != 0 {
				t.Errorf("streams of the stand-in after the request: got %d open, want none", open)
			}
		})
	}
	t.Run("cancelled", func(t *testing.T) {
		s := newStandin(t, map[string]reply{"GET /info": {silent: true}})
		e := s.engine()
		reason := errors.New("the work of the invocation ended")
		ctx, cancel := context.WithCancelCause(context.Background())
		time.AfterFunc(50*time.Millisecond, func() { cancel(reason) })
		_, err := e.Info(ctx)
		var noAnswer *engine.NoAnswerError
		if !errors.As(err, &noAnswer) || !errors.Is(err, reason) {
			t.Errorf("Info with a cancelled context: got %v, want a NoAnswerError that wraps the reason of the cancellation", err)
		}
	})
}

// lostStream is a stream whose connection is lost after the request was
// written.
type lostStream struct {
	written chan struct{}
	once    sync.Once
}

func (l *lostStream) Read([]byte) (int, error) {
	<-l.written
	return 0, &transport.ConnectionLostError{Server: "web1"}
}

func (l *lostStream) Write(p []byte) (int, error) {
	l.once.Do(func() { close(l.written) })
	return len(p), nil
}

func (*lostStream) CloseWrite() error { return nil }
func (*lostStream) Close() error      { return nil }

// A request whose connection is lost returns a NoAnswerError that wraps
// the error of the transport, and so does a request that finds no
// connection.
//
// Spec: HST-041
func TestEngine_LostConnection(t *testing.T) {
	ctx := context.Background()
	t.Run("during_a_request", func(t *testing.T) {
		e, err := New(func(context.Context) (Stream, error) { return &lostStream{written: make(chan struct{})}, nil })
		if err != nil {
			t.Fatalf("New: got %v, want an engine", err)
		}
		_, err = e.ContainerCreate(ctx, engine.ContainerSpec{Name: "web", Image: "shop:1"})
		var noAnswer *engine.NoAnswerError
		var lost *transport.ConnectionLostError
		if !errors.As(err, &noAnswer) || !errors.As(err, &lost) || lost.Server != "web1" {
			t.Errorf("ContainerCreate over a lost connection: got %v, want a NoAnswerError that wraps the *transport.ConnectionLostError", err)
		}
		if used := e.pool.used(); used != 0 {
			t.Errorf("streams of the engine after the request: got %d, want none", used)
		}
	})
	t.Run("before_a_request", func(t *testing.T) {
		e, err := New(func(context.Context) (Stream, error) { return nil, &transport.ConnectionLostError{Server: "web1"} })
		if err != nil {
			t.Fatalf("New: got %v, want an engine", err)
		}
		err = e.ContainerStart(ctx, containerID)
		var noAnswer *engine.NoAnswerError
		var lost *transport.ConnectionLostError
		if !errors.As(err, &noAnswer) || !errors.As(err, &lost) {
			t.Errorf("ContainerStart without a connection: got %v, want a NoAnswerError that wraps the *transport.ConnectionLostError", err)
		}
	})
	t.Run("relay_that_failed", func(t *testing.T) {
		cause := &RelayError{Server: "web1", Status: 127, Output: "env: 'docker': No such file or directory\n"}
		e, err := New(func(context.Context) (Stream, error) { return failedStream{cause}, nil })
		if err != nil {
			t.Fatalf("New: got %v, want an engine", err)
		}
		_, err = e.Info(ctx)
		var noAnswer *engine.NoAnswerError
		var relay *RelayError
		if !errors.As(err, &noAnswer) || !errors.As(err, &relay) || relay.Status != 127 {
			t.Errorf("Info over a relay that failed: got %v, want a NoAnswerError that wraps the *RelayError", err)
		}
	})
}

// failedStream is a stream whose every read fails with the cause.
type failedStream struct {
	cause error
}

func (f failedStream) Read([]byte) (int, error)  { return 0, f.cause }
func (failedStream) Write(p []byte) (int, error) { return len(p), nil }
func (failedStream) CloseWrite() error           { return nil }
func (failedStream) Close() error                { return nil }

// The pool of an Engine never holds more streams than a connection has
// sessions: of 12 requests at the same moment at most 8 are in progress,
// and all are answered. A request gives its place back when it ends.
//
// Spec: HST-039
func TestEngine_SessionsOfAConnection(t *testing.T) {
	ctx := context.Background()
	gate := make(chan struct{})
	const inspect = "GET /containers/" + containerID + "/json"
	s := newStandin(t, map[string]reply{
		"GET /info": {status: 200, body: "{}"},
		inspect:     {status: 404, body: message("No such container: " + containerID), after: gate},
	})
	e := s.engine()
	if _, err := e.Info(ctx); err != nil {
		t.Fatalf("Info: got %v, want no error", err)
	}
	if used := e.pool.used(); used != 0 {
		t.Fatalf("streams of the engine after a request: got %d, want none", used)
	}
	results := make(chan error, 12)
	for range 12 {
		go func() {
			_, err := e.ContainerInspect(ctx, containerID)
			results <- err
		}()
	}
	// Eight requests arrive; the other four wait for a place.
	deadline := time.Now().Add(10 * time.Second)
	for s.count(inspect) < transport.MaxSessions && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	if got := s.count(inspect); got != transport.MaxSessions {
		t.Errorf("requests in progress: got %d, want %d", got, transport.MaxSessions)
	}
	if used := e.pool.used(); used != transport.MaxSessions {
		t.Errorf("streams of the engine: got %d, want %d", used, transport.MaxSessions)
	}
	// The stand-in answers from now on: the eight requests end, and the
	// other four take their places.
	close(gate)
	for range 12 {
		var notFound *engine.NotFoundError
		if err := <-results; !errors.As(err, &notFound) {
			t.Errorf("ContainerInspect: got %v, want the answer of the stand-in", err)
		}
	}
	if got := s.count(inspect); got != 12 {
		t.Errorf("requests that arrived: got %d, want 12", got)
	}
	if _, _, most := s.streams(); most > transport.MaxSessions {
		t.Errorf("streams at the same time: got %d, want at most %d", most, transport.MaxSessions)
	}
	if used := e.pool.used(); used != 0 {
		t.Errorf("streams of the engine after the requests: got %d, want none", used)
	}
}

// The start of an exec takes over its connection: its stream is held
// until the output of the process has ended, the input reaches the
// engine, and the two output streams are told apart.
func TestExecStart_Streams(t *testing.T) {
	ctx := context.Background()
	done := make(chan struct{})
	const start = "POST /exec/" + containerID + "/start"
	s := newStandin(t, map[string]reply{
		start: {raw: upgraded(frame(frameStdout, "to output\n") + frame(frameStderr, "to error\n") + frame(frameStdout, "more\n")), hold: done},
	})
	e := s.engine()
	var stdout, stderr bytes.Buffer
	result := make(chan error, 1)
	go func() {
		result <- e.ExecStart(ctx, containerID, engine.Streams{Stdin: strings.NewReader("input\n"), Stdout: &stdout, Stderr: &stderr})
	}()
	deadline := time.Now().Add(10 * time.Second)
	for s.count(start) < 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	select {
	case err := <-result:
		t.Fatalf("ExecStart while the process runs: got it back with %v, want it to copy the streams", err)
	default:
	}
	if used := e.pool.used(); used != 1 {
		t.Errorf("streams of the engine while the process runs: got %d, want the one stream of the exec", used)
	}
	close(done)
	if err := <-result; err != nil {
		t.Errorf("ExecStart: got %v, want no error", err)
	}
	if stdout.String() != "to output\nmore\n" || stderr.String() != "to error\n" {
		t.Errorf("output: got %q and %q, want the frames of each stream", stdout.String(), stderr.String())
	}
	// The stand-in records the input of a connection when the connection
	// has closed, in the order in which the connections close: the input
	// of the exec is the one that holds its request, whenever it comes.
	var inputs []string
	for wait := time.Now().Add(10 * time.Second); time.Now().Before(wait); time.Sleep(5 * time.Millisecond) {
		s.mu.Lock()
		inputs = slices.Clone(s.inputs)
		s.mu.Unlock()
		if slices.ContainsFunc(inputs, func(in string) bool { return strings.Contains(in, `"Detach"`) }) {
			break
		}
	}
	execInput := slices.IndexFunc(inputs, func(in string) bool { return strings.Contains(in, `"Detach"`) })
	if execInput < 0 || !strings.HasSuffix(inputs[execInput], "input\n") {
		t.Errorf("input that reached the stand-in: got %q, want the input of the process at the end of the input of the exec", inputs)
	}
	if used := e.pool.used(); used != 0 {
		t.Errorf("streams of the engine after the exec: got %d, want none", used)
	}
}

// waitingInput is a standard input of which nothing arrives until it is
// closed, as that of a person who types nothing.
type waitingInput struct {
	closed chan struct{}
	once   sync.Once
}

func (i *waitingInput) Read([]byte) (int, error) {
	<-i.closed
	return 0, io.EOF
}

func (i *waitingInput) Close() error {
	i.once.Do(func() { close(i.closed) })
	return nil
}

// A process that ends while its standard input is open ends the request:
// an input that can be closed is closed, and no further byte is waited
// for.
//
// Spec: TSK-023
func TestExecStart_InputThatStaysOpen(t *testing.T) {
	const start = "POST /exec/" + containerID + "/start"
	s := newStandin(t, map[string]reply{start: {raw: upgraded(frame(frameStdout, "ended\n"))}})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	input := &waitingInput{closed: make(chan struct{})}
	var stdout bytes.Buffer
	if err := s.engine().ExecStart(ctx, containerID, engine.Streams{Stdin: input, Stdout: &stdout}); err != nil || ctx.Err() != nil {
		t.Errorf("ExecStart: got %v, want no error before the limit of the test", err)
	}
	if stdout.String() != "ended\n" {
		t.Errorf("output: got %q, want that of the process", stdout.String())
	}
	select {
	case <-input.closed:
	default:
		t.Error("input: got it left open, want it closed")
	}
}

// An answer that takes over the connection and is no stream of frames is
// refused, and so is a stream that breaks the frames.
func TestExecStart_BadStreams(t *testing.T) {
	ctx := context.Background()
	const start = "POST /exec/" + containerID + "/start"
	tests := map[string]string{
		"raw_stream":        "HTTP/1.1 101 UPGRADED\r\nContent-Type: application/vnd.docker.raw-stream\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\noutput of a terminal",
		"oversized_frame":   upgraded(string([]byte{frameStdout, 0, 0, 0, 0xff, 0xff, 0xff, 0xff}) + "x"),
		"cut_frame":         upgraded(frame(frameStdout, "whole\n")[:10]),
		"unknown_stream":    upgraded(frame(9, "content")),
		"message_of_engine": upgraded(frame(frameError, "error from the daemon in the stream")),
	}
	for name, raw := range tests {
		t.Run(name, func(t *testing.T) {
			s := newStandin(t, map[string]reply{start: {raw: raw}})
			e := s.engine()
			err := e.ExecStart(ctx, containerID, engine.Streams{Stdout: io.Discard})
			var noAnswer *engine.NoAnswerError
			if !errors.As(err, &noAnswer) {
				t.Errorf("ExecStart: got %v, want a NoAnswerError", err)
			}
			if used := e.pool.used(); used != 0 {
				t.Errorf("streams of the engine after the exec: got %d, want none", used)
			}
		})
	}
}

// The exit status of an exec is nil until its process has ended (F-662).
// The library returns a number: the process identifier and a status other
// than zero tell the cases apart (F-786).
func TestExecInspect_ExitStatus(t *testing.T) {
	ctx := context.Background()
	status := func(code int) *int { return &code }
	tests := []struct {
		name string
		body string
		want engine.Exec
	}{
		{"not_started", `{"ID":"x","Running":false,"ExitCode":null,"Pid":0}`, engine.Exec{ID: "x"}},
		{"running", `{"ID":"x","Running":true,"ExitCode":null,"Pid":4711}`, engine.Exec{ID: "x", Running: true, Started: true}},
		{"ended_with_zero", `{"ID":"x","Running":false,"ExitCode":0,"Pid":4711}`, engine.Exec{ID: "x", Started: true, ExitCode: status(0)}},
		{"ended_with_three", `{"ID":"x","Running":false,"ExitCode":3,"Pid":4711}`, engine.Exec{ID: "x", Started: true, ExitCode: status(3)}},
		{"could_not_be_started", `{"ID":"x","Running":false,"ExitCode":127,"Pid":0}`, engine.Exec{ID: "x", ExitCode: status(127)}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newStandin(t, map[string]reply{"GET /exec/x/json": {status: http.StatusOK, body: test.body}})
			got, err := s.engine().ExecInspect(ctx, "x")
			same := got.ID == test.want.ID && got.Running == test.want.Running && got.Started == test.want.Started && (got.ExitCode == nil) == (test.want.ExitCode == nil) &&
				(got.ExitCode == nil || *got.ExitCode == *test.want.ExitCode)
			if err != nil || !same {
				t.Errorf("ExecInspect: got %+v and %v, want %+v", got, err, test.want)
			}
		})
	}
}

// An Engine that was closed sends nothing, and Close ends a request in
// progress.
func TestEngine_Close(t *testing.T) {
	ctx := context.Background()
	s := newStandin(t, map[string]reply{"GET /info": {status: 200, body: "{}"}, "POST /containers/" + containerID + "/wait": {silent: true}})
	e, err := New(s.dial)
	if err != nil {
		t.Fatalf("New: got %v, want an engine", err)
	}
	if _, err := e.Info(ctx); err != nil {
		t.Fatalf("Info: got %v, want no error", err)
	}
	result := make(chan error, 1)
	go func() {
		_, err := e.ContainerWait(ctx, containerID)
		result <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for e.pool.used() < 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if err := e.Close(); err != nil {
		t.Errorf("Close: got %v, want no error", err)
	}
	var noAnswer *engine.NoAnswerError
	if err := <-result; !errors.As(err, &noAnswer) {
		t.Errorf("ContainerWait when the engine is closed: got %v, want a NoAnswerError", err)
	}
	if _, err := e.Info(ctx); !errors.As(err, &noAnswer) || !errors.Is(err, ErrClosed) {
		t.Errorf("Info after Close: got %v, want a NoAnswerError that wraps %v", err, ErrClosed)
	}
	if err := e.Close(); err != nil {
		t.Errorf("Close a second time: got %v, want no error", err)
	}
}

// The relay command is the constant text of HST-032, and the transport
// accepts it as the command of a session.
//
// Spec: HST-032
func TestRelay_IsTheCommandOfTheSpecification(t *testing.T) {
	specification, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "spec", "02-servers-and-ssh.md"))
	if err != nil {
		t.Fatalf("read the specification: got %v, want its text", err)
	}
	if !strings.Contains(string(specification), "\n"+relay+"\n") {
		t.Errorf("relay command: got %q, want the command that HST-032 states, on a line of its own", relay)
	}
	command, err := transport.NewCommand(relay)
	if err != nil || command.String() != relay {
		t.Errorf("NewCommand: got %q and %v, want the relay command", command.String(), err)
	}
	for _, variable := range []string{"DOCKER_HOST", "DOCKER_CONTEXT", "DOCKER_TLS", "DOCKER_TLS_VERIFY", "DOCKER_CERT_PATH", "DOCKER_CONFIG", "DOCKER_API_VERSION"} {
		if !strings.Contains(relay, " -u "+variable+" ") {
			t.Errorf("relay command: got %q, want it to remove the variable %s", relay, variable)
		}
	}
}

// Over refuses a missing connection when a stream is opened.
func TestOver_NoConnection(t *testing.T) {
	if _, err := Over(nil)(context.Background()); err == nil {
		t.Errorf("Over(nil): got a stream, want an error")
	}
	if _, err := New(nil); err == nil {
		t.Errorf("New(nil): got an engine, want an error")
	}
}

// An inspection states when a container was started and when its process
// last ended. A container that was never started, or whose process never
// ended, has the zero time of the engine, which is the zero time here
// (F-121).
//
// Spec: TSK-017
func TestContainerInspect_Times(t *testing.T) {
	ctx := context.Background()
	const inspect = "GET /containers/" + containerID + "/json"
	const never = "0001-01-01T00:00:00Z"
	started := time.Date(2026, 12, 29, 10, 15, 2, 123456789, time.UTC)
	finished := started.Add(90 * time.Minute)
	tests := []struct {
		name         string
		state        string
		wantStarted  time.Time
		wantFinished time.Time
	}{
		{name: "created", state: `{"Status":"created","StartedAt":"` + never + `","FinishedAt":"` + never + `"}`},
		{name: "running", state: `{"Status":"running","StartedAt":"` + started.Format(time.RFC3339Nano) + `","FinishedAt":"` + never + `"}`, wantStarted: started},
		{
			name:        "exited",
			state:       `{"Status":"exited","ExitCode":0,"StartedAt":"` + started.Format(time.RFC3339Nano) + `","FinishedAt":"` + finished.Format(time.RFC3339Nano) + `"}`,
			wantStarted: started, wantFinished: finished,
		},
		{name: "no_times", state: `{"Status":"created"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newStandin(t, map[string]reply{
				inspect: {status: 200, body: `{"Id":"` + containerID + `","State":` + tt.state + `,"Config":{},"HostConfig":{}}`},
			})
			got, err := s.engine().ContainerInspect(ctx, containerID)
			if err != nil {
				t.Fatalf("ContainerInspect: got error %v, want none", err)
			}
			if !got.StartedAt.Equal(tt.wantStarted) || !got.FinishedAt.Equal(tt.wantFinished) {
				t.Errorf("start time and finish time: got %v and %v, want %v and %v", got.StartedAt, got.FinishedAt, tt.wantStarted, tt.wantFinished)
			}
		})
	}
}

// The memory of a container is its usage without the inactive file cache,
// which the two versions of the control groups name differently. A cache that
// is not smaller than the usage is not taken off, and an answer without a
// breakdown counts as a whole (F-2910).
//
// Spec: SVC-037
func TestContainerMemory_Answer(t *testing.T) {
	tests := []struct {
		name string
		body string
		want int64
	}{
		{"control_groups_version_1", `{"memory_stats":{"usage":104857600,"stats":{"cache":41943040,"inactive_file":1048576,"total_inactive_file":31457280}}}`, 73400320},
		{"control_groups_version_2", `{"memory_stats":{"usage":104857600,"stats":{"anon":62914560,"file":41943040,"inactive_file":31457280}}}`, 73400320},
		{"cache_larger_than_the_usage", `{"memory_stats":{"usage":1048576,"stats":{"inactive_file":2097152}}}`, 1048576},
		{"no_breakdown", `{"memory_stats":{"usage":104857600}}`, 104857600},
		{"container_that_does_not_run", `{"memory_stats":{}}`, 0},
	}
	const request = "GET /containers/" + containerID + "/stats"
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newStandin(t, map[string]reply{request: {status: http.StatusOK, body: tt.body}})
			if got, err := s.engine().ContainerMemory(t.Context(), containerID); err != nil || got != tt.want {
				t.Errorf("ContainerMemory: got %d and error %v, want %d and none", got, err, tt.want)
			}
		})
	}
	t.Run("no_json", func(t *testing.T) {
		s := newStandin(t, map[string]reply{request: {status: http.StatusOK, body: "the engine is busy"}})
		got, err := s.engine().ContainerMemory(t.Context(), containerID)
		var unanswered *engine.NoAnswerError
		if got != 0 || !errors.As(err, &unanswered) || unanswered.Request != "ContainerMemory" {
			t.Errorf("ContainerMemory: got %d and error %v, want 0 and a *engine.NoAnswerError of the request", got, err)
		}
	})
}
