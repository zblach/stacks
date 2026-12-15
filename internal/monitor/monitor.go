// Package monitor derives uptime-monitor endpoints from a workspace's facts, so no
// compose file carries monitor labels: every routed service gets a probe on its
// internal URL, x-stacks.monitor overrides or skips it, and a writer (Gatus first)
// renders the lot into one generated file beside the monitor's hand-written config.
package monitor

import (
	"bytes"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/zblach/stacks/internal/config"
	"github.com/zblach/stacks/internal/facts"
	"github.com/zblach/stacks/internal/workspace"
)

// Probe is one endpoint to monitor, independent of the monitor that runs it.
type Probe struct {
	Stack      string   `json:"stack"`
	Service    string   `json:"service"`
	Name       string   `json:"name"`
	Group      string   `json:"group"`
	Kind       string   `json:"kind"` // http | tcp | docker (http to a socket proxy)
	URL        string   `json:"url"`
	Interval   string   `json:"interval,omitempty"`
	Conditions []string `json:"conditions"`
	Container  string   `json:"container"`
	LogsURL    string   `json:"logs_url,omitempty"`
}

// ServiceStatus is what the monitor rules need to know about one service.
type ServiceStatus struct {
	Probes []*Probe
	// Skip is the x-stacks.monitor.skip reason.
	Skip string
	// Uncovered says why a service that serves something got no probe.
	Uncovered string
	// Reachable: the monitor shares a network with the service. Meaningless
	// without a detected monitor service.
	Reachable bool
	// Healthcheck: a compose healthcheck is declared and not disabled.
	Healthcheck       bool
	HealthcheckReason string // x-stacks.monitor.healthcheck
	HealthcheckPath   string // URL path of an HTTP healthcheck, when one can be read
	// DozzleURL is the dev.dozzle.url the service should carry, empty when none.
	DozzleURL string
}

// Target is the monitor service found in the workspace.
type Target struct {
	Stack, Service string
	Networks       []string // resolved network names
}

// Plan is the whole derivation: what would be written, where, and why.
type Plan struct {
	Enabled bool
	Writer  string
	Output  string // absolute; empty when it can't be inferred
	Target  *Target
	LogsURL string // template with {container}; empty: no logs links
	Probes  []*Probe
	// Services by "stack/service", for enabled stacks only.
	Services map[string]*ServiceStatus
	// Problems with the setup itself: a config path that's a file, no output.
	Problems []string
	// Dozzle runs in the workspace (or logs labels are forced on); DozzleURL is
	// filled for routed services when it does.
	Dozzle bool
	// DockerURL is a Docker socket proxy in the monitor's own stack, on a network
	// the monitor joins: services with no HTTP or TCP probe are watched through
	// Docker's view of them (running, and healthy when they declare a
	// healthcheck). Empty when there is none.
	DockerURL string

	cfg config.Monitor
}

// Writer renders probes in one monitor's format.
type Writer interface {
	// Detect finds the monitor's service and its config directory output.
	Detect(w *workspace.Workspace) (t *Target, output string, problems []string)
	Render(p *Plan) ([]byte, error)
}

// Writers are the compiled-in output formats.
var Writers = map[string]Writer{"gatus": gatus{}}

