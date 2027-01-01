package localdocker

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// The values of the tests of the local registry.
const (
	registryImage = "registry@sha256:1111111111111111111111111111111111111111111111111111111111111111"
	builtID       = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	firstDigest   = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	lastDigest    = "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	transferTag   = "127.0.0.1:15050/app:1.0"
)

// key returns the key of the reply to an argument list.
func key(arguments ...string) string {
	return strings.Join(arguments, " ")
}

// argumentsOf returns the argument lists of the starts.
func argumentsOf(starts []started) [][]string {
	var lists [][]string
	for _, s := range starts {
		lists = append(lists, s.Args)
	}
	return lists
}

// wantReason fails the test unless err is a QueryError whose reason
// begins with want.
func wantReason(t *testing.T, err error, want string) {
	t.Helper()
	if failure := asQueryError(t, err); !strings.HasPrefix(failure.Reason, want) {
		t.Errorf("reason: got %q, want it to begin with %q", failure.Reason, want)
	}
}

// The commands that run the container of the local registry start the
// program with one argument list each, every value an argument of its own
// after "--" where it is an operand. A command that fails is a
// QueryError with the first line of the standard error.
//
// Spec: IMG-033
// Spec: SEC-015
func TestClient_RegistryCommands(t *testing.T) {
	spec := RegistryContainer{Name: "starshift-transfer-op1", Image: registryImage, Operation: "op1", Port: 15050, ContainerPort: 5000}
	tests := []struct {
		name      string
		call      func(c *Client) error
		arguments []string
	}{
		{
			name: "create",
			call: func(c *Client) error { return c.CreateRegistry(context.Background(), spec) },
			arguments: []string{
				"container", "create", "--name", "starshift-transfer-op1", "--label", "dev.starshift.operation=op1",
				"--publish", "127.0.0.1:15050:5000", "--pull", "never", "--restart", "no",
				"--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--", registryImage,
			},
		},
		{
			name: "copy",
			call: func(c *Client) error {
				return c.CopyInto(context.Background(), "c1", "/etc/distribution", strings.NewReader("archive"))
			},
			arguments: []string{"container", "cp", "--", "-", "c1:/etc/distribution"},
		},
		{
			name:      "start",
			call:      func(c *Client) error { return c.StartContainer(context.Background(), "c1") },
			arguments: []string{"container", "start", "--", "c1"},
		},
		{
			name:      "restart",
			call:      func(c *Client) error { return c.RestartContainer(context.Background(), "c1") },
			arguments: []string{"container", "restart", "--timeout", "10", "--", "c1"},
		},
		{
			name:      "remove",
			call:      func(c *Client) error { return c.RemoveContainer(context.Background(), "c1") },
			arguments: []string{"container", "rm", "--force", "--volumes", "--", "c1"},
		},
		{
			name:      "tag",
			call:      func(c *Client) error { return c.TagImage(context.Background(), builtID, transferTag) },
			arguments: []string{"image", "tag", "--", builtID, transferTag},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFake(t, map[string]reply{key(tt.arguments...): {}}, testTimeout)
			if err := tt.call(f.client); err != nil {
				t.Fatalf("got error %v, want none", err)
			}
			starts := f.starts()
			if got, want := argumentsOf(starts), [][]string{tt.arguments}; !reflect.DeepEqual(got, want) {
				t.Errorf("starts of the program:\n got %q\nwant %q", got, want)
			}
			for _, variable := range starts[0].Env {
				if strings.HasPrefix(variable, "DOCKER_CONFIG=") || strings.HasPrefix(variable, "DOCKER_CONTEXT=") {
					t.Errorf("environment: got %q, want the environment of the operator unchanged", variable)
				}
			}

			f.reply(map[string]reply{key(tt.arguments...): {Stderr: "Error response from daemon: conflict\nmore\n", Status: 1}})
			wantReason(t, tt.call(f.client), `the program failed: "Error response from daemon: conflict"`)
		})
	}
}

