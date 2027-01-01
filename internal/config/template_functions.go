package config

import (
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"text/template"
)

// functions returns the functions of a template beside the comparison and
// logic functions of the template language (CFG-020). Each depends on its
// arguments and on the environment variables that it names, and on nothing
// else.
func (r *rendering) functions() template.FuncMap {
	return template.FuncMap{
		"env": func(name string) (string, error) {
			value, set, err := r.variable(name)
			if err == nil && !set {
				err = failure("the variable " + name + " is not set")
			}
			return value, err
		},
		"envOr": func(name, fallback string) (string, error) {
			value, set, err := r.variable(name)
			if err == nil && !set {
				value = fallback
			}
			return value, err
		},
		"hasEnv": func(name string) (bool, error) {
			r.stop.Lock()
			defer r.stop.Unlock()
			if r.stopped != nil {
				return false, r.stopped
			}
			_, set := r.lookup(name)
			return set, nil
		},
		"default": func(fallback, value any) any {
			if isBlank(value) {
				return fallback
			}
			return value
		},
		"required": func(message string, value any) (any, error) {
			if isBlank(value) {
				if message == "" {
					message = "a required value is empty"
				}
				return nil, failure(message)
			}
			return value, nil
		},
		"lower":      strings.ToLower,
		"upper":      strings.ToUpper,
		"trim":       strings.TrimSpace,
		"trimPrefix": func(prefix, s string) string { return strings.TrimPrefix(s, prefix) },
		"trimSuffix": func(suffix, s string) string { return strings.TrimSuffix(s, suffix) },
		"hasPrefix":  func(prefix, s string) bool { return strings.HasPrefix(s, prefix) },
		"hasSuffix":  func(suffix, s string) bool { return strings.HasSuffix(s, suffix) },
		"contains":   func(part, s string) bool { return strings.Contains(s, part) },
		"replace":    func(old, replacement, s string) string { return strings.ReplaceAll(s, old, replacement) },
		"split": func(separator, s string) []any {
			if s == "" {
				return []any{}
			}
			var parts []any
			for part := range strings.SplitSeq(s, separator) {
				parts = append(parts, part)
			}
			return parts
		},
		"join": func(separator string, list []any) (string, error) {
			parts := make([]string, 0, len(list))
			for _, entry := range list {
				if _, isList := entry.([]any); isList || entry == nil {
					return "", failure("join takes a list of strings, numbers and booleans")
				}
				parts = append(parts, fmt.Sprint(entry))
			}
			return strings.Join(parts, separator), nil
		},
		"quote":  quoteJSON,
		"toJson": toJSON,
		"list":   func(values ...any) []any { return append([]any{}, values...) },
		"first": func(list []any) (any, error) {
			if len(list) == 0 {
				return nil, failure("first needs a list with at least one entry, and the list is empty")
			}
			return list[0], nil
		},
		"last": func(list []any) (any, error) {
			if len(list) == 0 {
				return nil, failure("last needs a list with at least one entry, and the list is empty")
			}
			return list[len(list)-1], nil
		},
		"has": func(value any, list []any) bool {
			return slices.ContainsFunc(list, func(entry any) bool { return reflect.DeepEqual(entry, value) })
		},
		"uniq":   unique,
		"sort":   sorted,
		"printf": formatted,
	}
}

// isBlank reports whether a value is an empty string or an empty list. The
// template receives no data, and the absent value counts as empty.
func isBlank(value any) bool {
	switch v := value.(type) {
	case nil:
		return true
	case string:
		return v == ""
	case []any:
		return len(v) == 0
	}
	return false
}

// unique returns a list without duplicates.
func unique(list []any) []any {
	kept := []any{}
	seen := map[any]bool{}
	for _, entry := range list {
		if _, isList := entry.([]any); isList {
			if !slices.ContainsFunc(kept, func(other any) bool { return reflect.DeepEqual(other, entry) }) {
				kept = append(kept, entry)
			}
			continue
		}
		if !seen[entry] {
			seen[entry] = true
			kept = append(kept, entry)
		}
	}
	return kept
}

// sorted returns a list of strings in ascending order of their bytes.
func sorted(list []any) ([]any, error) {
	texts := make([]string, 0, len(list))
	for _, entry := range list {
		text, isText := entry.(string)
		if !isText {
			return nil, failure("sort takes a list of strings")
		}
		texts = append(texts, text)
	}
	slices.Sort(texts)
	result := make([]any, 0, len(texts))
	for _, text := range texts {
		result = append(result, text)
	}
	return result, nil
}

// formatted is the function printf of the template language without the
// verb %p, which gives the address of a list in the memory of the process:
// another one in every run.
func formatted(format string, args ...any) (string, error) {
	for rest := format; ; {
		at := strings.IndexByte(rest, '%')
		if at < 0 {
			return fmt.Sprintf(format, args...), nil
		}
		rest = strings.TrimLeft(rest[at+1:], "+-# 0123456789.*[]")
		if strings.HasPrefix(rest, "p") {
			return "", failure("printf does not take the verb %p")
		}
		// The verb is one character, which can be a second "%".
		if rest != "" {
			rest = rest[1:]
		}
	}
}

// toJSON returns a value as JSON, which is YAML in flow style.
func toJSON(value any) (string, error) {
	switch v := value.(type) {
	case string:
		return quoteJSON(v), nil
	case bool:
		return strconv.FormatBool(v), nil
	case int, int32:
		return fmt.Sprint(v), nil
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), nil
	case []any:
		parts := make([]string, 0, len(v))
		for _, entry := range v {
			text, err := toJSON(entry)
			if err != nil {
				return "", err
			}
			parts = append(parts, text)
		}
		return "[" + strings.Join(parts, ",") + "]", nil
	}
	return "", failure("toJson takes a string, a boolean, a number or a list")
}

// quoteJSON returns a text as a JSON string. Every such string is a
// double-quoted scalar of YAML with the same content: each character that
// YAML does not accept as it stands, or reads as a line break, is escaped.
func quoteJSON(text string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, c := range text {
		switch {
		case c == '"' || c == '\\':
			b.WriteByte('\\')
			b.WriteRune(c)
		case c == '\n':
			b.WriteString(`\n`)
		case c == '\t':
			b.WriteString(`\t`)
		case c == '\r':
			b.WriteString(`\r`)
		case c < ' ', c >= 0x7f && c < 0xa0, c == 0x2028, c == 0x2029, c == 0xfeff, c == 0xfffe, c == 0xffff:
			fmt.Fprintf(&b, `\u%04x`, c)
		default:
			b.WriteRune(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}
