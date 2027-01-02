//go:build integration

package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/testserver"
)

// The tests of this file follow the repair that status names for a
// container that inherited a reserved label from its image (OPR-004), up to
// a service that answers and a status without the problem. The container is
// one that an older version created: the version of these tests refuses an
// image with such a label (SEC-022), so the fixture places it.

// olderContainer puts a container of an image with further labels in the
// place of a container of a service. It imitates a version of starshift
// that did not look at the labels of an image: that version created the
// container with the same properties and the same labels of its own, and
// wrote its identifier and the digest of the image into its records. The
// fixture therefore creates a container with the properties of the one that
// this version created, under the same name and on the same volumes and
// networks, from an image that holds the same files and the further labels,
// and replaces the identifier and the digest in the state directory.
//
// The hash of the definition stays that of the image without the labels; it
// plays no part in what is tested. It returns the name of the container.
func olderContainer(ctx context.Context, t *testing.T, server *testserver.Server, service, image string) string {
	t.Helper()
	name := strings.TrimSpace(server.Docker(ctx, t, "container", "ls", "--filter", "label=dev.starshift.project=shop", "--filter", "label=dev.starshift.service="+service, "--format", "{{.Names}}"))
	if name == "" || strings.Contains(name, "\n") {
		t.Fatalf("container of %s: got %q, want one running container", service, name)
	}
	var found []struct {
		ID     string `json:"Id"`
		Config struct {
			Image       string
			Cmd         []string
			Env         []string
			Hostname    string
			Labels      map[string]string
			StopTimeout *int
		}
		HostConfig struct {
			Init          *bool
			RestartPolicy struct{ Name string }
			NetworkMode   string
		}
		Mounts          []struct{ Type, Name, Destination string }
		NetworkSettings struct {
			Networks map[string]struct{ Aliases []string }
		}
	}
	if err := json.Unmarshal([]byte(server.Docker(ctx, t, "container", "inspect", name)), &found); err != nil || len(found) != 1 {
		t.Fatalf("container %s: got error %v, want its description", name, err)
	}
	old := found[0]
	server.Docker(ctx, t, "image", "pull", "--quiet", image)
	arguments := []string{"container", "create", "--name", name, "--hostname", old.Config.Hostname, "--restart", old.HostConfig.RestartPolicy.Name}
	for key, value := range old.Config.Labels {
		if strings.HasPrefix(key, "dev.starshift.") {
			arguments = append(arguments, "--label", key+"="+value)
		}
	}
	for _, variable := range old.Config.Env {
		arguments = append(arguments, "--env", variable)
	}
	if old.Config.StopTimeout != nil {
		arguments = append(arguments, "--stop-timeout", strconv.Itoa(*old.Config.StopTimeout))
	}
	if old.HostConfig.Init != nil && *old.HostConfig.Init {
		arguments = append(arguments, "--init")
	}
	for _, mount := range old.Mounts {
		if mount.Type != "volume" {
			t.Fatalf("mounts of %s: got the type %s, want volumes only", name, mount.Type)
		}
		// An anonymous volume belongs to its container: the image declares
		// its path, and the engine creates another one for this container.
		if strings.Contains(server.Docker(ctx, t, "volume", "inspect", "--format", "{{json .Labels}}", mount.Name), "com.docker.volume.anonymous") {
			continue
		}
		arguments = append(arguments, "--mount", "type=volume,source="+mount.Name+",target="+mount.Destination)
	}
	var networks []string
	for network := range old.NetworkSettings.Networks {
		networks = append(networks, network)
	}
	slices.Sort(networks)
	// aliases returns the options that give the container its aliases on a
	// network, without the short identifier that Docker adds itself.
	aliases := func(option, network string) []string {
		var options []string
		for _, alias := range old.NetworkSettings.Networks[network].Aliases {
			if !strings.HasPrefix(old.ID, alias) {
				options = append(options, option, alias)
			}
		}
		return options
	}
	arguments = append(append(arguments, "--network", networks[0]), aliases("--network-alias", networks[0])...)
	arguments = append(append(arguments, image), old.Config.Cmd...)
	server.Docker(ctx, t, "container", "rm", "--force", name)
	created := strings.TrimSpace(server.Docker(ctx, t, arguments...))
	for _, network := range networks[1:] {
		server.Docker(ctx, t, slices.Concat([]string{"network", "connect"}, aliases("--alias", network), []string{network, name})...)
	}
	server.Docker(ctx, t, "container", "start", name)
	_, before, _ := strings.Cut(old.Config.Image, "@")
	_, after, _ := strings.Cut(image, "@")
	server.Exec(ctx, t, "find", "/var/lib/starshift", "-type", "f", "-name", "*.json", "-exec", "sed", "-i",
		"-e", "s/"+old.ID+"/"+created+"/g", "-e", "s/"+before+"/"+after+"/g", "{}", "+")
	return name
}