// Build derives the plan. It never touches the disk except to read nothing; Stale
// compares against the output file.
func Build(w *workspace.Workspace, f *facts.Facts, cfg *config.Config) *Plan {
	mc := cfg.Monitor
	p := &Plan{Services: map[string]*ServiceStatus{}, cfg: mc}

	writer := mc.Writer
	var detected *Target
	var output string
	var problems []string
	if writer != "none" {
		names := []string{writer}
		if writer == "" {
			names = []string{"gatus"}
		}
		for _, n := range names {
			t, out, probs := Writers[n].Detect(w)
			if t != nil || writer != "" {
				writer, detected, output, problems = n, t, out, probs
				break
			}
		}
	}
	p.Enabled = writer != "" && writer != "none"
	p.Writer = writer
	p.Target = detected
	if mc.Output != "" {
		output = config.Expand(mc.Output)
		if !filepath.IsAbs(output) {
			output = filepath.Join(w.Root, output)
		}
	}
	p.Output = output
	if p.Enabled {
		p.Problems = problems
		if p.Output == "" {
			p.Problems = append(p.Problems, "no output file: set monitor.output, or mount the "+writer+" config directory")
		}
	}

	if detected != nil {
		p.DockerURL = dockerProxy(w, detected)
	}

	dozzleHost := dozzle(w, f)
	p.LogsURL = mc.Logs.URL
	if p.LogsURL == "" && dozzleHost != "" {
		p.LogsURL = "https://" + dozzleHost + "/show?name={container}"
	}
	p.Dozzle = dozzleHost != ""
	if mc.Logs.Labels != nil {
		p.Dozzle = *mc.Logs.Labels
	}

	conds := mc.Conditions
	if len(conds) == 0 {
		conds = []string{"[STATUS] < 400"}
	}
	for _, st := range w.Stacks {
		if st.Resolved == nil || !st.Enabled() {
			continue
		}
		for _, name := range st.ServiceOrder {
			sc, ok := st.Resolved.Services[name]
			if !ok {
				continue
			}
			fs := f.Service(st.Name, name)
			set := st.ServiceSettings[name].Monitor
			ss := &ServiceStatus{Skip: set.Skip, HealthcheckReason: set.Healthcheck}
			p.Services[st.Name+"/"+name] = ss
			hcPort := ""
			if hc := sc.HealthCheck; hc != nil && !hc.Disable && len(hc.Test) > 0 && hc.Test[0] != "NONE" {
				ss.Healthcheck = true
				hcPort, ss.HealthcheckPath = healthcheckURL(hc.Test)
			}
			if p.Dozzle {
				if h := publicHost(fs); h != "" {
					ss.DozzleURL = "https://" + h
				}
			}
			ss.Reachable = detected == nil || shares(networksOf(st.Resolved, sc), detected.Networks)
			if set.Skip != "" {
				continue
			}
			container := sc.ContainerName
			if container == "" {
				container = st.Resolved.Name + "-" + name + "-1"
			}
			host := container
			group := firstNonEmpty(set.Group, st.Name)
			logs := ""
			if p.LogsURL != "" {
				logs = strings.ReplaceAll(p.LogsURL, "{container}", url.QueryEscape(container))
			}
			mk := func(kind, u, nameSuffix string, cs []string) *Probe {
				// The kind is in the name, so the dashboard says what a green dot
				// means: (http) the app answered, (docker) Docker calls it healthy.
				if nameSuffix == "" {
					nameSuffix = " (" + kind + ")"
				}
				return &Probe{Stack: st.Name, Service: name, Name: firstNonEmpty(set.Name, name) + nameSuffix,
					Group: group, Kind: kind, URL: u, Interval: firstNonEmpty(set.Interval, mc.Interval),
					Conditions: cs, Container: container, LogsURL: logs}
			}
			httpConds := connected(conds)
			if len(set.Conditions) > 0 {
				httpConds = connected(set.Conditions)
			}
			routed := fs != nil && fs.Traefik != nil && fs.Traefik.Enabled && len(fs.Traefik.Routers) > 0
			switch port := firstNonEmpty(set.Port, routerPort(fs)); {
			case set.URL != "":
				ss.Probes = append(ss.Probes, mk(kindOf(set.URL), set.URL, "", httpConds))
			case port != "":
				path := set.Path
				if path == "" && (hcPort == "" || hcPort == port) {
					path = ss.HealthcheckPath
				}
				if path == "" {
					path = knownPath(sc.Image)
				}
				cs := httpConds
				if path != "/" && len(mc.Conditions) == 0 && len(set.Conditions) == 0 {
					// A health route answers 200 or it's unwell. Only the / fallback
					// keeps < 400: many apps redirect / to their login page.
					cs = connected([]string{"[STATUS] == 200"})
				}
				ss.Probes = append(ss.Probes, mk("http", "http://"+host+":"+port+path, "", cs))
			case routed:
				ss.Uncovered = "routed, but no loadbalancer port says where it listens; set x-stacks.monitor.port or the router's loadbalancer.server.port"
			}
			for _, tp := range set.TCP {
				suffix := " (tcp/" + tp + ")"
				ss.Probes = append(ss.Probes, mk("tcp", "tcp://"+host+":"+tp, suffix, []string{"[CONNECTED] == true"}))
			}
			// Docker health rides along with every probe: HTTP red + docker green
			// means the app runs but its web side is broken; both red, it's down.
			if ss.Uncovered == "" && p.DockerURL != "" {
				if len(ss.Probes) == 0 {
					ss.Reachable = true // asked of Docker, not of the container
				}
				ss.Probes = append(ss.Probes, mk("docker", dockerProbeURL(p.DockerURL, container), "", dockerConds(ss.Healthcheck)))
			}
			if len(ss.Probes) == 0 && ss.Uncovered == "" && fs != nil {
				for _, pp := range fs.Ports {
					if pp.Reason != "" {
						ss.Uncovered = "publishes port " + pp.Published + " (" + pp.Reason + ") with no probe; add x-stacks.monitor.tcp, or x-stacks.monitor.skip with a reason"
						break
					}
				}
			}
			p.Probes = append(p.Probes, ss.Probes...)
		}
	}
	sort.SliceStable(p.Probes, func(i, j int) bool {
		if p.Probes[i].Group != p.Probes[j].Group {
			return p.Probes[i].Group < p.Probes[j].Group
		}
		return p.Probes[i].Name < p.Probes[j].Name
	})
	return p
}

