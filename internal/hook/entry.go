package hook

import (
	"fmt"
	"strconv"
	"time"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/duration"
)

// Point is the name of a hook point (docs/spec/00-overview.md, section
// 5).
type Point string

// The hook points, in the order in which they can occur.
const (
	PreBuild   Point = "pre-build"
	PostBuild  Point = "post-build"
	PreDeploy  Point = "pre-deploy"
	PreSwitch  Point = "pre-switch"
	PreBatch   Point = "pre-batch"
	PostBatch  Point = "post-batch"
	PostDeploy Point = "post-deploy"
	OnFailure  Point = "on-failure"
	Finally    Point = "finally"
)

// PreUpdate stands in the place of a hook point for the entries of the
// key pre_update of a stateful service. It is no hook point: no key of
// hooks has this name. The variables of HKS-007 name it in STARSHIFT_HOOK.
const PreUpdate Point = "pre_update"

// Points returns the nine hook points in the order in which they can
// occur.
func Points() []Point {
	return []Point{PreBuild, PostBuild, PreDeploy, PreSwitch, PreBatch, PostBatch, PostDeploy, OnFailure, Finally}
}

// The values of the key in of an entry: where the entry runs.
const (
	// InLocal: the entry runs on the operator machine (HKS-005).
	InLocal = "local"
	// InRelease: the entry runs in a container of the new release
	// (HKS-010).
	InRelease = "release"
)

// Entry is one declared hook entry with the value of each of its keys:
// what the configuration writes, or the default of the key at its hook
// point (HKS-002).
type Entry struct {
	// ID identifies the entry in output and in records: its name or,
	// for an entry without one, "<hook point>[<n>]" with its place in the
	// list counted from 1, such as "post-build[2]".
	ID string
	// Name is the key name, and empty for an entry without one.
	Name string
	// Run is the command string, exactly as the configuration writes it.
	Run string
	// In is InLocal or InRelease.
	In string
	// Service is the application service that supplies the container of
	// an entry with InRelease, and empty for every other entry.
	Service string
	// Timeout limits the entry (HKS-009).
	Timeout time.Duration
	// Secrets names the secrets that the entry receives (HKS-008).
	Secrets []string
	// PassEnvironment holds the selections of the variables that an
	// entry with InLocal receives in addition (HKS-006).
	PassEnvironment []string
	// Required states that the entry cannot be skipped (HKS-020).
	Required bool
}

// The keys of the hook entries.
const (
	keyHooks           = "hooks"
	keyRun             = "run"
	keyName            = "name"
	keyIn              = "in"
	keyService         = "service"
	keyTimeout         = "timeout"
	keySecrets         = "secrets"
	keyPassEnvironment = "pass_environment"
	keyRequired        = "required"
)

// The words of a boolean in an effective configuration.
const (
	wordTrue  = "true"
	wordFalse = "false"
)

// defaultTimeout returns the timeout of an entry that states none
// (HKS-002): 60s at the hook points on-failure and finally, and 10m
// everywhere else. The effective configuration holds this default for an
// entry that is written as a map. An entry that is written as a string
// holds no keys, and the configuration gives no default of a key of a
// list item, so the short form takes its defaults from here.
func defaultTimeout(point Point) time.Duration {
	if point == OnFailure || point == Finally {
		return time.Minute
	}
	return 10 * time.Minute
}

