package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

const (
	// goProxy is the module proxy of Go, which states the release time of
	// a version of a module.
	goProxy = "https://proxy.golang.org"
	// proxyTimeout bounds one question to the proxy.
	proxyTimeout = 30 * time.Second
	// minimumAge is the age that a release of Caddy has before an update to
	// it is merged without a person (gate G3 of DST-044).
	minimumAge = 72 * time.Hour
)

// releaseTime asks the module proxy for the time of a version of Caddy,
// as the file .info of the version states it.
func releaseTime(ctx context.Context, client *http.Client, proxy, version string) (time.Time, error) {
	escaped, err := escapeModulePath(caddyModule)
	if err != nil {
		return time.Time{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, proxyTimeout)
	defer cancel()
	url := strings.TrimSuffix(proxy, "/") + "/" + escaped + "/@v/v" + version + ".info"
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil) //nolint:gosec // The proxy is a constant or an argument of the workflow, and the version is checked as a version of a release.
	if err != nil {
		return time.Time{}, err
	}
	response, err := client.Do(request) //nolint:gosec // As above.
	if err != nil {
		return time.Time{}, fmt.Errorf("ask the module proxy: %w", err)
	}
	defer response.Body.Close() //nolint:errcheck // The body is read to its end or the answer is refused.
	if response.StatusCode != http.StatusOK {
		return time.Time{}, fmt.Errorf("the module proxy answered %s for %s", response.Status, url)
	}
	var info struct {
		Version string    `json:"Version"`
		Time    time.Time `json:"Time"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<16)).Decode(&info); err != nil {
		return time.Time{}, fmt.Errorf("the answer of the module proxy for %s: %w", url, err)
	}
	if info.Version != "v"+version || info.Time.IsZero() {
		return time.Time{}, fmt.Errorf("the module proxy answered the version %q and the time %s for v%s", info.Version, info.Time, version)
	}
	return info.Time.UTC(), nil
}

// escapeModulePath writes a module path as the module proxy names it: every
// upper-case letter as "!" and the letter in lower case.
func escapeModulePath(module string) (string, error) {
	var b strings.Builder
	for _, r := range module {
		switch {
		case r == '!' || r > unicode.MaxASCII:
			return "", fmt.Errorf("the module path %q holds a character that the proxy protocol does not allow", module)
		case unicode.IsUpper(r):
			b.WriteByte('!')
			b.WriteRune(unicode.ToLower(r))
		default:
			b.WriteRune(r)
		}
	}
	return b.String(), nil
}

// runInputs prints the values of the build that follow from the inputs of
// the image in the working tree: the Caddy version, the version of the switch
// module, the version label, and the release time of the Caddy version as
// SOURCE_DATE_EPOCH and as the time label.
func runInputs(ctx context.Context, out io.Writer, repo, proxy string) error {
	if err := refuseOption(repo); err != nil {
		return err
	}
	content, err := os.ReadFile(filepath.Join(repo, moduleFile)) //nolint:gosec // The path is an argument of the workflow that runs the command.
	if err != nil {
		return err
	}
	caddy, err := caddyVersion(content)
	if err != nil {
		return fmt.Errorf("%s: %w", moduleFile, err)
	}
	if content, err = os.ReadFile(filepath.Join(repo, versionFile)); err != nil { //nolint:gosec // As above.
		return err
	}
	module, _, err := switchModuleVersion(content)
	if err != nil {
		return fmt.Errorf("%s: %w", versionFile, err)
	}
	released, err := releaseTime(ctx, http.DefaultClient, proxy, caddy)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "caddy=%s\nmodule=%s\nversion=%s-%s\nsource-date-epoch=%d\ncreated=%s\n",
		caddy, module, caddy, module, released.Unix(), released.Format(time.RFC3339))
	return err
}

// runAge checks gate G3 of DST-044: when a change raises the Caddy version
// of the module file, the new version was released at least minimumAge
// before now, as the module proxy states it. A change that leaves the Caddy
// version as it is passes.
func runAge(ctx context.Context, out io.Writer, repo, base, head, proxy string, now time.Time) error {
	if base == "" || head == "" {
		return errors.New("-base and -head are needed")
	}
	for _, argument := range []string{repo, base, head} {
		if err := refuseOption(argument); err != nil {
			return err
		}
	}
	read := func(revision string) (string, error) {
		content, err := git(ctx, repo, "show", revision+":"+moduleFile)
		if err != nil {
			return "", err
		}
		return caddyVersion(content)
	}
	before, err := read(base)
	if err != nil {
		return err
	}
	after, err := read(head)
	if err != nil {
		return err
	}
	if before == after {
		_, err = fmt.Fprintf(out, "The change keeps Caddy %s.\n", after)
		return err
	}
	released, err := releaseTime(ctx, http.DefaultClient, proxy, after)
	if err != nil {
		return err
	}
	age := now.Sub(released)
	if age < minimumAge {
		return fmt.Errorf("left to a person: Caddy %s was released at %s, %s ago, less than the %s that an automatic update waits", after, released.Format(time.RFC3339), age.Round(time.Minute), minimumAge)
	}
	_, err = fmt.Fprintf(out, "Caddy %s was released at %s, %s ago.\n", after, released.Format(time.RFC3339), age.Round(time.Minute))
	return err
}