// The commands of a repair, as a person copies them from the text.
var (
	shownDocker = regexp.MustCompile(`docker container (stop(?: -t [0-9]+)?|rm) [a-zA-Z0-9_.-]+`)
	shownRemove = regexp.MustCompile(`starshift remove --services [a-z0-9-]+ --servers [a-z0-9-]+`)
	shownDeploy = regexp.MustCompile(`starshift deploy\b`)
	// shownEntry is an entry that a repair adds to the configuration.
	shownEntry = regexp.MustCompile(`\{source: [0-9a-f]{64}, target: "/extra", external: true\}`)
)

// problemsOf returns the problems of the kind "inherited label" that status
// reports for a service. This version does not observe everything of a
// stateful service and of a route, so status ends with the exit class 5
// where the server holds one.
func problemsOf(t *testing.T, s *site, service string) (problems []statusProblem, got result) {
	t.Helper()
	got = s.run(invocation{args: []string{"status", "--servers", "web1", "--output", "json"}, clock: true})
	var document struct {
		Problems []statusProblem `json:"problems"`
	}
	if err := json.Unmarshal([]byte(got.stdout), &document); err != nil {
		t.Fatalf("status: got the exit class %d, error %v and %s, want its document", got.class, err, got.stderr)
	}
	for _, problem := range document.Problems {
		if strings.Contains(problem.Next, "starshift service start") {
			t.Errorf("problem %+v: got the command service start, which does not exist, want it absent", problem)
		}
		if problem.Kind == problemInheritedLabel && problem.Service != nil && *problem.Service == service {
			problems = append(problems, problem)
		}
	}
	return problems, got
}

// follow runs the commands that a repair shows, in the order in which it
// shows them, and returns what it ran. between is called after a container
// was removed by hand, and deploy makes the deployment.
func follow(ctx context.Context, t *testing.T, server *testserver.Server, s *site, next string, between, deploy func()) string {
	t.Helper()
	type step struct {
		at      int
		command string
	}
	var steps []step
	for _, form := range []*regexp.Regexp{shownDocker, shownRemove, shownDeploy} {
		for _, at := range form.FindAllStringIndex(next, -1) {
			steps = append(steps, step{at: at[0], command: next[at[0]:at[1]]})
		}
	}
	slices.SortFunc(steps, func(a, b step) int { return a.at - b.at })
	var ran []string
	for _, step := range steps {
		words := strings.Fields(step.command)
		ran = append(ran, strings.Join(words[:min(len(words), 3)], " "))
		switch {
		case words[0] == "docker":
			server.Docker(ctx, t, words[1:]...)
			if words[2] == "rm" && between != nil {
				between()
			}
		case words[1] == "remove":
			if got := s.run(invocation{args: append(words[1:], "--yes"), clock: true}); got.class != exit.Success { //nolint:contextcheck // An invocation has a context of its own.
				t.Fatalf("%s: got the exit class %d, want 0\n%s%s", step.command, got.class, got.stdout, got.stderr)
			}
		default:
			deploy()
		}
	}
	return strings.Join(ran, "; ")
}