// Render is the generated file's content.
func (p *Plan) Render() ([]byte, error) {
	if !p.Enabled {
		return nil, errors.New("monitor is off: no monitor.writer and no Gatus service found")
	}
	return Writers[p.Writer].Render(p)
}

// Stale says why the output file doesn't match what would be generated; "" when
// it does.
func (p *Plan) Stale() (string, error) {
	if !p.Enabled || p.Output == "" {
		return "", nil
	}
	want, err := p.Render()
	if err != nil {
		return "", err
	}
	have, err := os.ReadFile(p.Output)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return "missing", nil
	case err != nil:
		return "", err
	case !bytes.Equal(have, want):
		return "out of date", nil
	}
	return "", nil
}

// Write writes the output when it changed, and reports whether it did.
func (p *Plan) Write() (bool, error) {
	why, err := p.Stale()
	if err != nil || why == "" {
		return false, err
	}
	data, err := p.Render()
	if err != nil {
		return false, err
	}
	if err := os.MkdirAll(filepath.Dir(p.Output), 0o755); err != nil {
		return false, err
	}
	return true, os.WriteFile(p.Output, data, 0o644)
}

// routerPort is the load-balancer port behind the service's first router with a
// host, or its only load-balancer.
func routerPort(fs *facts.Service) string {
	if fs == nil || fs.Traefik == nil || !fs.Traefik.Enabled {
		return ""
	}
	t := fs.Traefik
	for _, r := range t.Routers {
		for _, lb := range t.Services {
			if lb.Name == r.Service && lb.Port != "" {
				return lb.Port
			}
		}
	}
	for _, lb := range t.Services {
		if lb.Port != "" {
			return lb.Port
		}
	}
	return ""
}

// publicHost is the first literal Host() of the service's routers.
func publicHost(fs *facts.Service) string {
	if fs == nil || fs.Traefik == nil || !fs.Traefik.Enabled {
		return ""
	}
	for _, r := range fs.Traefik.Routers {
		for _, h := range r.Hosts {
			if h != "" && !strings.Contains(h, "$") {
				return h
			}
		}
	}
	return ""
}

