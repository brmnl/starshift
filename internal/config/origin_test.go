package config

import "testing"

// The origin of a value that the invocation supplied names the variable or
// the option, also in a map that is a default, and a file name that holds a
// line break stays on its line.
//
// Case CFG-044-5.
//
// Spec: CFG-044
func TestOrigin(t *testing.T) {
	t.Parallel()
	cfg, diags := decodeText(t, "version: 1\nproject: shop\nservers: {web: 192.0.2.10}\nservices:\n  web: {image: \"registry.example.com/web:1\"}\n", "1.4.0")
	if cfg == nil {
		t.Fatalf("decode: got %v, want a configuration", diags)
	}
	effective, err := cfg.Resolve(DefaultEnvironment, nil,
		Setting{Path: []string{"deploy", "keep_releases"}, Text: "7", Option: "--keep"},
		Setting{Path: []string{"deploy", "batch_size"}, Text: "1", Variable: "STARSHIFT_BATCH_SIZE"})
	if err != nil {
		t.Fatalf("Resolve: got error %v, want none", err)
	}
	shown := cfg.Display(effective)
	for path, want := range map[string]string{
		"deploy.keep_releases":   "option --keep",
		"deploy.batch_size":      "variable STARSHIFT_BATCH_SIZE",
		"registry.transfer.port": "default",
	} {
		part, found := shown.Lookup(path)
		if got := part.Origin.String(); !found || got != want {
			t.Errorf("origin of %s: got %q, want %q", path, got, want)
		}
	}
	if got, want := (Origin{Kind: OriginBase, File: "a\nb.yaml", Line: 3}).String(), `"a\nb.yaml":3`; got != want {
		t.Errorf("origin in a file whose name holds a line break: got %q, want %q", got, want)
	}
}
