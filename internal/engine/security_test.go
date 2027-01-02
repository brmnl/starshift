package engine

import (
	"strings"
	"testing"
)

// An entry names a security feature by its key "name" alone.
//
// Spec: HST-033
// Spec: HST-044
func TestInfo_HasSecurityFeature(t *testing.T) {
	for _, name := range []string{SecurityAppArmor, SecuritySELinux, SecurityRootless, SecurityUserNamespace} {
		tests := []struct {
			name, entry string
			want        bool
		}{
			{"plain", "name=" + name, true},
			{"added_key", "name=" + name + ",profile=default", true},
			{"two_added_keys", "name=" + name + ",profile=default,mode=", true},
			{"name_after_another_key", "profile=default,name=" + name, true},
			{"longer_name", "name=" + name + "2", false},
			{"longer_name_with_an_added_key", "name=" + name + "2,profile=default", false},
			{"longer_key", "surname=" + name, false},
			{"value_of_another_key", "name=seccomp,profile=" + name, false},
			{"text_in_the_value_of_another_key", "name=seccomp,profile=name=" + name, false},
			{"upper_case", "name=" + strings.ToUpper(name), false},
			{"space_before_the_name", "name= " + name, false},
			{"malformed_no_key", name, false},
			{"malformed_empty_key", "name=" + name + ",=default", false},
			{"malformed_part_without_a_value", "name=" + name + ",default", false},
			{"malformed_comma_at_the_end", "name=" + name + ",", false},
			{"malformed_two_names", "name=" + name + ",name=seccomp", false},
			{"malformed_empty_name", "name=", false},
			{"malformed_empty", "", false},
		}
		for _, tt := range tests {
			t.Run(name+"/"+tt.name, func(t *testing.T) {
				info := Info{SecurityOptions: []string{"name=cgroupns", tt.entry}}
				if got := info.HasSecurityFeature(name); got != tt.want {
					t.Errorf("feature %q of the entry %q: got %t, want %t", name, tt.entry, got, tt.want)
				}
			})
		}
	}
	if (Info{}).HasSecurityFeature(SecurityAppArmor) {
		t.Error("a daemon without security options: got the feature, want none")
	}
}

// Every entry either names one feature, which stands in it as the pair
// of the key "name", or is malformed and names none.
//
// Spec: HST-033
func FuzzSecurityFeature(f *testing.F) {
	for _, seed := range []string{
		"", ",", "=", "name", "name=", "name=apparmor", "name=apparmor,profile=default", "name=seccomp,profile=builtin",
		"profile=default,name=selinux", "name=rootless,", "name=userns,name=userns", "name=seccomp,profile=name=rootless", "name=\x00\xff",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, entry string) {
		name, ok := securityFeature(entry)
		if ok != (name != "") {
			t.Fatalf("entry %q: got the name %q and %t, want a name exactly where the entry is well formed", entry, name, ok)
		}
		if !ok {
			return
		}
		if strings.Contains(name, ",") || !strings.Contains(","+entry+",", ",name="+name+",") {
			t.Errorf("entry %q: got the name %q, want the value of its key name", entry, name)
		}
		if again, ok := securityFeature(entry + ",key=value"); !ok || again != name {
			t.Errorf("entry %q with an added key: got the name %q and %t, want %q", entry, again, ok, name)
		}
	})
}
