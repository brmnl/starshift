package version

import (
	"runtime/debug"
	"testing"
	"time"
)

// Spec: CLI-041
func TestFromBuildInfo(t *testing.T) {
	commitTime := time.Date(2026, 12, 29, 10, 15, 2, 0, time.UTC)
	vcs := func(modified string) []debug.BuildSetting {
		return []debug.BuildSetting{
			{Key: "vcs", Value: "git"},
			{Key: "vcs.revision", Value: "8b1f4e7a0d4e5f6c8b1f4e7a0d4e5f6c8b1f4e7a"},
			{Key: "vcs.time", Value: "2026-12-29T11:15:02+01:00"},
			{Key: "vcs.modified", Value: modified},
		}
	}
	tests := []struct {
		name string
		info *debug.BuildInfo
		want Build
	}{
		{
			name: "no_build_information",
			info: nil,
			want: Build{Version: Development, Platform: "linux/arm64"},
		},
		{
			name: "release_tag",
			info: &debug.BuildInfo{Main: debug.Module{Version: "v1.4.2"}, Settings: vcs("false")},
			want: Build{Version: "1.4.2", Revision: "8b1f4e7a0d4e5f6c8b1f4e7a0d4e5f6c8b1f4e7a", Time: commitTime, Platform: "linux/arm64"},
		},
		{
			name: "release_candidate_tag",
			info: &debug.BuildInfo{Main: debug.Module{Version: "v1.5.0-rc.1"}, Settings: vcs("false")},
			want: Build{Version: "1.5.0-rc.1", Revision: "8b1f4e7a0d4e5f6c8b1f4e7a0d4e5f6c8b1f4e7a", Time: commitTime, Platform: "linux/arm64"},
		},
		{
			name: "revision_without_tag",
			info: &debug.BuildInfo{Main: debug.Module{Version: "v0.0.0-20261229101502-8b1f4e7a0d4e"}, Settings: vcs("false")},
			want: Build{Version: Development, Revision: "8b1f4e7a0d4e5f6c8b1f4e7a0d4e5f6c8b1f4e7a", Time: commitTime, Platform: "linux/arm64"},
		},
		{
			name: "revision_after_tag",
			info: &debug.BuildInfo{Main: debug.Module{Version: "v1.4.3-0.20261229101502-8b1f4e7a0d4e"}, Settings: vcs("false")},
			want: Build{Version: Development, Revision: "8b1f4e7a0d4e5f6c8b1f4e7a0d4e5f6c8b1f4e7a", Time: commitTime, Platform: "linux/arm64"},
		},
		{
			name: "modified_source_tree_at_tag",
			info: &debug.BuildInfo{Main: debug.Module{Version: "v1.4.2+dirty"}, Settings: vcs("true")},
			want: Build{Version: Development, Revision: "8b1f4e7a0d4e5f6c8b1f4e7a0d4e5f6c8b1f4e7a+dirty", Time: commitTime, Platform: "linux/arm64"},
		},
		{
			name: "build_without_version_control",
			info: &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}},
			want: Build{Version: Development, Platform: "linux/arm64"},
		},
		{
			name: "commit_time_that_cannot_be_read",
			info: &debug.BuildInfo{Main: debug.Module{Version: "v1.4.2"}, Settings: []debug.BuildSetting{{Key: "vcs.time", Value: "yesterday"}}},
			want: Build{Version: "1.4.2", Platform: "linux/arm64"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := FromBuildInfo(tt.info, "linux/arm64")
			if got != tt.want {
				t.Errorf("FromBuildInfo:\n got %+v\nwant %+v", got, tt.want)
			}
		})
	}
}

// Spec: CLI-041
func TestIsRelease(t *testing.T) {
	tests := []struct {
		version string
		want    bool
	}{
		{version: "v0.1.0", want: true},
		{version: "v1.0.0", want: true},
		{version: "v10.20.30", want: true},
		{version: "v1.0.0-rc.1", want: true},
		{version: "v1.0.0-alpha", want: true},
		{version: "1.0.0", want: false},
		{version: "v1.0", want: false},
		{version: "v01.0.0", want: false},
		{version: "v1.0.0+dirty", want: false},
		{version: "v1.0.0-rc.1+dirty", want: false},
		{version: "v0.0.0-20261229101502-8b1f4e7a0d4e", want: false},
		{version: "v1.0.1-0.20261229101502-8b1f4e7a0d4e", want: false},
		{version: "v1.0.0-rc.1.0.20261229101502-8b1f4e7a0d4e", want: false},
		{version: "(devel)", want: false},
		{version: "", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.version, func(t *testing.T) {
			if got := isRelease(tt.version); got != tt.want {
				t.Errorf("isRelease(%q): got %t, want %t", tt.version, got, tt.want)
			}
		})
	}
}

// Spec: CLI-041
func TestCurrent(t *testing.T) {
	tests := []struct {
		name  string
		check func(Build) bool
	}{
		{name: "version_is_set", check: func(b Build) bool { return b.Version != "" }},
		{name: "platform_is_set", check: func(b Build) bool { return b.Platform != "" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Current(); !tt.check(got) {
				t.Errorf("Current(): got %+v, want the field set", got)
			}
		})
	}
}
