package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
)

// probeCommands returns one command that accepts every global option. No
// command of this version accepts the options that concern servers, so
// their rules are tested on the grammar itself.
func probeCommands() []command {
	probe := command{name: "probe", synopsis: "starshift probe [global options]"}
	for _, opt := range globalOptions() {
		probe.globals = append(probe.globals, opt.name)
	}
	return []command{probe}
}

// codeOfScan returns the code of the error of a scan, or the empty string.
func codeOfScan(err *exit.StructuredError) string {
	if err == nil {
		return ""
	}
	return string(err.Code)
}

// Spec: CLI-001
func TestScan_OptionThatTakesAList(t *testing.T) {
	tests := []struct {
		name         string
		args         []string
		wantServers  []string
		wantServices []string
		wantCode     string
	}{
		{name: "not_given", args: []string{"probe"}},
		{name: "one_value", args: []string{"probe", "--services", "web"}, wantServices: []string{"web"}},
		{name: "values_separated_by_commas", args: []string{"probe", "--services", "web,worker"}, wantServices: []string{"web", "worker"}},
		{name: "option_repeated", args: []string{"probe", "--services", "web", "--services", "worker"}, wantServices: []string{"web", "worker"}},
		{name: "commas_and_repetition", args: []string{"probe", "--servers=web-1,web-2", "--servers", "db-1"}, wantServers: []string{"web-1", "web-2", "db-1"}},
		{name: "before_and_after_the_command", args: []string{"--servers", "web-1", "probe", "--servers", "web-2"}, wantServers: []string{"web-1", "web-2"}},
		{name: "both_lists", args: []string{"probe", "--servers", "web-1", "--services", "web", "--servers", "web-2"}, wantServers: []string{"web-1", "web-2"}, wantServices: []string{"web"}},
		{name: "order_as_typed", args: []string{"probe", "--servers", "web-2,web-1"}, wantServers: []string{"web-2", "web-1"}},
		{name: "same_value_twice", args: []string{"probe", "--services", "web", "--services", "web"}, wantServices: []string{"web", "web"}},
		{name: "value_that_starts_with_a_hyphen", args: []string{"probe", "--servers", "-db-1"}, wantServers: []string{"-db-1"}},
		{name: "value_that_starts_with_a_hyphen_after_equals_sign", args: []string{"probe", "--servers=all,-db-1"}, wantServers: []string{"all", "-db-1"}},
		{name: "empty_value_is_kept", args: []string{"probe", "--servers", "web-1,,db-1"}, wantServers: []string{"web-1", "", "db-1"}},
		{name: "empty_list_is_kept", args: []string{"probe", "--services="}, wantServices: []string{""}},
		{name: "missing_value", args: []string{"probe", "--services"}, wantCode: "usage.invalid_value"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ln, err := scan(tt.args, probeCommands())
			if code := codeOfScan(err); code != tt.wantCode {
				t.Fatalf("error code: got %q, want %q", code, tt.wantCode)
			}
			if got := ln.list(optionServers); !slices.Equal(got, tt.wantServers) {
				t.Errorf("list of --servers: got %q, want %q", got, tt.wantServers)
			}
			if got := ln.list(optionServices); !slices.Equal(got, tt.wantServices) {
				t.Errorf("list of --services: got %q, want %q", got, tt.wantServices)
			}
		})
	}
}

// Spec: CLI-001
func TestScan_OptionThatTakesOneValue(t *testing.T) {
	other := map[string]string{
		optionConfig:          "deploy/app.yaml",
		optionEnvironment:     "production",
		optionOutput:          "json",
		optionTimeout:         "600s",
		optionConnectTimeout:  "5000ms",
		optionSSHProfile:      "operator",
		optionConnectParallel: "04",
		optionLockWait:        "1m",
		optionLogFile:         "other.jsonl",
	}
	for _, opt := range globalOptions() {
		if opt.kind != kindValue {
			continue
		}
		first := use(opt)
		second, ok := other[opt.name]
		if !ok {
			t.Fatalf("second value of --%s: got none, want one in the test", opt.name)
		}
		tests := []struct {
			name     string
			args     []string
			wantCode string
		}{
			{name: "once", args: slices.Concat([]string{"probe"}, first)},
			{name: "same_value_twice", args: slices.Concat([]string{"probe"}, first, first)},
			{name: "same_value_before_and_after_the_command", args: slices.Concat(first, []string{"probe"}, first)},
			{name: "different_values", args: slices.Concat([]string{"probe"}, first, []string{"--" + opt.name, second}), wantCode: "usage.conflicting_options"},
			{name: "different_values_before_and_after_the_command", args: slices.Concat(first, []string{"probe", "--" + opt.name + "=" + second}), wantCode: "usage.conflicting_options"},
		}
		for _, tt := range tests {
			t.Run(opt.name+"_"+tt.name, func(t *testing.T) {
				ln, err := scan(tt.args, probeCommands())
				if code := codeOfScan(err); code != tt.wantCode {
					t.Errorf("error code: got %q, want %q", code, tt.wantCode)
				}
				if err != nil && !strings.Contains(err.Message, "--"+opt.name) {
					t.Errorf("message: got %q, want it to name --%s", err.Message, opt.name)
				}
				if err == nil && ln.given[opt.name][0] != first[1] {
					t.Errorf("value of --%s: got %q, want %q", opt.name, ln.given[opt.name][0], first[1])
				}
			})
		}
	}
}

