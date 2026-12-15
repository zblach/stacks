package lint

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/zblach/stacks/internal/config"
	"github.com/zblach/stacks/internal/facts"
	"github.com/zblach/stacks/internal/monitor"
	"github.com/zblach/stacks/internal/workspace"
	"go.yaml.in/yaml/v3"
)

// The model is what CEL rules see: plain maps, lists, strings, bools and int64s.
//
//	service.name, service.stack
//	service.spec      the service as written (labels as a sorted map, $$ unescaped),
//	                  for rules about what's in the file
//	service.env       [{key, value, set}] from the file, list or map form
//	service.image     {ref, tag, semver, pinned, digest, interpolated, has_tag, last}
//	service.networks  {names, attached, internal}
//	service.ports     [{published, target, protocol, reason}] (resolved)
//	service.auth      {exempt, native}; service.x is the raw x-stacks block
//	service.traefik   {enabled, network, routers, services, middlewares}
//	service.watch     {present, watch, tag_include, digest, ...}
//	service.tile      {present, group, name, server, container, href, site_monitor, ...}
//	stack.name, stack.services (names), stack.x
//	workspace.middlewares, workspace.homepage, workspace.services
//	service.monitor   {probed, urls, skip, uncovered, reachable, dozzle_url,
//	                  healthcheck: {present, reason, http_path}}
//	workspace.monitor {enabled, writer, output, stale, problems, target, target_networks, logs_url, probes}
//	config.require    [{name, kind}]

// Model is the evaluated input for one workspace.
type Model struct {
	Vars         map[string]string // config vars, for fix templates and rules
	Workspace    map[string]any
	Config       map[string]any
	Stacks       []*StackModel
	Integrations map[string]bool
}

// StackModel is one stack's input.
type StackModel struct {
	Stack    *workspace.Stack
	Value    map[string]any
	Services []*ServiceModel
}

// ServiceModel is one service's input.
type ServiceModel struct {
	Name  string
	Value map[string]any
}

var semverTag = regexp.MustCompile(`^v?[0-9]+\.[0-9]+`)
var tagRe = regexp.MustCompile(`:([^:/]+)$`)