// InspectImage reads the image ID and the tags of an image. A reference
// that names no image gives ErrNoSuchImage; another failure and an output
// that is not understood give a QueryError.
func TestClient_InspectImage(t *testing.T) {
	arguments := []string{"image", "inspect", "--format", "{{json .}}", "--", "app:1.0"}
	tests := []struct {
		name   string
		reply  reply
		want   Image
		reason string
		none   bool
	}{
		{
			name:  "image",
			reply: reply{Stdout: `{"Id":"` + builtID + `","RepoTags":["app:1.0","127.0.0.1:15050/app:1.0"],"Size":1234}` + "\n"},
			want:  Image{ID: builtID, Tags: []string{"app:1.0", "127.0.0.1:15050/app:1.0"}},
		},
		{
			name:  "image_without_tags",
			reply: reply{Stdout: `{"Id":"` + builtID + `","RepoTags":[]}`},
			want:  Image{ID: builtID, Tags: []string{}},
		},
		{name: "no_such_image", reply: reply{Stderr: "Error response from daemon: No such image: app:1.0\n", Status: 1}, none: true},
		{name: "no_such_image_in_lower_case", reply: reply{Stderr: "Error: no such image: app:1.0\n", Status: 1}, none: true},
		{name: "other_failure", reply: reply{Stderr: "permission denied\n", Status: 1}, reason: `the program failed: "permission denied"`},
		{name: "not_json", reply: reply{Stdout: "app\n"}, reason: "the output was not understood"},
		{name: "id_that_is_no_digest", reply: reply{Stdout: `{"Id":"aaaa","RepoTags":["app:1.0"]}`}, reason: "the output was not understood"},
		{name: "no_id", reply: reply{Stdout: `{"RepoTags":["app:1.0"]}`}, reason: "the output was not understood"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFake(t, map[string]reply{key(arguments...): tt.reply}, testTimeout)
			got, err := f.client.InspectImage(context.Background(), "app:1.0")
			if want := [][]string{arguments}; !reflect.DeepEqual(argumentsOf(f.starts()), want) {
				t.Errorf("starts of the program:\n got %q\nwant %q", argumentsOf(f.starts()), want)
			}
			switch {
			case tt.none:
				if !errors.Is(err, ErrNoSuchImage) {
					t.Errorf("InspectImage: got error %v, want ErrNoSuchImage", err)
				}
			case tt.reason != "":
				wantReason(t, err, tt.reason)
			case err != nil:
				t.Fatalf("InspectImage: got error %v, want none", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("InspectImage: got %+v, want %+v", got, tt.want)
			}
		})
	}
}

// Untag removes a tag of an image that has another name, without pruning.
// It refuses to remove the last name of an image, so that the image
// stays, and it removes nothing when the inspection fails.
//
// Spec: IMG-023
func TestClient_Untag(t *testing.T) {
	inspect := []string{"image", "inspect", "--format", "{{json .}}", "--", transferTag}
	remove := []string{"image", "rm", "--no-prune", "--", transferTag}
	tests := []struct {
		name      string
		inspected reply
		starts    [][]string
		reason    string
		none      bool
	}{
		{
			name:      "tag_of_an_image_with_another_name",
			inspected: reply{Stdout: `{"Id":"` + builtID + `","RepoTags":["app:1.0","` + transferTag + `"]}`},
			starts:    [][]string{inspect, remove},
		},
		{
			name:      "last_name",
			inspected: reply{Stdout: `{"Id":"` + builtID + `","RepoTags":["` + transferTag + `"]}`},
			starts:    [][]string{inspect},
			reason:    "the tag is the last name of the image " + builtID,
		},
		{
			name:      "no_such_image",
			inspected: reply{Stderr: "Error response from daemon: No such image: " + transferTag + "\n", Status: 1},
			starts:    [][]string{inspect},
			none:      true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFake(t, map[string]reply{key(inspect...): tt.inspected, key(remove...): {Stdout: "Untagged: " + transferTag + "\n"}}, testTimeout)
			err := f.client.Untag(context.Background(), transferTag)
			switch {
			case tt.none:
				if !errors.Is(err, ErrNoSuchImage) {
					t.Errorf("Untag: got error %v, want ErrNoSuchImage", err)
				}
			case tt.reason != "":
				wantReason(t, err, tt.reason)
			case err != nil:
				t.Errorf("Untag: got error %v, want none", err)
			}
			if got := argumentsOf(f.starts()); !reflect.DeepEqual(got, tt.starts) {
				t.Errorf("starts of the program:\n got %q\nwant %q", got, tt.starts)
			}
		})
	}
	t.Run("removal_that_fails", func(t *testing.T) {
		f := newFake(t, map[string]reply{
			key(inspect...): {Stdout: `{"Id":"` + builtID + `","RepoTags":["app:1.0","` + transferTag + `"]}`},
			key(remove...):  {Stderr: "Error response from daemon: conflict\n", Status: 1},
		}, testTimeout)
		wantReason(t, f.client.Untag(context.Background(), transferTag), `the program failed: "Error response from daemon: conflict"`)
	})
}