// Every row of the repairs for a container with an inherited label, each
// followed to a service that answers: cases OPR-004-10 to OPR-004-13,
// OPR-004-15 and OPR-004-17.
//
// Spec: OPR-004, SEC-022, DAT-003, DAT-039
func TestIntegrationInheritedLabels(t *testing.T) {
	ctx := context.Background()
	project := startShop(ctx, t)
	server, registry := project.servers[0], project.registry
	// The first creation of db takes the lock of every server.
	for _, each := range project.servers {
		each.SetUp(ctx, t)
	}
	server.Docker(ctx, t, "volume", "create", "elsewhere")
	// kept describes the volumes of db and what each holds.
	kept := func(t *testing.T) string {
		t.Helper()
		mounts := strings.Fields(server.Docker(ctx, t, "container", "inspect", "--format", "{{range .Mounts}}{{.Name}}:{{.Destination}} {{end}}", "shop-default-db"))
		slices.Sort(mounts)
		var all strings.Builder
		for _, mount := range mounts {
			volume, target, _ := strings.Cut(mount, ":")
			all.WriteString(mount + " " + server.Docker(ctx, t, "volume", "inspect", "--format", "{{.CreatedAt}} {{json .Labels}}", volume) +
				server.Docker(ctx, t, "container", "exec", "shop-default-db", "/usr/bin/cat", target+"/first"))
		}
		return all.String()
	}
	tests := []struct {
		name    string
		service string
		labels  []string
		// ran is the repair in short, and says what its text states.
		ran  string
		says []string
		// volumes is the number of volumes of a stateful service. The
		// third is an anonymous one, which the image declares and no entry
		// of the configuration names.
		volumes int
	}{
		{"application_service_run", "web", []string{"dev.starshift.run=x"}, "docker container stop; docker container rm; starshift deploy", []string{"remove only this container and keep its volumes", "The service is down"}, 0},
		{"application_service_run_and_task", "web", []string{"dev.starshift.run=x", "dev.starshift.task=x"}, "starshift remove --services; starshift deploy", []string{"The service is down"}, 0},
		{"application_service_other_label", "web", []string{"dev.starshift.component=x"}, "starshift deploy", nil, 0},
		{"stateful_service_other_label", "db", []string{"dev.starshift.component=x"}, "starshift remove --services; starshift deploy", []string{"keeps its volumes", "mounts the same volumes"}, 2},
		{"stateful_service_run", "db", []string{"dev.starshift.run=x"}, "docker container stop; docker container rm; starshift remove --services; starshift deploy", []string{"remove only this container and keep its volumes", "keeps its volumes"}, 2},
		{"stateful_service_with_an_anonymous_volume", "db", []string{"dev.starshift.component=x"}, "docker container stop; docker container rm; starshift remove --services; starshift deploy", []string{"remove only this container and keep its volumes", "no entry names it"}, 3},
	}
	for at, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			round := strconv.Itoa(at)
			// The images without the labels, and the same images with them.
			registry.Publish(ctx, t, "shop/data", "clean"+round, "LABEL data="+round)
			registry.Publish(ctx, t, "shop/app", "clean"+round, "LABEL build=clean"+round)
			repository := map[string]string{"web": "shop/app", "db": "shop/data"}[test.service]
			var declared []string
			if test.volumes == 3 {
				declared = []string{"VOLUME /extra"}
			}
			digest := registry.Publish(ctx, t, repository, "labelled"+round, append(declared, "LABEL round="+round+" "+strings.Join(test.labels, " "))...)
			stateful := test.service == "db"
			found, settled := exit.ProblemsFound, exit.Success
			if stateful {
				found, settled = exit.Partial, exit.Partial
			}
			db := strings.Replace(project.statefulService("clean"+round, "one"), "volumes: [\"pgdata:/data\"]", "volumes:\n      - \"pgdata:/data\"\n      - {source: elsewhere, target: /external, external: true}", 1)
			db = strings.Replace(db, "exec /usr/bin/sleep", "test -e /external/first || echo external > /external/first; exec /usr/bin/sleep", 1)
			if test.volumes == 3 {
				db = strings.Replace(db, "exec /usr/bin/sleep", "test -e /extra/first || /usr/bin/cat /proc/sys/kernel/random/uuid > /extra/first; exec /usr/bin/sleep", 1)
			}
			// The image has no program date; what the volume holds is to be
			// told apart from what a new one would hold.
			db = strings.Replace(db, "date +%s%N", "/usr/bin/cat /proc/sys/kernel/random/uuid", 1)
			if !stateful {
				db = ""
			}
			s := project.site(t, deployShape{more: db})
			deploy := func() { //nolint:contextcheck // An invocation has a context of its own.
				if got := s.run(invocation{args: []string{"deploy", "--version", "clean" + round, "--yes"}, clock: true}); got.class != exit.Success {
					t.Fatalf("deploy: got the exit class %d, want 0\n%s%s", got.class, got.stdout, got.stderr)
				}
			}
			if stateful {
				// A deployment leaves the service of the row before as it
				// is, and this row has a definition of its own.
				if got := s.run(invocation{args: []string{"remove", "--services", "db", "--servers", "web1", "--yes"}, clock: true}); got.class != exit.Success { //nolint:contextcheck // An invocation has a context of its own.
					t.Fatalf("remove before the row: got the exit class %d, want 0\n%s%s", got.class, got.stdout, got.stderr)
				}
			}
			deploy()
			name := olderContainer(ctx, t, server, test.service, registry.Address+"/"+repository+"@"+digest)
			volumes := ""
			if stateful {
				// The container has written to its volumes when it has run
				// for a moment.
				server.Docker(ctx, t, "container", "exec", name, "/usr/bin/sleep", "2")
				if volumes = kept(t); strings.Count(volumes, "/first") != 0 || len(strings.Split(strings.TrimSpace(volumes), "\n")) != 2*test.volumes {
					t.Fatalf("volumes of db: got\n%s\nwant %d with a line of data each", volumes, test.volumes)
				}
			}

			problems, got := problemsOf(t, s, test.service) //nolint:contextcheck // An invocation has a context of its own.
			if len(problems) != 1 || got.class != found {
				t.Fatalf("status: got %d problems of the kind and the exit class %d, want one and %d\n%s", len(problems), got.class, found, got.stdout)
			}
			problem := problems[0]
			t.Logf("observed: %s\nnext: %s", problem.Observed, problem.Next)
			for _, label := range test.labels {
				key, _, _ := strings.Cut(label, "=")
				if !strings.Contains(problem.Observed, key) {
					t.Errorf("observed: got %q, want the label %s", problem.Observed, key)
				}
			}
			if !strings.Contains(problem.Observed, name) || !strings.Contains(problem.Observed, digest) {
				t.Errorf("observed: got %q, want the container %s and the image %s", problem.Observed, name, digest)
			}
			for _, says := range test.says {
				if !strings.Contains(problem.Next, says) {
					t.Errorf("next: got %q, want it to state %q", problem.Next, says)
				}
			}
			if strings.Contains(problem.Next, "--force") || strings.Contains(problem.Next, "--volumes") {
				t.Errorf("next: got %q, want no option that forces a removal or removes volumes", problem.Next)
			}
			// The image without the label is in the registry: the first step
			// of the repair is done. So is the entry that the repair adds to
			// the configuration.
			entry := shownEntry.FindString(problem.Next)
			if (entry != "") != (test.volumes == 3) {
				t.Fatalf("next: got %q, want an entry for an anonymous volume alone", problem.Next)
			}
			if entry != "" {
				// The image without the label declares the path as well. The
				// first deployment of the row did without it, because a
				// stateful service is not created from an image with a path
				// that no entry covers (DAT-030).
				registry.Publish(ctx, t, "shop/data", "clean"+round, "VOLUME /extra", "LABEL data="+round)
				project.rewrite(t, s, deployShape{more: strings.Replace(db, "target: /external, external: true}", "target: /external, external: true}\n      - "+entry, 1)})
			}
			if ran := follow(ctx, t, server, s, problem.Next, nil, deploy); ran != test.ran {
				t.Errorf("repair: got the commands %q, want %q", ran, test.ran)
			}

			if left, got := problemsOf(t, s, test.service); len(left) != 0 || got.class != settled { //nolint:contextcheck // An invocation has a context of its own.
				t.Errorf("status after the repair: got %v and the exit class %d, want no problem and %d\n%s", left, got.class, settled, got.stdout)
			}
			id := strings.TrimSpace(server.Docker(ctx, t, "container", "ls", "--filter", "label=dev.starshift.service="+test.service, "--format", "{{.ID}}"))
			if id == "" || strings.Contains(id, "\n") {
				t.Fatalf("containers of %s after the repair: got %q, want one that runs", test.service, id)
			}
			server.Docker(ctx, t, "container", "exec", id, "/usr/bin/true")
			if labels := server.Docker(ctx, t, "container", "inspect", "--format", "{{json .Config.Labels}}", id); strings.Contains(labels, `:"x"`) {
				t.Errorf("labels of the container after the repair: got %s, want none of %v", labels, test.labels)
			}
			if stateful {
				if got := kept(t); got != volumes {
					t.Errorf("volumes of db after the repair:\n got %s\nwant %s", got, volumes)
				}
			}
		})
	}
}