// BuildModel turns a workspace and its facts into rule input.
func BuildModel(w *workspace.Workspace, f *facts.Facts, cfg *config.Config, hp *facts.HomepageConfig) *Model {
	req := cfg.Requirements()
	m := &Model{
		Config:       map[string]any{"require": reqList(req)},
		Vars:         vars(cfg),
		Integrations: detectedIntegrations(w, f, cfg, hp),
	}

	kinds := map[string]int{}
	mws := map[string]any{}
	for ref, mw := range f.Middlewares {
		kinds[mw.Kind]++
		mws[ref] = map[string]any{
			"ref": ref, "name": mw.Ref.Name, "kind": mw.Kind, "stack": mw.Stack, "service": mw.Service,
			"address": mw.Address, "response_headers": strList(mw.ResponseHeaders), "chain": refList(mw.Chain),
		}
	}
	// A kind requirement nothing in the workspace defines can't be met: the rules
	// that use it are off, and the engine says so once.
	var unmet []any
	for _, r := range req {
		if r.Kind != "" && kinds[r.Kind] == 0 {
			unmet = append(unmet, r.String())
		}
	}
	var allSvc []any
	for _, s := range f.Services {
		allSvc = append(allSvc, s.Stack+"/"+s.Name)
	}
	// Stacks that failed to load contribute no facts, so anything that points
	// into them looks dangling. Reference rules stand down while this is non-empty.
	var unloaded []string
	for _, st := range w.Stacks {
		if st.Resolved == nil {
			unloaded = append(unloaded, st.Name)
		}
	}
	m.Workspace = map[string]any{
		"unloaded":      strList(unloaded),
		"middlewares":   mws,
		"homepage":      map[string]any{"available": hp.Available, "servers": strList(hp.Servers), "groups": strList(hp.Groups)},
		"services":      allSvc,
		"require_unmet": unmet,
	}

	var tnets []string
	for _, st := range w.Stacks {
		if st.Source == nil || st.Source.Node("services") == nil {
			continue
		}
		sm := &StackModel{Stack: st}
		top := decode(st.Source.Node())
		topNets, _ := top["networks"].(map[string]any)
		sm.Value = map[string]any{
			"name": st.Name, "services": strList(st.ServiceOrder), "x": orEmpty(top["x-stacks"]),
			"enabled": st.Enabled(), "partial": st.Partial,
		}
		for _, name := range st.ServiceOrder {
			spec := decode(st.Source.Node("services", name))
			sv := map[string]any{"name": name, "stack": st.Name}
			normalizeLabels(spec)
			sv["spec"] = spec
			sv["env"] = envList(st.Source.Node("services", name, "environment"))
			sv["image"] = imageModel(str(spec["image"]))
			sv["networks"] = networkModel(spec, topNets)
			ss := st.ServiceSettings[name]
			sv["x"] = orEmpty(spec["x-stacks"])
			sv["auth"] = map[string]any{"exempt": ss.Auth.Exempt, "native": ss.Auth.Native}
			fs := f.Service(st.Name, name)
			sv["ports"] = portList(fs)
			sv["traefik"] = traefikModel(f, fs, req, ss)
			sv["watch"] = watchModel(fs)
			sv["tile"] = tileModel(fs)
			cn := ""
			if fs != nil {
				cn = fs.ContainerName
			}
			sv["container_name"] = cn
			labels := spec["labels"].(map[string]any)
			sv["rule_hosts"] = ruleHosts(labels)
			host := str(spec["container_name"])
			if host == "" {
				host = name
			}
			if p := firstPort(labels); p != "" {
				host += ":" + p
			}
			sv["internal_url"] = "http://" + host
			if n := labels["traefik.docker.network"]; n != nil && !contains(tnets, n.(string)) {
				tnets = append(tnets, n.(string))
			}
			sm.Services = append(sm.Services, &ServiceModel{Name: name, Value: sv})
		}
		m.Stacks = append(m.Stacks, sm)
	}
	sort.Strings(tnets)
	m.Workspace["traefik_networks"] = strList(tnets)

	// Cross-stack indexes for workspace rules: who claims which name.
	containers, routers, rules := index{}, index{}, index{}
	var gated []string
	for _, s := range f.Services {
		at := s.Stack + "/" + s.Name
		if s.ContainerName != "" {
			containers.add(s.ContainerName, at)
		}
		if s.Traefik == nil || !s.Traefik.Enabled {
			continue
		}
		for _, r := range s.Traefik.Routers {
			routers.add(r.Name, at)
			if r.Rule != "" && r.Priority == 0 {
				rules.add(strings.Join(strings.Fields(r.Rule), " "), at+" router "+r.Name)
			}
			if len(r.Middlewares) > 0 {
				gated = append(gated, r.Hosts...)
			}
		}
	}
	sort.Strings(gated)
	m.Workspace["container_names"] = containers.value()
	m.Workspace["router_names"] = routers.value()
	m.Workspace["rules"] = rules.value()
	m.Workspace["gated_hosts"] = strList(gated)
	var known []string
	for n := range facts.Names(w, f) {
		known = append(known, n)
	}
	sort.Strings(known)
	m.Workspace["names"] = strList(known)
	edges := map[string][]any{}
	for _, e := range facts.Edges(w, f) {
		if !e.Exact {
			edges[e.From] = append(edges[e.From], map[string]any{"to": e.To, "via": e.Via, "kind": e.Kind})
		}
	}
	for _, st := range m.Stacks {
		for _, sv := range st.Services {
			sv.Value["url_hosts"] = orList(edges[st.Stack.Name+"/"+sv.Name])
			norm := map[string]any{}
			if fs := f.Service(st.Stack.Name, sv.Name); fs != nil && fs.Traefik != nil {
				for _, r := range fs.Traefik.Routers {
					norm[r.Name] = strings.Join(strings.Fields(r.Rule), " ")
				}
			}
			sv.Value["rule_keys"] = norm
		}
	}
	addMonitor(m, monitor.Build(w, f, cfg))
	return m
}