// PublicHostOf reads the first literal Host() from raw labels, for fix, which works
// on a file before it's loaded.
func PublicHostOf(labels map[string]string) string {
	keys := make([]string, 0, len(labels))
	for k := range labels {
		l := strings.ToLower(k)
		if strings.HasPrefix(l, "traefik.http.routers.") && strings.HasSuffix(l, ".rule") {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		for _, h := range facts.HostsOf(labels[k]) {
			if !strings.Contains(h, "$") {
				return h
			}
		}
	}
	return ""
}

// knownPaths are unauthenticated health routes for images whose compose
// healthcheck is an exec subcommand, so there's no HTTP path to read from it.
// Dozzle behind forward-proxy auth answers / with an error but /healthcheck
// (what `/dozzle healthcheck` calls) with 200.
var knownPaths = []struct {
	image *regexp.Regexp
	path  string
}{
	{dozzleImage, "/healthcheck"},
}

// knownPath is the health route for a known image, else /.
func knownPath(image string) string {
	for _, k := range knownPaths {
		if k.image.MatchString(image) {
			return k.path
		}
	}
	return "/"
}

var dozzleImage = regexp.MustCompile(`(^|/)amir20/dozzle(:|@|$)`)

// dozzle is the public host of a Dozzle service in an enabled stack, or "".
func dozzle(w *workspace.Workspace, f *facts.Facts) string {
	for _, st := range w.Stacks {
		if st.Resolved == nil || !st.Enabled() {
			continue
		}
		for _, name := range st.ServiceOrder {
			sc, ok := st.Resolved.Services[name]
			if ok && dozzleImage.MatchString(sc.Image) {
				if h := publicHost(f.Service(st.Name, name)); h != "" {
					return h
				}
			}
		}
	}
	return ""
}

// networksOf lists the real network names a service joins.
func networksOf(proj *types.Project, sc types.ServiceConfig) []string {
	if sc.NetworkMode != "" {
		return nil // host or container: no shared bridge to resolve names on
	}
	var out []string
	for key := range sc.Networks {
		name := proj.Name + "_" + key
		if n, ok := proj.Networks[key]; ok && n.Name != "" {
			name = n.Name
		}
		out = append(out, name)
	}
	if len(sc.Networks) == 0 {
		out = append(out, proj.Name+"_default")
	}
	sort.Strings(out)
	return out
}

func shares(a, b []string) bool {
	for _, x := range a {
		for _, y := range b {
			if x == y {
				return true
			}
		}
	}
	return false
}

var hcURL = regexp.MustCompile(`https?://(?:localhost|127\.0\.0\.1|0\.0\.0\.0|\[::1\])(?::(\d+))?(/[^\s'"\\]*)?`)
var hcPyConn = regexp.MustCompile(`HTTPS?Connection\(\s*['"](?:localhost|127\.0\.0\.1|0\.0\.0\.0)['"]\s*,\s*(?:port\s*=\s*)?(\d+)`)
var hcPyReq = regexp.MustCompile(`request\(\s*['"][A-Z]+['"]\s*,\s*['"](/[^'"]*)['"]`)

// healthcheckURL reads the port and path an HTTP healthcheck hits on localhost:
// curl/wget URLs, or Python's http.client. Empty when it can't tell.
func healthcheckURL(test []string) (port, path string) {
	cmd := strings.Join(test, " ")
	if m := hcURL.FindStringSubmatch(cmd); m != nil {
		port, path = m[1], m[2]
		if port == "" {
			port = "80"
		}
		if path == "" {
			path = "/"
		}
		return port, path
	}
	if c := hcPyConn.FindStringSubmatch(cmd); c != nil {
		if r := hcPyReq.FindStringSubmatch(cmd); r != nil {
			return c[1], r[1]
		}
	}
	return "", ""
}

func kindOf(u string) string {
	if strings.HasPrefix(u, "tcp://") {
		return "tcp"
	}
	return "http"
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

// connected puts [CONNECTED] == true in front of HTTP conditions that don't test
// it. Gatus reports a failed request (DNS, refused, timeout) as [STATUS] 0, and
// 0 < 400 passes: without it, a dead container shows healthy.
func connected(conds []string) []string {
	for _, c := range conds {
		if strings.Contains(c, "[CONNECTED]") {
			return conds
		}
	}
	return append([]string{"[CONNECTED] == true"}, conds...)
}

var socketProxyImage = regexp.MustCompile(`(^|/)docker-socket-proxy(:|@|$)`)

// dockerProxy finds a Docker socket proxy in the monitor's stack that shares a
// network with it, and returns its API base URL.
func dockerProxy(w *workspace.Workspace, t *Target) string {
	st := w.Get(t.Stack)
	if st == nil || st.Resolved == nil {
		return ""
	}
	for _, name := range st.ServiceOrder {
		sc, ok := st.Resolved.Services[name]
		if !ok || name == t.Service || !socketProxyImage.MatchString(sc.Image) {
			continue
		}
		if !shares(networksOf(st.Resolved, sc), t.Networks) {
			continue
		}
		host := sc.ContainerName
		if host == "" {
			host = st.Resolved.Name + "-" + name + "-1"
		}
		return "http://" + host + ":2375"
	}
	return ""
}

// dockerProbeURL lists one container by exact name. The list, not inspect: it
// carries State and Status ("Up 2 hours (healthy)") but no environment, so the
// monitor never reads a container's secrets.
func dockerProbeURL(base, container string) string {
	f := `{"name":["^/?` + regexp.QuoteMeta(container) + `$"]}`
	return base + "/containers/json?all=true&filters=" + url.QueryEscape(f)
}

// dockerConds: the container exists (an empty list has no [0], so the State
// condition fails), runs, and with a healthcheck is healthy. The name filter is
// anchored, so the list never holds more than one. "(unhealthy)" doesn't match
// *(healthy)*, and "(health: starting)" doesn't either.
func dockerConds(healthcheck bool) []string {
	cs := []string{"[STATUS] == 200", "[BODY][0].State == running"}
	if healthcheck {
		cs = append(cs, "[BODY][0].Status == pat(*(healthy)*)")
	}
	return cs
}