// An application service with a route whose container inherited a label,
// which only the Docker commands remove: the ingress still holds the route
// and the pointer file of the service then, and the next deployment makes
// the service answer over its route again (case OPR-004-16). It is a part
// of TestIntegrationIngress, which has the image of the ingress.
//
// Spec: OPR-004, SEC-022, ING-033
func (p *webProject) inheritedLabels(ctx context.Context, t *testing.T) {
	t.Helper()
	server := p.servers[0]
	s := p.site(t, webShape{})
	client := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	deploy := func() { //nolint:contextcheck // An invocation has a context of its own.
		if got := s.run(invocation{args: []string{"deploy", "--version", "v2", "--yes"}, clock: true, ingressRepository: p.registry.Address + "/starshift-ingress"}); got.class != exit.Success {
			t.Fatalf("deploy: got the exit class %d, want 0\n%s%s", got.class, got.stdout, got.stderr)
		}
	}
	answers := func(when string, want int) {
		if status, _, err := p.request(ctx, client, 0, webHost); err != nil || status != want {
			t.Errorf("request %s: got the status %d and error %v, want %d", when, status, err, want)
		}
	}
	for _, labels := range [][]string{{"dev.starshift.run=x"}, {"dev.starshift.run=x", "dev.starshift.task=x"}} {
		t.Run(strconv.Itoa(len(labels))+"_labels", func(t *testing.T) {
			deploy()
			name := p.registry.Name() + "-app:labelled" + strconv.Itoa(len(labels))
			arguments := []string{"build", "--quiet", "--tag", name}
			for _, label := range labels {
				arguments = append(arguments, "--label", label)
			}
			hostDocker(ctx, t, 5*time.Minute, append(arguments, "--", p.app)...)
			p.built = append(p.built, name)
			digest := p.registry.PublishLocal(ctx, t, name, "shop/app", "labelled"+strconv.Itoa(len(labels)))
			olderContainer(ctx, t, server, "web", p.registry.Address+"/shop/app@"+digest)
			problems, _ := problemsOf(t, s, "web") //nolint:contextcheck // An invocation has a context of its own.
			if len(problems) != 1 {
				t.Fatalf("status: got the problems %v, want one of web", problems)
			}
			t.Logf("observed: %s\nnext: %s", problems[0].Observed, problems[0].Next)
			if !strings.Contains(problems[0].Next, "The service is down from the stop of the container") || !strings.Contains(problems[0].Next, "its routes answer with the status 502") {
				t.Errorf("next: got %q, want it to state that the service is down until the deployment, and how its routes answer", problems[0].Next)
			}
			ran := follow(ctx, t, server, s, problems[0].Next, func() { answers("between the two steps", http.StatusBadGateway) }, deploy)
			if want := "docker container stop; docker container rm; starshift deploy"; ran != want {
				t.Errorf("repair: got the commands %q, want %q", ran, want)
			}
			answers("after the repair", http.StatusOK)
			if left, got := problemsOf(t, s, "web"); len(left) != 0 || got.class != exit.Partial { //nolint:contextcheck // An invocation has a context of its own.
				t.Errorf("status after the repair: got %v and the exit class %d, want no problem and 5\n%s", left, got.class, got.stdout)
			}
		})
	}
}