// addMonitor exposes the monitor plan: workspace.monitor and service.monitor.
func addMonitor(m *Model, p *monitor.Plan) {
	stale, err := p.Stale()
	if err != nil {
		stale = "unreadable (" + err.Error() + ")"
	}
	target, nets := "", []any{}
	if p.Target != nil {
		target, nets = p.Target.Stack+"/"+p.Target.Service, strList(p.Target.Networks)
	}
	m.Workspace["monitor"] = map[string]any{
		"enabled": p.Enabled, "writer": p.Writer, "output": p.Output, "stale": stale,
		"problems": strList(p.Problems), "target": target, "target_networks": nets,
		"logs_url": p.LogsURL, "probes": int64(len(p.Probes)),
	}
	m.Integrations["monitor"] = p.Enabled
	m.Integrations["dozzle"] = p.Dozzle
	for _, st := range m.Stacks {
		for _, sv := range st.Services {
			ss := p.Services[st.Stack.Name+"/"+sv.Name]
			if ss == nil {
				ss = &monitor.ServiceStatus{Reachable: true, Healthcheck: true}
			}
			var urls []string
			for _, pr := range ss.Probes {
				urls = append(urls, pr.URL)
			}
			sv.Value["monitor"] = map[string]any{
				"probed": len(ss.Probes) > 0, "urls": strList(urls), "skip": ss.Skip, "uncovered": ss.Uncovered,
				"reachable": ss.Reachable, "dozzle_url": ss.DozzleURL,
				"healthcheck": map[string]any{"present": ss.Healthcheck, "reason": ss.HealthcheckReason, "http_path": ss.HealthcheckPath},
			}
		}
	}
}

// index maps a claimed name to every claimant, in order.
type index map[string][]string

func (ix index) add(k, v string) {
	for _, x := range ix[k] {
		if x == v {
			return
		}
	}
	ix[k] = append(ix[k], v)
}

func (ix index) value() map[string]any {
	out := map[string]any{}
	for k, v := range ix {
		out[k] = strList(v)
	}
	return out
}

var routerRuleKey = regexp.MustCompile(`^traefik\.http\.routers\.[^.]+\.rule$`)
var lbPortKey = regexp.MustCompile(`^traefik\.http\.services\.[^.]+\.loadbalancer\.server\.port$`)
var hostTick = regexp.MustCompile("Host\\(`([^`]+)`\\)")

// ruleHosts: Host(`x`) names from router rules as written, lowercased, by label key order.
func ruleHosts(labels map[string]any) []any {
	keys := make([]string, 0, len(labels))
	for k := range labels {
		if routerRuleKey.MatchString(k) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	out := []any{}
	for _, k := range keys {
		for _, m := range hostTick.FindAllStringSubmatch(str(labels[k]), -1) {
			out = append(out, strings.ToLower(m[1]))
		}
	}
	return out
}

func firstPort(labels map[string]any) string {
	keys := make([]string, 0)
	for k := range labels {
		if lbPortKey.MatchString(k) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	if len(keys) == 0 {
		return ""
	}
	return str(labels[keys[0]])
}

func reqList(rs []config.Requirement) []any {
	out := []any{}
	for _, r := range rs {
		out = append(out, map[string]any{"name": r.Name, "kind": r.Kind, "label": r.String()})
	}
	return out
}

func decode(n *yaml.Node) map[string]any {
	if n == nil {
		return map[string]any{}
	}
	var v any
	if n.Decode(&v) != nil {
		return map[string]any{}
	}
	m, _ := plain(v).(map[string]any)
	if m == nil {
		m = map[string]any{}
	}
	return m
}

// plain makes yaml.v3 output CEL-friendly: string keys, int64 numbers.
func plain(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, e := range t {
			t[k] = plain(e)
		}
		return t
	case map[any]any:
		m := make(map[string]any, len(t))
		for k, e := range t {
			m[fmt.Sprint(k)] = plain(e)
		}
		return m
	case []any:
		for i, e := range t {
			t[i] = plain(e)
		}
		return t
	case int:
		return int64(t)
	case float32:
		return float64(t)
	}
	return v
}

func str(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	default:
		return fmt.Sprint(t)
	}
}