// Push pushes by the tag with the Docker configuration of the directory
// and the context that the caller names, which take the place of those of
// the operator in the environment of the program, and returns the digest
// of the last line with which a push ends. An output without such a line
// is a QueryError.
//
// Spec: IMG-033
func TestClient_Push(t *testing.T) {
	arguments := []string{"image", "push", "--", transferTag}
	pushedOutput := "The push refers to repository [127.0.0.1:15050/app]\n" +
		"5f70bf18a086: Pushed\n" +
		"1.0: digest: " + firstDigest + " size: 528\n" +
		"1.0: digest: " + lastDigest + " size: 1609\n"
	tests := []struct {
		name    string
		context string
		reply   reply
		want    string
		reason  string
		env     []string
	}{
		{
			name:    "selected_context",
			context: "desktop",
			reply:   reply{Stdout: pushedOutput},
			want:    lastDigest,
			env:     []string{"DOCKER_CONFIG=/runtime/docker-x", "DOCKER_CONTEXT=desktop"},
		},
		{
			name:  "no_context",
			reply: reply{Stdout: "1.0: digest: " + firstDigest + " size: 528\r\n"},
			want:  firstDigest,
			env:   []string{"DOCKER_CONTEXT=operator", "DOCKER_CONFIG=/runtime/docker-x"},
		},
		{name: "no_digest", context: "desktop", reply: reply{Stdout: "The push refers to repository [127.0.0.1:15050/app]\n5f70bf18a086: Pushed\n"}, reason: "the output was not understood"},
		{name: "digest_that_is_short", context: "desktop", reply: reply{Stdout: "1.0: digest: sha256:abc size: 528\n"}, reason: "the output was not understood"},
		{name: "digest_in_upper_case", context: "desktop", reply: reply{Stdout: "1.0: digest: sha256:" + strings.Repeat("A", 64) + " size: 528\n"}, reason: "the output was not understood"},
		{name: "digest_within_a_line", context: "desktop", reply: reply{Stdout: "note 1.0: digest: " + firstDigest + " size: 528\n"}, reason: "the output was not understood"},
		{name: "failure", context: "desktop", reply: reply{Stderr: "unauthorized: authentication required\n", Status: 1}, reason: `the program failed: "unauthorized: authentication required"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFake(t, map[string]reply{key(arguments...): tt.reply}, testTimeout)
			home := t.TempDir()
			f.client = New(NewEnvironment(environmentOf(map[string]string{
				"PATH":           f.folder,
				"HOME":           home,
				"DOCKER_CONFIG":  "/home/operator/.docker",
				"DOCKER_CONTEXT": "operator",
				"DOCKER_HOST":    "unix:///run/docker.sock",
			})), testTimeout)
			got, err := f.client.Push(context.Background(), transferTag, "/runtime/docker-x", tt.context)
			if tt.reason != "" {
				wantReason(t, err, tt.reason)
			} else if err != nil {
				t.Fatalf("Push: got error %v, want none", err)
			}
			if got != tt.want {
				t.Errorf("Push: got %q, want %q", got, tt.want)
			}
			starts := f.starts()
			if want := [][]string{arguments}; !reflect.DeepEqual(argumentsOf(starts), want) {
				t.Fatalf("starts of the program:\n got %q\nwant %q", argumentsOf(starts), want)
			}
			if tt.env == nil {
				return
			}
			want := append([]string{"PATH=" + f.folder, "HOME=" + home, "DOCKER_HOST=unix:///run/docker.sock"}, tt.env...)
			environment := slices.Clone(starts[0].Env)
			slices.Sort(environment)
			slices.Sort(want)
			if !reflect.DeepEqual(environment, want) {
				t.Errorf("environment:\n got %q\nwant %q", environment, want)
			}
		})
	}
}

// CurrentContext reads the name of the context that the program uses.
// An empty name or one with a space or a separator is not understood.
func TestClient_CurrentContext(t *testing.T) {
	arguments := []string{"context", "show"}
	tests := []struct {
		name   string
		reply  reply
		want   string
		reason string
	}{
		{name: "default", reply: reply{Stdout: "default\n"}, want: "default"},
		{name: "selected", reply: reply{Stdout: "desktop-linux\n"}, want: "desktop-linux"},
		{name: "empty", reply: reply{Stdout: "\n"}, reason: "the output was not understood"},
		{name: "space", reply: reply{Stdout: "two words\n"}, reason: "the output was not understood"},
		{name: "two_lines", reply: reply{Stdout: "one\ntwo\n"}, reason: "the output was not understood"},
		{name: "separator", reply: reply{Stdout: "../contexts\n"}, reason: "the output was not understood"},
		{name: "failure", reply: reply{Stderr: "context not found\n", Status: 1}, reason: `the program failed: "context not found"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFake(t, map[string]reply{key(arguments...): tt.reply}, testTimeout)
			got, err := f.client.CurrentContext(context.Background())
			if tt.reason != "" {
				wantReason(t, err, tt.reason)
			} else if err != nil {
				t.Fatalf("CurrentContext: got error %v, want none", err)
			}
			if got != tt.want {
				t.Errorf("CurrentContext: got %q, want %q", got, tt.want)
			}
			if want := [][]string{arguments}; !reflect.DeepEqual(argumentsOf(f.starts()), want) {
				t.Errorf("starts of the program:\n got %q\nwant %q", argumentsOf(f.starts()), want)
			}
		})
	}
}