// Spec: CLI-006
func TestScan_ValuesOfGlobalOptions(t *testing.T) {
	tests := []struct {
		option string
		value  string
		// wantCause is a part of the cause of the error; it is empty for a
		// value that is accepted.
		wantCause string
	}{
		{option: optionOutput, value: "text"},
		{option: optionOutput, value: "json"},
		{option: optionOutput, value: "JSON", wantCause: "the value is neither text nor json"},
		{option: optionOutput, value: "yaml", wantCause: "the value is neither text nor json"},
		{option: optionOutput, value: "", wantCause: "the value is neither text nor json"},

		{option: optionTimeout, value: "30s"},
		{option: optionTimeout, value: "10m"},
		{option: optionTimeout, value: "1h"},
		{option: optionTimeout, value: "1m30s"},
		{option: optionTimeout, value: "500ms"},
		{option: optionTimeout, value: "48h"},
		{option: optionTimeout, value: "30", wantCause: "the number 30 has no unit; write 30s, for example"},
		{option: optionTimeout, value: "30sec", wantCause: `"sec" is not a unit`},
		{option: optionTimeout, value: "1.5h", wantCause: `the character "." is not allowed`},
		{option: optionTimeout, value: "30s1m", wantCause: "the units are not in descending order"},
		{option: optionTimeout, value: "", wantCause: "the value is empty"},

		{option: optionConnectTimeout, value: "1s"},
		{option: optionConnectTimeout, value: "1000ms"},
		{option: optionConnectTimeout, value: "15s"},
		{option: optionConnectTimeout, value: "4m59s"},
		{option: optionConnectTimeout, value: "5m"},
		{option: optionConnectTimeout, value: "300s"},
		{option: optionConnectTimeout, value: "999ms", wantCause: "the duration is outside the range from 1s to 5m"},
		{option: optionConnectTimeout, value: "0s", wantCause: "the duration is outside the range from 1s to 5m"},
		{option: optionConnectTimeout, value: "5m1ms", wantCause: "the duration is outside the range from 1s to 5m"},
		{option: optionConnectTimeout, value: "1h", wantCause: "the duration is outside the range from 1s to 5m"},
		{option: optionConnectTimeout, value: "15", wantCause: "the number 15 has no unit; write 15s, for example"},

		{option: optionSSHProfile, value: "operator"},
		{option: optionSSHProfile, value: "isolated"},
		{option: optionSSHProfile, value: "Operator", wantCause: "the value is neither operator nor isolated"},
		{option: optionSSHProfile, value: "ci", wantCause: "the value is neither operator nor isolated"},
		{option: optionSSHProfile, value: "", wantCause: "the value is neither operator nor isolated"},

		{option: optionConnectParallel, value: "1"},
		{option: optionConnectParallel, value: "8"},
		{option: optionConnectParallel, value: "64"},
		{option: optionConnectParallel, value: "0", wantCause: "the value is not a whole number from 1 to 64"},
		{option: optionConnectParallel, value: "65", wantCause: "the value is not a whole number from 1 to 64"},
		{option: optionConnectParallel, value: "-1", wantCause: "the value is not a whole number from 1 to 64"},
		{option: optionConnectParallel, value: "+8", wantCause: "the value is not a whole number from 1 to 64"},
		{option: optionConnectParallel, value: "8.0", wantCause: "the value is not a whole number from 1 to 64"},
		{option: optionConnectParallel, value: "0x10", wantCause: "the value is not a whole number from 1 to 64"},
		{option: optionConnectParallel, value: "eight", wantCause: "the value is not a whole number from 1 to 64"},
		{option: optionConnectParallel, value: " 8", wantCause: "the value is not a whole number from 1 to 64"},
		{option: optionConnectParallel, value: "99999999999999999999", wantCause: "the value is not a whole number from 1 to 64"},
		{option: optionConnectParallel, value: "", wantCause: "the value is not a whole number from 1 to 64"},

		{option: optionLockWait, value: "30s"},
		{option: optionLockWait, value: "2h"},
		{option: optionLockWait, value: "5", wantCause: "the number 5 has no unit; write 5s, for example"},
		{option: optionLockWait, value: "0s", wantCause: "the duration is zero"},

		{option: optionConfig, value: "deploy/app.yaml"},
		{option: optionEnvironment, value: "staging"},
		{option: optionLogFile, value: "/var/tmp/run.jsonl"},
	}
	for _, tt := range tests {
		t.Run(tt.option+"_"+label(tt.value), func(t *testing.T) {
			for _, args := range [][]string{
				{"probe", "--" + tt.option, tt.value},
				{"probe", "--" + tt.option + "=" + tt.value},
				{"--" + tt.option, tt.value, "probe"},
			} {
				ln, err := scan(args, probeCommands())
				if tt.wantCause == "" {
					if err != nil {
						t.Errorf("scan(%q): got error %v, want none", args, err)
					} else if got := ln.given[tt.option]; !slices.Equal(got, []string{tt.value}) {
						t.Errorf("value of --%s: got %q, want %q", tt.option, got, tt.value)
					}
					continue
				}
				if err == nil {
					t.Errorf("scan(%q): got no error, want one", args)
					continue
				}
				if err.Code != "usage.invalid_value" || err.Class != exit.Usage {
					t.Errorf("error of scan(%q): got the code %q and the class %d, want usage.invalid_value and 2", args, err.Code, err.Class)
				}
				if !strings.Contains(err.Message, "--"+tt.option) {
					t.Errorf("message: got %q, want it to name --%s", err.Message, tt.option)
				}
				if !strings.Contains(err.Cause, tt.wantCause) {
					t.Errorf("cause: got %q, want it to contain %q", err.Cause, tt.wantCause)
				}
			}
		})
	}
}