func orEmpty(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

func strList(ss []string) []any {
	out := make([]any, 0, len(ss))
	for _, s := range ss {
		out = append(out, s)
	}
	return out
}

func refList(rs []facts.Ref) []any {
	out := make([]any, 0, len(rs))
	for _, r := range rs {
		out = append(out, r.String())
	}
	return out
}

// normalizeLabels: list form becomes a map, values become strings, $$ becomes $
// (Compose's escaping, which the lint view undoes, as bash's unescape.yq did).
func normalizeLabels(spec map[string]any) {
	raw, ok := spec["labels"]
	if !ok {
		spec["labels"] = map[string]any{}
		return
	}
	out := map[string]any{}
	switch t := raw.(type) {
	case []any:
		for _, e := range t {
			k, v, _ := strings.Cut(str(e), "=")
			out[k] = v
		}
	case map[string]any:
		for k, v := range t {
			out[k] = str(v)
		}
	}
	for k, v := range out {
		out[k] = strings.ReplaceAll(v.(string), "$$", "$")
	}
	spec["labels"] = out
}

// envList: [{key, value, set}] in file order. "KEY" alone (list) or KEY: (map) is set=false.
func envList(n *yaml.Node) []any {
	out := []any{}
	if n == nil {
		return out
	}
	switch n.Kind {
	case yaml.SequenceNode:
		for _, item := range n.Content {
			k, v, set := strings.Cut(item.Value, "=")
			out = append(out, map[string]any{"key": k, "value": v, "set": set})
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			v := n.Content[i+1]
			set := !(v.Tag == "!!null")
			out = append(out, map[string]any{"key": n.Content[i].Value, "value": v.Value, "set": set})
		}
	}
	return out
}

func imageModel(img string) map[string]any {
	noDigest, _, _ := strings.Cut(img, "@")
	tag := "latest"
	if m := tagRe.FindStringSubmatch(noDigest); m != nil {
		tag = m[1]
	}
	last := img[strings.LastIndex(img, "/")+1:]
	hasTag := strings.Contains(last, ":")
	lastTag := last
	if i := strings.Index(last, ":"); i >= 0 {
		lastTag = last[i+1:]
	}
	return map[string]any{
		"ref": img, "present": img != "",
		"tag":          tag, // wud's view: digest stripped, "latest" when absent
		"semver":       semverTag.MatchString(tag),
		"last":         last,
		"has_tag":      hasTag,
		"last_tag":     lastTag, // security's view: text after the first ':' of the last path segment
		"digest":       strings.Contains(img, "@sha256:"),
		"interpolated": strings.Contains(img, "$"),
	}
}

// networkModel: names as written (default when none), plus the docker names they
// map to (networks.<n>.name), and which are internal.
func networkModel(spec map[string]any, top map[string]any) map[string]any {
	var nets []string
	switch t := spec["networks"].(type) {
	case []any:
		for _, n := range t {
			nets = append(nets, str(n))
		}
	case map[string]any:
		for n := range t {
			nets = append(nets, n)
		}
		sort.Strings(nets)
	default:
		nets = []string{"default"}
	}
	names := map[string]bool{}
	var internal, open []string
	for _, n := range nets {
		names[n] = true
		def, _ := top[n].(map[string]any)
		if alias := str(def["name"]); alias != "" {
			names[alias] = true
		}
		if b, _ := def["internal"].(bool); b {
			internal = append(internal, n)
		} else {
			open = append(open, n)
		}
	}
	all := make([]string, 0, len(names))
	for n := range names {
		all = append(all, n)
	}
	sort.Strings(all)
	return map[string]any{"keys": strList(nets), "names": strList(all), "internal": strList(internal), "open": strList(open)}
}

func portList(fs *facts.Service) []any {
	out := []any{}
	if fs == nil {
		return out
	}
	for _, p := range fs.Ports {
		out = append(out, map[string]any{"published": p.Published, "target": int64(p.Target), "protocol": p.Protocol, "reason": p.Reason})
	}
	return out
}

// traefikModel adds what rules need beyond the parsed labels: each router's middlewares
// expanded through chains, and whether it satisfies config.require.
func traefikModel(f *facts.Facts, fs *facts.Service, req []config.Requirement, ss workspace.ServiceSettings) map[string]any {
	out := map[string]any{"enabled": false, "network": "", "routers": []any{}, "services": []any{}, "middlewares": []any{}, "present": false}
	if fs == nil || fs.Traefik == nil {
		return out
	}
	t := fs.Traefik
	out["present"], out["enabled"], out["network"] = true, t.Enabled, t.Network
	var routers []any
	for _, r := range t.Routers {
		exp := f.Expand(r.Middlewares)
		var kinds []string
		for _, ref := range exp {
			if mw := f.Middlewares[ref.String()]; mw != nil {
				kinds = append(kinds, mw.Kind)
			}
		}
		var missing, add []string
		for _, q := range req {
			if !satisfies(q, exp, kinds) {
				missing = append(missing, q.String())
				if ref := requirementRef(f, q); ref != "" {
					add = append(add, ref)
				}
			}
		}
		ra := ss.Routers[r.Name]
		routers = append(routers, map[string]any{
			"name": r.Name, "rule": r.Rule, "hosts": strList(r.Hosts), "entrypoints": strList(r.EntryPoints),
			"middlewares": refList(r.Middlewares), "expanded": refList(exp), "kinds": strList(kinds),
			"service": r.Service, "service_inferred": r.ServiceInferred,
			"missing": strList(missing), "satisfied": len(missing) == 0,
			"missing_refs": strList(add), // what a fix adds: names, and kinds that only one middleware has
			"auth":         map[string]any{"exempt": ra.Exempt, "native": ra.Native},
			"pos_label":    "traefik.http.routers." + r.Name + ".rule",
		})
	}
	var svcs []any
	for _, s := range t.Services {
		svcs = append(svcs, map[string]any{"name": s.Name, "port": s.Port})
	}
	var mws []any
	for _, mw := range t.Middlewares {
		mws = append(mws, map[string]any{"name": mw.Ref.Name, "ref": mw.Ref.String(), "kind": mw.Kind,
			"address": mw.Address, "response_headers": strList(mw.ResponseHeaders)})
	}
	out["routers"], out["services"], out["middlewares"] = orList(routers), orList(svcs), orList(mws)
	return out
}

func orList(l []any) []any {
	if l == nil {
		return []any{}
	}
	return l
}

func satisfies(q config.Requirement, exp []facts.Ref, kinds []string) bool {
	if q.Name != "" {
		want := facts.ParseRef(q.Name)
		for _, r := range exp {
			// A name without @provider matches any provider: config names it as it's known.
			if r.Name == want.Name && (r.Provider == want.Provider || !strings.Contains(q.Name, "@")) {
				return true
			}
		}
		return false
	}
	for _, k := range kinds {
		if strings.EqualFold(k, q.Kind) {
			return true
		}
	}
	return false
}

func watchModel(fs *facts.Service) map[string]any {
	out := map[string]any{"present": false, "watch": false, "watch_set": false, "tag_include": "", "has_tag_include": false, "digest": false}
	if fs == nil || fs.Watch == nil {
		return out
	}
	w := fs.Watch
	out["present"], out["watch"], out["watch_set"], out["digest"] = true, w.Watch, w.WatchSet, w.Digest
	out["tag_include"] = w.TagInclude
	return out
}

func tileModel(fs *facts.Service) map[string]any {
	out := map[string]any{"present": false}
	for _, k := range []string{"group", "name", "icon", "description", "href", "site_monitor", "server", "container"} {
		out[k] = ""
	}
	if fs == nil || fs.Tile == nil {
		return out
	}
	t := fs.Tile
	out["present"] = true
	out["group"], out["name"], out["icon"], out["description"] = t.Group, t.Name, t.Icon, t.Description
	out["href"], out["site_monitor"], out["server"], out["container"] = t.Href, t.SiteMonitor, t.Server, t.Container
	return out
}

// requirementRef is the middleware reference that satisfies q: its name, or for a
// kind, the one middleware of that kind ("" when none or several could).
func requirementRef(f *facts.Facts, q config.Requirement) string {
	if q.Name != "" {
		return q.Name
	}
	found := ""
	for ref, mw := range f.Middlewares {
		if mw.Kind != q.Kind {
			continue
		}
		if found != "" {
			return ""
		}
		found = ref
	}
	return found
}