// Entries returns the declared entries of every hook point of an
// effective configuration, in the order of their lists. The result has
// the nine hook points, each with its entries or with none. The
// configuration is the one that config.Resolve returned for the selected
// environment, so a list of the environment has replaced the list of the
// project as a whole (HKS-001).
//
// An entry that is written as a string is equal to a map that has only
// the key run (HKS-002). The text of run is taken as it is written: it is
// not changed, not checked and not looked for as a file.
//
// It reads the configuration only: nothing runs. An error means that the
// document is not one that the validation accepted.
func Entries(effective *config.Effective) (map[Point][]Entry, error) {
	declared := map[Point][]Entry{}
	for _, point := range Points() {
		declared[point] = nil
	}
	if effective == nil || effective.Document == nil {
		return declared, nil
	}
	hooks, found := effective.Document.Entry(keyHooks)
	if !found {
		return declared, nil
	}
	if hooks.Value == nil || hooks.Value.Kind != config.KindMap {
		return nil, fmt.Errorf("the key %s of the effective configuration is no map", keyHooks)
	}
	for _, list := range hooks.Value.Entries {
		point := Point(list.Key)
		if _, known := declared[point]; !known {
			return nil, fmt.Errorf("the key %s.%s of the effective configuration names no hook point", keyHooks, list.Key)
		}
		if list.Value == nil || list.Value.Kind != config.KindList {
			return nil, fmt.Errorf("the key %s.%s of the effective configuration is no list", keyHooks, list.Key)
		}
		for i, item := range list.Value.Items {
			entry, err := entryOf(point, i+1, item)
			if err != nil {
				return nil, err
			}
			declared[point] = append(declared[point], entry)
		}
	}
	return declared, nil
}

// entryOf reads one entry from its place in the list of a hook point,
// counted from 1.
func entryOf(point Point, position int, node *config.Node) (Entry, error) {
	place := string(point) + "[" + strconv.Itoa(position) + "]"
	entry := Entry{ID: place, In: InLocal, Timeout: defaultTimeout(point)}
	switch {
	case node != nil && node.Kind == config.KindScalar && node.Text != "":
		entry.Run = node.Text
		return entry, nil
	case node == nil || node.Kind != config.KindMap:
		return Entry{}, fmt.Errorf("the entry %s.%s is neither a command string nor a map", keyHooks, place)
	}
	for _, member := range node.Entries {
		value := member.Value
		if value == nil {
			return Entry{}, fmt.Errorf("the key %s of the entry %s.%s has no value", member.Key, keyHooks, place)
		}
		if member.Key == keySecrets || member.Key == keyPassEnvironment {
			names, err := textsOf(value)
			if err != nil {
				return Entry{}, fmt.Errorf("the key %s of the entry %s.%s: %w", member.Key, keyHooks, place, err)
			}
			if member.Key == keySecrets {
				entry.Secrets = names
			} else {
				entry.PassEnvironment = names
			}
			continue
		}
		if value.Kind != config.KindScalar {
			return Entry{}, fmt.Errorf("the key %s of the entry %s.%s is no scalar", member.Key, keyHooks, place)
		}
		switch member.Key {
		case keyRun:
			entry.Run = value.Text
		case keyName:
			entry.Name, entry.ID = value.Text, value.Text
		case keyIn:
			if value.Text != InLocal && value.Text != InRelease {
				return Entry{}, fmt.Errorf("the key %s of the entry %s.%s names no place where an entry runs", member.Key, keyHooks, place)
			}
			entry.In = value.Text
		case keyService:
			entry.Service = value.Text
		case keyTimeout:
			timeout, err := duration.Parse(value.Text)
			if err != nil {
				return Entry{}, fmt.Errorf("the key %s of the entry %s.%s: %w", member.Key, keyHooks, place, err)
			}
			entry.Timeout = timeout
		case keyRequired:
			if value.Text != wordTrue && value.Text != wordFalse {
				return Entry{}, fmt.Errorf("the key %s of the entry %s.%s is no boolean", member.Key, keyHooks, place)
			}
			entry.Required = value.Text == wordTrue
		default:
			return Entry{}, fmt.Errorf("the entry %s.%s has the unknown key %s", keyHooks, place, member.Key)
		}
	}
	if entry.Run == "" {
		return Entry{}, fmt.Errorf("the entry %s.%s has no command", keyHooks, place)
	}
	return entry, nil
}

// textsOf returns the scalars of a list.
func textsOf(list *config.Node) ([]string, error) {
	if list.Kind != config.KindList {
		return nil, fmt.Errorf("the value is no list")
	}
	var texts []string
	for _, item := range list.Items {
		if item == nil || item.Kind != config.KindScalar {
			return nil, fmt.Errorf("an element is no string")
		}
		texts = append(texts, item.Text)
	}
	return texts, nil
}