// Spec: CLI-009
func TestScan_TimeoutOfZeroOrLess(t *testing.T) {
	tests := []struct {
		name      string
		value     string
		wantCause string
	}{
		{name: "zero_seconds", value: "0s", wantCause: "the duration is zero"},
		{name: "zero_milliseconds", value: "0ms", wantCause: "the duration is zero"},
		{name: "zero_in_two_pairs", value: "0h0m", wantCause: "the duration is zero"},
		{name: "zero_without_a_unit", value: "0", wantCause: "the number 0 has no unit"},
		{name: "less_than_zero", value: "-5s", wantCause: `the character "-" is not allowed`},
		{name: "one_millisecond", value: "1ms"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := scan([]string{"probe", "--timeout", tt.value}, probeCommands())
			if tt.wantCause == "" {
				if err != nil {
					t.Errorf("--timeout %s: got error %v, want none", tt.value, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("--timeout %s: got no error, want a usage error", tt.value)
			}
			if err.Class != exit.Usage || err.Code != "usage.invalid_value" {
				t.Errorf("error: got the class %d and the code %q, want 2 and usage.invalid_value", err.Class, err.Code)
			}
			if !strings.Contains(err.Cause, tt.wantCause) {
				t.Errorf("cause: got %q, want it to contain %q", err.Cause, tt.wantCause)
			}
		})
	}
}

// Spec: CLI-001
// Spec: CLI-006
func FuzzScan(f *testing.F) {
	for _, seed := range []string{
		"", "probe", "probe --services web --services worker", "probe --servers=web-1,,db-1 --servers -db-1",
		"--timeout 10m probe --timeout 600s", "probe --timeout 0s", "probe --connect-timeout 5m1ms",
		"probe --connect-parallel 64 --ssh-profile isolated", "probe --lock-wait 1h30m -vv", "probe --output",
		"probe --connect-parallel=", "probe --ssh-profile ci", "probe -yq", "probe -- --servers web-1", "probe -h",
		"prob", "--servers", "probe --timeout=1m30s --log-file run.jsonl --config app.yaml --environment staging",
	} {
		f.Add(seed)
	}
	codes := []exit.Code{
		"usage.unknown_command", "usage.unknown_option", "usage.invalid_value",
		"usage.missing_command", "usage.unexpected_argument",
		"usage.option_not_applicable", "usage.conflicting_options",
	}
	f.Fuzz(func(t *testing.T, commandLine string) {
		args := strings.Fields(commandLine)
		ln, err := scan(args, probeCommands())
		if err != nil {
			if err.Class != exit.Usage || !slices.Contains(codes, err.Code) {
				t.Errorf("error of scan(%q): got the class %d and the code %q, want a usage error", args, err.Class, err.Code)
			}
			return
		}
		if ln.command == nil {
			t.Fatalf("scan(%q): got neither a command nor an error, want one of them", args)
		}
		for _, opt := range globalOptions() {
			values := ln.given[opt.name]
			switch opt.kind {
			case kindValue:
				for _, value := range values {
					if value != values[0] {
						t.Errorf("values of --%s in %q: got %q, want one value", opt.name, args, values)
					}
					if opt.check != nil && opt.check(value) != "" {
						t.Errorf("value of --%s in %q: got %q accepted, want it rejected: %s", opt.name, args, value, opt.check(value))
					}
				}
			case kindList:
				var want []string
				if len(values) > 0 {
					want = strings.Split(strings.Join(values, ","), ",")
				}
				if got := ln.list(opt.name); !slices.Equal(got, want) {
					t.Errorf("list of --%s in %q: got %q, want %q", opt.name, args, got, want)
				}
			case kindSwitch, kindCounter:
				for _, value := range values {
					if value != "" {
						t.Errorf("value of --%s in %q: got %q, want none", opt.name, args, value)
					}
				}
			}
		}
	})
}