// Contexts names the contexts in the directory of DOCKER_CONFIG, or in
// .docker of the home directory, and nothing without either.
func TestClient_Contexts(t *testing.T) {
	tests := []struct {
		name      string
		variables map[string]string
		want      string
	}{
		{name: "configuration_directory", variables: map[string]string{"DOCKER_CONFIG": "/etc/docker-operator", "HOME": "/home/operator"}, want: "/etc/docker-operator/contexts"},
		{name: "home", variables: map[string]string{"HOME": "/home/operator"}, want: "/home/operator/.docker/contexts"},
		{name: "none", variables: map[string]string{}, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := New(NewEnvironment(environmentOf(tt.variables)), testTimeout)
			if got := client.Contexts(); got != tt.want {
				t.Errorf("Contexts: got %q, want %q", got, tt.want)
			}
		})
	}
}

// Containers lists the containers with the label of an operation and
// returns those whose name begins with the prefix.
func TestClient_Containers(t *testing.T) {
	arguments := []string{"container", "ls", "--all", "--no-trunc", "--filter", "label=dev.starshift.operation", "--format", "{{.Names}}"}
	tests := []struct {
		name   string
		reply  reply
		want   []string
		reason string
	}{
		{name: "some", reply: reply{Stdout: "starshift-transfer-a\nstarshift-builder\n  starshift-transfer-b  \n\n"}, want: []string{"starshift-transfer-a", "starshift-transfer-b"}},
		{name: "none", reply: reply{Stdout: ""}},
		{name: "failure", reply: reply{Stderr: "Cannot connect to the Docker daemon\n", Status: 1}, reason: `the program failed: "Cannot connect to the Docker daemon"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFake(t, map[string]reply{key(arguments...): tt.reply}, testTimeout)
			got, err := f.client.Containers(context.Background(), "starshift-transfer-")
			if tt.reason != "" {
				wantReason(t, err, tt.reason)
			} else if err != nil {
				t.Fatalf("Containers: got error %v, want none", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Containers: got %q, want %q", got, tt.want)
			}
			if want := [][]string{arguments}; !reflect.DeepEqual(argumentsOf(f.starts()), want) {
				t.Errorf("starts of the program:\n got %q\nwant %q", argumentsOf(f.starts()), want)
			}
		})
	}
}

// ProvideImage pulls the image only when the local image store does not
// hold it, and pulls nothing when the inspection fails otherwise.
//
// Spec: IMG-033
func TestClient_ProvideImage(t *testing.T) {
	inspect := []string{"image", "inspect", "--format", "{{json .}}", "--", registryImage}
	pull := []string{"image", "pull", "--quiet", "--", registryImage}
	held := reply{Stdout: `{"Id":"` + builtID + `","RepoTags":[]}`}
	missing := reply{Stderr: "Error response from daemon: No such image: " + registryImage + "\n", Status: 1}
	tests := []struct {
		name    string
		inspect reply
		pull    reply
		starts  [][]string
		reason  string
	}{
		{name: "held", inspect: held, starts: [][]string{inspect}},
		{name: "missing", inspect: missing, pull: reply{Stdout: registryImage + "\n"}, starts: [][]string{inspect, pull}},
		{name: "pull_that_fails", inspect: missing, pull: reply{Stderr: "manifest unknown\n", Status: 1}, starts: [][]string{inspect, pull}, reason: `the program failed: "manifest unknown"`},
		{name: "inspection_that_fails", inspect: reply{Stderr: "permission denied\n", Status: 1}, starts: [][]string{inspect}, reason: `the program failed: "permission denied"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFake(t, map[string]reply{key(inspect...): tt.inspect, key(pull...): tt.pull}, testTimeout)
			err := f.client.ProvideImage(context.Background(), registryImage)
			if tt.reason != "" {
				wantReason(t, err, tt.reason)
			} else if err != nil {
				t.Fatalf("ProvideImage: got error %v, want none", err)
			}
			if got := argumentsOf(f.starts()); !reflect.DeepEqual(got, tt.starts) {
				t.Errorf("starts of the program:\n got %q\nwant %q", got, tt.starts)
			}
		})
	}
}

