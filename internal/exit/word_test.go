package exit

import "testing"

// A text is one word of a command line that is shown, and stays as it is
// where a shell needs no quotes.
func TestShellWord(t *testing.T) {
	tests := []struct {
		name string
		text string
		want string
	}{
		{name: "plain_path", text: "/srv/app/keys/signing-1.pem", want: "/srv/app/keys/signing-1.pem"},
		{name: "selection", text: "web1,web-2", want: "web1,web-2"},
		{name: "pattern", text: "web*", want: "'web*'"},
		{name: "space", text: "/srv/my app/key", want: "'/srv/my app/key'"},
		{name: "quote", text: "it's", want: `'it'\''s'`},
		{name: "expansion", text: "$(id)", want: "'$(id)'"},
		{name: "empty", text: "", want: "''"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ShellWord(tt.text); got != tt.want {
				t.Errorf("ShellWord(%q): got %s, want %s", tt.text, got, tt.want)
			}
		})
	}
}
