package ingress

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/duration"
	"github.com/brmnl/starshift/internal/size"
)

// Config holds the settings of the shared ingress that a configuration
// expresses (docs/spec/06-ingress.md, ING-010), as far as this version
// applies them. A configuration without the key ingress expresses none,
// and a new ingress is then created with the defaults (ING-012).
type Config struct {
	// Declared states that the configuration has the key ingress.
	Declared bool
	// Image is the value of ingress.image, or empty where the image
	// follows the supported line.
	Image string
	// Publish, Bind, HTTPPort, HTTPSPort and HTTP3 are the settings of
	// the published ports. Bind is "public", "loopback" or a list of
	// addresses separated by commas.
	Publish   bool
	Bind      string
	HTTPPort  int
	HTTPSPort int
	HTTP3     bool
	// StopTimeout is the stop timeout of the ingress container, and
	// MemLimit its memory limit in bytes, or zero.
	StopTimeout time.Duration
	MemLimit    int64
	// LogLevel is the level of the messages of the ingress itself.
	LogLevel string
	// LogMaxSize and LogMaxFiles are the settings of the log driver.
	LogMaxSize  int64
	LogMaxFiles int
	// AccessLog is the setting ingress.access_log (TLS-028).
	AccessLog bool
}

// Defaults returns the settings of an ingress that a configuration
// without the key ingress creates.
func Defaults() Config {
	return Config{
		Publish: true, Bind: "public", HTTPPort: 80, HTTPSPort: 443, HTTP3: true,
		StopTimeout: 30 * time.Second, LogLevel: "info", LogMaxSize: 20 << 20, LogMaxFiles: 5, AccessLog: true,
	}
}

// The keys under ingress that this version does not apply, each with the
// value that it has by default and with the requirement that owns it. A
// configuration that gives one of them another value is refused.
func unapplied() [][3]string {
	return [][3]string{
		{"stream_close_delay", "0s", "ING-034: the delay before upgraded connections are closed"},
		{"health_host", "", "ING-028: the health-check host name"},
		{"global_options", "", "ING-013: operator-defined global options"},
		{"snippets", "", "ING-013: operator-defined snippets"},
		{"acme", "", "TLS-004: the settings of the issuer"},
		{"trusted_proxies", "", "TLS-018: trusted proxies"},
		{"timeouts.read_header", "1m", "TLS-024: the timeouts for clients"},
		{"timeouts.read_body_idle", "1m", "TLS-024: the timeouts for clients"},
		{"timeouts.write_idle", "1m", "TLS-024: the timeouts for clients"},
		{"timeouts.idle", "5m", "TLS-024: the timeouts for clients"},
		{"max_header_size", "16KiB", "TLS-024: the limit of the request headers"},
		{"metrics.enabled", "false", "TLS-031: metrics"},
	}
}

// at returns the value below a path of keys of a map, or nil.
func at(node *config.Node, path string) *config.Node {
	for _, key := range strings.Split(path, ".") {
		if node == nil || node.Kind != config.KindMap {
			return nil
		}
		entry, found := node.Entry(key)
		if !found {
			return nil
		}
		node = entry.Value
	}
	return node
}

// ConfigOf reads the settings of the shared ingress from the effective
// configuration of an environment. unsupported names every key that the
// configuration sets and that this version does not apply, each with its
// requirement: a command refuses such a configuration before any change.
func ConfigOf(document *config.Node) (settings Config, unsupported []string, err error) {
	settings = Defaults()
	held := at(document, "ingress")
	if held == nil || held.Kind != config.KindMap {
		return settings, nil, nil
	}
	settings.Declared = true
	for _, key := range unapplied() {
		value := at(held, key[0])
		set := value != nil && (len(value.Items) > 0 || len(value.Entries) > 0 || (value.Kind == config.KindScalar && value.Text != "" && value.Text != key[1]))
		if set {
			unsupported = append(unsupported, "ingress."+key[0]+" ("+key[2]+")")
		}
	}
	word := func(key string) string {
		if value := at(held, key); value != nil && value.Kind == config.KindScalar {
			return value.Text
		}
		return ""
	}
	fail := func(key string, cause error) {
		if err == nil {
			err = fmt.Errorf("ingress.%s: %w", key, cause)
		}
	}
	flag := func(key string, target *bool) {
		switch word(key) {
		case "true":
			*target = true
		case "false":
			*target = false
		}
	}
	number := func(key string, target *int) {
		if text := word(key); text != "" {
			n, parseErr := strconv.Atoi(text)
			if parseErr != nil {
				fail(key, parseErr)
				return
			}
			*target = n
		}
	}
	settings.Image = word("image")
	flag("publish", &settings.Publish)
	flag("access_log", &settings.AccessLog)
	settings.HTTP3 = settings.Publish
	flag("http3", &settings.HTTP3)
	number("http_port", &settings.HTTPPort)
	number("https_port", &settings.HTTPSPort)
	number("log_max_files", &settings.LogMaxFiles)
	switch bind := at(held, "bind"); {
	case bind == nil:
	case bind.Kind == config.KindScalar:
		settings.Bind = bind.Text
	default:
		var addresses []string
		for _, item := range bind.Items {
			if item != nil && item.Kind == config.KindScalar {
				addresses = append(addresses, item.Text)
			}
		}
		settings.Bind = strings.Join(addresses, ",")
	}
	if text := word("stop_timeout"); text != "" {
		d, parseErr := duration.Parse(text)
		if parseErr != nil {
			fail("stop_timeout", parseErr)
		}
		settings.StopTimeout = d
	}
	bytesOf := func(key string, target *int64) {
		if text := word(key); text != "" {
			bytes, parseErr := size.Parse(text)
			if parseErr != nil {
				fail(key, parseErr)
			}
			*target = bytes
		}
	}
	bytesOf("mem_limit", &settings.MemLimit)
	bytesOf("log_max_size", &settings.LogMaxSize)
	if level := word("log_level"); level != "" {
		settings.LogLevel = level
	}
	return settings, unsupported, err
}
