package operation

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/removal"
)

// removeRequest returns the request of a removal in the project scope on
// every server of the world, with the option --yes, for the run with a
// number.
func (w *world) removeRequest(run int, reach Reach, events Reporter) RemoveRequest {
	w.tb.Helper()
	return RemoveRequest{
		Operation:   operationOf(run),
		Effective:   w.effective,
		Inventory:   w.inventory,
		Servers:     w.inventory.Servers,
		Yes:         true,
		Operator:    operator,
		ToolVersion: toolVersion,
		Reach:       reach,
		Events:      events,
		Clock:       w.clock,
	}
}

// removeOnce runs one removal against the servers themselves and returns
// its result with what it reported. change changes the request before
// the run, or is nil.
func (w *world) removeOnce(run int, change func(*RemoveRequest)) (RemoveResult, *recorder) {
	w.tb.Helper()
	events := &recorder{}
	request := w.removeRequest(run, w.direct(), events)
	if change != nil {
		change(&request)
	}
	result := Remove(w.tb.Context(), request)
	w.consistentRemoval(result)
	w.locksFree(w.tb.Context())
	return result, events
}

// removeThrough runs one removal with an interruption, through an
// injector and with the monitor of the invariants on every server.
func (w *world) removeThrough(ctx context.Context, run int, interruption fault.Interruption, change func(*RemoveRequest, fleet)) (RemoveResult, attempt) {
	w.tb.Helper()
	var result RemoveResult
	a := w.injected(ctx, interruption, fault.Options{}, func(ctx context.Context, reach fleet, events *recorder, held *locks) {
		request := w.removeRequest(run, reach, events)
		request.take = held.take
		if change != nil {
			change(&request, reach)
		}
		result = Remove(ctx, request)
	})
	a.result = result.Result
	w.consistentRemoval(result)
	return result, a
}

// consistentRemoval fails the test unless the result of a removal agrees
// with itself, as consistent states it, and every object of its plan is
// either deleted or remaining.
func (w *world) consistentRemoval(result RemoveResult) {
	w.tb.Helper()
	w.consistent(result.Result)
	if result.Removal == nil || result.DryRun {
		return
	}
	for _, server := range result.Removal.Servers {
		if got, want := len(result.Done[server.Name])+len(result.Remaining[server.Name]), len(server.Removed); got != want {
			w.tb.Errorf("objects of %s: got %d deleted or remaining, want the %d of the plan", server.Name, got, want)
		}
	}
}

// holds describes what a server holds of the project shop in one line:
// the containers as serving states them, the networks, the images of the
// two versions and the files of the state of the project and
// environment, each kind in ascending order.
func (w *world) holds(name string) string {
	w.tb.Helper()
	ctx := w.tb.Context()
	server := w.servers[name]
	var parts []string
	if serving := w.serving(name); serving != "" {
		parts = append(parts, strings.Fields(serving)...)
	}
	networks, err := server.NetworkList(ctx, map[string]string{deploy.LabelProject: "shop"})
	if err != nil {
		w.tb.Fatalf("NetworkList: got %v, want no error", err)
	}
	for _, network := range networks {
		parts = append(parts, "network:"+network.Name)
	}
	for word, reference := range map[string]string{"one": imageOne, "two": imageTwo} {
		_, err := server.ImageInspect(ctx, reference)
		var missing *engine.NoSuchImageError
		switch {
		case err == nil:
			parts = append(parts, "image:"+word)
		case !errors.As(err, &missing):
			w.tb.Fatalf("ImageInspect: got %v, want the image or its absence", err)
		}
	}
	for _, directory := range []string{w.namespace.ServicesDir(), w.namespace.StatefulDir(), w.namespace.HooksDir(), w.namespace.LogsDir(), w.namespace.ReleasesDir()} {
		names, err := server.Files().ReadDir(ctx, directory)
		if err != nil {
			continue
		}
		for _, file := range names {
			parts = append(parts, "file:"+directory[strings.LastIndexByte(directory, '/')+1:]+"/"+file)
		}
	}
	slices.Sort(parts)
	return strings.Join(parts, " ")
}

// objects describes the objects of a list in one line: the kind of each
// with what it is.
func objects(list []removal.Object) string {
	var parts []string
	for _, object := range list {
		part := string(object.Kind)
		if object.Service != "" {
			part += ":" + object.Service
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, " ")
}

// warned reports whether a warning with the code was reported for a
// server.
func (r *recorder) warned(code output.WarningCode, server string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range r.events {
		if warning, is := e.(output.Warned); is && warning.Code == code && warning.Server == server {
			return true
		}
	}
	return false
}