// Info reads the address ranges that the engine reaches without TLS from
// its registry settings, with every character that cannot be printed
// replaced.
func TestClient_Info_InsecureRanges(t *testing.T) {
	prefix := `{"ServerVersion":"29.1.3","Driver":"overlayfs","DriverStatus":[["driver-type","io.containerd.snapshotter.v1"]],`
	suffix := `"ClientInfo":{"Version":"29.1.3","Plugins":[]}}`
	tests := []struct {
		name   string
		stdout string
		want   []string
	}{
		{name: "ranges", stdout: prefix + `"RegistryConfig":{"InsecureRegistryCIDRs":["::1/128","127.0.0.0/8"],"IndexConfigs":{}},` + suffix, want: []string{"::1/128", "127.0.0.0/8"}},
		{name: "range_with_a_control_character", stdout: prefix + `"RegistryConfig":{"InsecureRegistryCIDRs":["10.0.0.0/8\u001b"]},` + suffix, want: []string{"10.0.0.0/8?"}},
		{name: "no_ranges", stdout: prefix + `"RegistryConfig":{"InsecureRegistryCIDRs":[]},` + suffix},
		{name: "no_registry_settings", stdout: prefix + suffix},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFake(t, map[string]reply{infoKey(): {Stdout: tt.stdout}}, testTimeout)
			got, err := f.client.Info(context.Background())
			if err != nil {
				t.Fatalf("Info: got error %v, want none", err)
			}
			if !reflect.DeepEqual(got.Engine.InsecureRanges, tt.want) {
				t.Errorf("InsecureRanges: got %q, want %q", got.Engine.InsecureRanges, tt.want)
			}
		})
	}
}
