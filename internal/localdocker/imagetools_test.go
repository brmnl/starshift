package localdocker

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
)

// publishedRef is a version tag in a registry of a configuration.
const publishedRef = "registry.example.com/acme/app:1.0"

// Inspect asks Buildx for the top-level descriptor of a reference: its
// media type, its digest and the platforms of an index without the
// entries that are attestations (F-1111). A reference that the registry
// does not hold is ErrNoSuchTag, with both messages of F-602; another
// failure and an answer without a digest are a QueryError.
//
// Spec: IMG-025, IMG-027
func TestClient_Inspect(t *testing.T) {
	arguments := []string{"buildx", "imagetools", "inspect", "--format", "{{json .Manifest}}", "--", publishedRef}
	index := `{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","digest":"` + firstDigest + `","size":855,"manifests":[` +
		`{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"` + lastDigest + `","platform":{"architecture":"amd64","os":"linux"}},` +
		`{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"` + builtID + `","platform":{"architecture":"arm64","os":"linux","variant":"v8"}},` +
		`{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"` + builtID + `","annotations":{"vnd.docker.reference.type":"attestation-manifest"},"platform":{"architecture":"unknown","os":"unknown"}}]}`
	tests := []struct {
		name   string
		reply  reply
		want   Descriptor
		absent bool
		reason string
	}{
		{name: "index", reply: reply{Stdout: index}, want: Descriptor{MediaType: "application/vnd.oci.image.index.v1+json", Digest: firstDigest, Platforms: []string{"linux/amd64", "linux/arm64/v8"}}},
		{name: "manifest", reply: reply{Stdout: `{"mediaType":"application/vnd.docker.distribution.manifest.v2+json","digest":"` + lastDigest + `"}`}, want: Descriptor{MediaType: "application/vnd.docker.distribution.manifest.v2+json", Digest: lastDigest}},
		{name: "tag_not_found", reply: reply{Stderr: "ERROR: " + publishedRef + ": not found\n", Status: 1}, absent: true},
		{name: "repository_not_found", reply: reply{Stderr: "ERROR: pull access denied, repository does not exist or may require authorization: server message: insufficient_scope\n", Status: 1}, absent: true},
		{name: "refused_connection", reply: reply{Stderr: "ERROR: dial tcp 192.0.2.1:443: connect: connection refused\n", Status: 1}, reason: `the program failed: "ERROR: dial tcp 192.0.2.1:443: connect: connection refused"`},
		{name: "no_digest", reply: reply{Stdout: `{"mediaType":"application/vnd.oci.image.index.v1+json"}`}, reason: "the output was not understood"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFake(t, map[string]reply{key(arguments...): tt.reply}, testTimeout)
			got, err := f.client.Inspect(context.Background(), publishedRef, "", "")
			switch {
			case tt.absent:
				if !errors.Is(err, ErrNoSuchTag) {
					t.Fatalf("Inspect: got error %v, want ErrNoSuchTag", err)
				}
			case tt.reason != "":
				wantReason(t, err, tt.reason)
			case err != nil:
				t.Fatalf("Inspect: got error %v, want none", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Inspect: got %+v, want %+v", got, tt.want)
			}
			if want := [][]string{arguments}; !reflect.DeepEqual(argumentsOf(f.starts()), want) {
				t.Errorf("starts of the program:\n got %q\nwant %q", argumentsOf(f.starts()), want)
			}
		})
	}
}

// With a temporary Docker configuration directory, a query of a registry
// and a push receive it and the context of the operator in place of the
// variables of the operator; without one they keep the environment of the
// operator (IMG-030).
//
// Spec: IMG-030
func TestClient_RegistryConfiguration(t *testing.T) {
	inspect := []string{"buildx", "imagetools", "inspect", "--raw", "--", publishedRef}
	tests := []struct {
		name    string
		config  string
		context string
		env     []string
	}{
		{name: "temporary_directory", config: "/runtime/docker-x", context: "desktop", env: []string{"DOCKER_CONFIG=/runtime/docker-x", "DOCKER_CONTEXT=desktop"}},
		{name: "configuration_of_the_operator", env: []string{"DOCKER_CONFIG=/home/operator/.docker", "DOCKER_CONTEXT=operator"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFake(t, map[string]reply{key(inspect...): {Stdout: `{"schemaVersion":2}`}}, testTimeout)
			home := t.TempDir()
			f.client = New(NewEnvironment(environmentOf(map[string]string{
				"PATH":           f.folder,
				"HOME":           home,
				"DOCKER_CONFIG":  "/home/operator/.docker",
				"DOCKER_CONTEXT": "operator",
			})), testTimeout)
			got, err := f.client.RawManifest(context.Background(), publishedRef, tt.config, tt.context)
			if err != nil {
				t.Fatalf("RawManifest: got error %v, want none", err)
			}
			if string(got) != `{"schemaVersion":2}` {
				t.Errorf("RawManifest: got %q, want the bytes that the program printed", got)
			}
			starts := f.starts()
			want := append([]string{"PATH=" + f.folder, "HOME=" + home}, tt.env...)
			environment := slices.Clone(starts[0].Env)
			slices.Sort(environment)
			slices.Sort(want)
			if !reflect.DeepEqual(environment, want) {
				t.Errorf("environment:\n got %q\nwant %q", environment, want)
			}
		})
	}
}

// Info reads the registries that the registry settings of the engine
// name as insecure, beside the address ranges (F-951).
//
// Spec: IMG-004
func TestClient_Info_InsecureRegistries(t *testing.T) {
	stdout := `{"ServerVersion":"29.1.3","Driver":"overlayfs","RegistryConfig":{"InsecureRegistryCIDRs":["127.0.0.0/8"],` +
		`"IndexConfigs":{"docker.io":{"Name":"docker.io","Secure":true},"registry.example.com:5000":{"Name":"registry.example.com:5000","Secure":false},"a.example":{"Name":"a.example","Secure":false}}},` +
		`"ClientInfo":{"Version":"29.1.3","Plugins":[]}}`
	f := newFake(t, map[string]reply{infoKey(): {Stdout: stdout}}, testTimeout)
	got, err := f.client.Info(context.Background())
	if err != nil {
		t.Fatalf("Info: got error %v, want none", err)
	}
	if want := []string{"a.example", "registry.example.com:5000"}; !reflect.DeepEqual(got.Engine.InsecureRegistries, want) {
		t.Errorf("InsecureRegistries: got %q, want %q", got.Engine.InsecureRegistries, want)
	}
}
