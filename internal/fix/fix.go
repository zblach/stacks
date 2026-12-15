package fix

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/zblach/stacks/internal/yamledit"
	"go.yaml.in/yaml/v3"
)

// Options for Apply.
type Options struct {
	Stack string
	Style Style
	// Metadata is an optional provider that adds integration-specific labels or
	// other metadata. The core fix package only applies the returned metadata.
	Metadata MetadataProvider
	// Env is the stack's current .env, so a moved secret neither clobbers nor
	// duplicates a key. Values are compared, never printed.
	Env map[string]string
	// Labels returns labels a service should carry given its current ones (after
	// the other fixers ran), such as dev.dozzle.url from its router host. Set
	// whether or not the service was already routed. Nil: none.
	Labels func(current map[string]string) map[string]string
	// AskPort picks the container port that serves HTTP when the ports don't say
	// (options are container ports; "" means none). Nil: no question, no router.
	AskPort func(service string, options []string) (string, error)
}

// MetadataProvider describes optional Compose metadata for one image. A
// provider can inspect labels already present and return its own additions.
type MetadataProvider interface {
	Labels(image string, current map[string]string) (map[string]string, []string)
	CopyLabels(current map[string]string) map[string]string
}

// Result of Apply.
type Result struct {
	Data  []byte
	Env   map[string]string // keys to add to .env (secrets moved out of the file)
	Notes []string          // what changed, and what's left for a human
}

// Apply normalizes a Compose file and optionally delegates metadata to a provider.
func Apply(data []byte, o Options) (*Result, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("not a YAML map")
	}
	root := doc.Content[0]
	if hasAliases(root) {
		anchored := map[string]bool{}
		for i := 0; i+1 < len(root.Content); i += 2 {
			if k := root.Content[i].Value; strings.HasPrefix(k, "x-") && k != "x-stacks" && root.Content[i+1].Anchor != "" {
				anchored[k] = true
			}
		}
		root = explode(root)
		for k := range anchored {
			del(root, k) // only there to hold an anchor, now expanded where it was used
		}
	}
	_, svcs := get(root, "services")
	if svcs == nil || svcs.Kind != yaml.MappingNode || len(svcs.Content) == 0 {
		return nil, errors.New("no services")
	}
	r := &Result{Env: map[string]string{}}
	f := &fixer{o: o, root: root, svcs: svcs, res: r}

	if i := index(root, "version"); i >= 0 {
		root.Content = append(root.Content[:i], root.Content[i+2:]...)
		f.note("dropped the obsolete top-level version")
	}
	if _, n := get(root, "name"); n == nil || n.Value != o.Stack {
		setFirst(root, "name", scalar(o.Stack))
	}

	n := len(keys(svcs))
	done := map[string]bool{}
	for again := true; again; { // services a fixer adds (a socket proxy) get fixed too
		again = false
		for _, name := range keys(svcs) {
			if done[name] {
				continue
			}
			done[name], again = true, true
			_, svc := get(svcs, name)
			if svc.Kind != yaml.MappingNode {
				continue
			}
			normalizeLabels(svc)
			f.knobs(name, svc)
			f.containerName(name, svc, n)
			f.hardening(name, svc)
			f.secrets(name, svc)
			if err := f.socketProxy(name, svc); err != nil {
				return nil, err
			}
			if err := f.traefik(name, svc, n); err != nil {
				return nil, err
			}
			f.oidcHint(name, svc)
		}
	}
	if f.hardened {
		f.note("if a service fails to start with cap_drop: [ALL], add back what it needs with cap_add (often CHOWN, DAC_OVERRIDE, FOWNER, SETGID, SETUID)")
	}
	// Update tracking runs last, so a socket proxy added above can be included too.
	for _, name := range keys(svcs) {
		if _, svc := get(svcs, name); svc.Kind == yaml.MappingNode {
			normalizeLabels(svc)
			f.applyMetadata(name, svc)
			f.applyLabels(name, svc)
		}
	}
	blockStyle(root)
	out, err := yamledit.Render(root)
	if err != nil {
		return nil, err
	}
	r.Data = out
	return r, nil
}

type fixer struct {
	o        Options
	root     *yaml.Node
	svcs     *yaml.Node
	res      *Result
	hardened bool
}

func (f *fixer) note(format string, a ...any) {
	f.res.Notes = append(f.res.Notes, fmt.Sprintf(format, a...))
}

var knob = regexp.MustCompile(`\$\{[A-Za-z_][A-Za-z0-9_]*:?-([^}$]*)\}`)

// knobs flattens upstream's "${LD_HOST_PORT:-9090}" customization knobs to their
// defaults in container_name, image and volumes: here the file is the
// customization, so a knob is just one more place a value can hide.
func (f *fixer) knobs(name string, svc *yaml.Node) {
	var hit []string
	flat := func(n *yaml.Node, what string) {
		if n == nil || n.Kind != yaml.ScalarNode || !knob.MatchString(n.Value) {
			return
		}
		n.Value, n.Tag, n.Style = knob.ReplaceAllString(n.Value, "$1"), "!!str", 0
		if !contains(hit, what) {
			hit = append(hit, what)
		}
	}
	_, cn := get(svc, "container_name")
	flat(cn, "container_name")
	_, img := get(svc, "image")
	flat(img, "image")
	if _, vols := get(svc, "volumes"); vols != nil {
		for _, v := range vols.Content {
			flat(v, "volumes")
			if v.Kind == yaml.MappingNode {
				_, src := get(v, "source")
				flat(src, "volumes")
			}
		}
	}
	if _, ps := get(svc, "ports"); ps != nil {
		for _, p := range ps.Content {
			flat(p, "ports")
		}
	}
	if len(hit) > 0 {
		f.note("%s: ${VAR:-default} knobs set to their defaults in %s", name, strings.Join(hit, ", "))
	}
}

// containerName: fixed names, which integrations and Homepage may key on. One
// service gets the stack's name; several get stack-service.
func (f *fixer) containerName(name string, svc *yaml.Node, n int) {
	if _, cn := get(svc, "container_name"); cn != nil {
		return
	}
	v := f.o.Stack
	if n > 1 {
		v = f.o.Stack + "-" + name
	}
	setBefore(svc, "container_name", scalar(v), "image")
	f.note("%s: container_name %s", name, v)
}

// s6Image matches images whose entrypoint is s6-overlay's /init, which must run
// as PID 1: init: true puts tini there and the container dies with
// "s6-overlay-suexec: fatal: can only run as pid 1". linuxserver.io ships them all.
var s6Image = regexp.MustCompile(`(^|/)linuxserver/`)

// S6Image reports an s6-overlay image (see security/init-s6).
func S6Image(image string) bool { return s6Image.MatchString(image) }

// hardening: restart policy, init (except on s6-overlay images), every capability dropped, no setuid escalation.
// read_only is left alone: too many images need a writable root to guess.
func (f *fixer) hardening(name string, svc *yaml.Node) {
	var added []string
	if _, v := get(svc, "restart"); v == nil {
		setAfter(svc, "restart", scalar("unless-stopped"), "container_name", "image")
		added = append(added, "restart")
	}
	if _, v := get(svc, "init"); v == nil && !S6Image(imageOf(svc)) {
		setAfter(svc, "init", boolean(true), "container_name", "image", "restart")
		added = append(added, "init")
	}
	if _, v := get(svc, "cap_drop"); v == nil || !hasScalar(v, "ALL") {
		set(svc, "cap_drop", flowList("ALL"))
		added = append(added, "cap_drop: [ALL]")
	}
	if _, v := get(svc, "security_opt"); v == nil || !hasScalarPrefix(v, "no-new-privileges") {
		if v == nil {
			set(svc, "security_opt", flowList("no-new-privileges:true"))
		} else {
			v.Content = append(v.Content, scalar("no-new-privileges:true"))
		}
		added = append(added, "no-new-privileges")
	}
	if _, v := get(svc, "privileged"); v != nil && v.Value == "true" {
		f.note("%s: privileged: true left in place; it fails lint until you remove it", name)
	}
	if len(added) > 0 {
		f.note("%s: %s", name, strings.Join(added, ", "))
		f.hardened = true
	}
}

var secretKey = regexp.MustCompile(`(?i)(PASSWORD|PASSWD|SECRET|TOKEN|_KEY|^KEY)$`)
var plainVar = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// secrets moves literal values on secret-looking keys into .env, interpolated
// with ${KEY:?}, and guards bare ${VAR}s in environment so an unset one fails
// instead of becoming "".
func (f *fixer) secrets(name string, svc *yaml.Node) {
	_, env := get(svc, "environment")
	if env == nil {
		return
	}
	each(env, func(key string, val *yaml.Node) {
		if val == nil || val.Kind != yaml.ScalarNode {
			return
		}
		if secretKey.MatchString(key) && !strings.Contains(val.Value, "${") && val.Value != "" && !strings.HasSuffix(strings.ToUpper(key), "PUBLIC_KEY") {
			envKey := f.envKey(name, key, val.Value)
			f.res.Env[envKey] = val.Value
			val.Value, val.Tag, val.Style = "${"+envKey+":?set "+envKey+" in .env}", "!!str", 0
			f.note("%s: %s moved to .env as %s", name, key, envKey)
			return
		}
		if g := plainVar.ReplaceAllString(val.Value, "$${$1:?set $1}"); g != val.Value {
			val.Value, val.Tag = g, "!!str"
			f.note("%s: %s guarded with :? (fails when unset instead of going empty)", name, key)
		}
	})
}

// envKey picks a .env key for a moved secret: the env key itself, unless .env (or
// another service) already holds a different value under it.
func (f *fixer) envKey(service, key, value string) string {
	taken := func(k string) bool {
		if v, ok := f.o.Env[k]; ok && v != value {
			return true
		}
		if v, ok := f.res.Env[k]; ok && v != value {
			return true
		}
		return false
	}
	if !taken(key) {
		return key
	}
	alt := strings.ToUpper(strings.NewReplacer("-", "_", ".", "_").Replace(service)) + "_" + key
	for i := 2; taken(alt); i++ {
		alt = fmt.Sprintf("%s_%s_%d", strings.ToUpper(service), key, i)
	}
	return alt
}

var sockMount = regexp.MustCompile(`docker\.sock`)

// socketProxy replaces a docker.sock mount with a read-only docker-socket-proxy
// sidecar on an internal network, copied from the workspace's own proxy when there
// is one.
func (f *fixer) socketProxy(name string, svc *yaml.Node) error {
	_, vols := get(svc, "volumes")
	if vols == nil || vols.Kind != yaml.SequenceNode || strings.Contains(imageOf(svc), "docker-socket-proxy") {
		return nil
	}
	found := false
	kept := vols.Content[:0:0]
	for _, v := range vols.Content {
		src := v.Value
		if v.Kind == yaml.MappingNode {
			if _, s := get(v, "source"); s != nil {
				src = s.Value
			}
		}
		if sockMount.MatchString(strings.SplitN(src, ":", 2)[0]) {
			found = true
			continue
		}
		kept = append(kept, v)
	}
	if !found {
		return nil
	}
	if len(kept) == 0 {
		del(svc, "volumes")
	} else {
		vols.Content = kept
	}
	proxyKey := "socket-proxy"
	if _, existing := get(f.svcs, proxyKey); existing != nil {
		proxyKey = name + "-socket-proxy"
	}
	proxy := defaultProxy()
	if f.o.Style.SocketProxy != nil {
		proxy = clone(f.o.Style.SocketProxy)
		for _, k := range []string{"container_name", "networks", "depends_on", "ports", "x-stacks"} {
			del(proxy, k)
		}
		if _, l := get(proxy, "labels"); l != nil {
			normalizeLabels(proxy)
			_, l = get(proxy, "labels")
			current := map[string]string{}
			for i := 0; i+1 < len(l.Content); i += 2 {
				current[l.Content[i].Value] = l.Content[i+1].Value
			}
			kept := map[string]string{}
			if f.o.Metadata != nil {
				kept = f.o.Metadata.CopyLabels(current)
			}
			for _, k := range keys(l) {
				if _, keep := kept[k]; !keep {
					del(l, k)
				}
			}
		}
	}
	setFirst(proxy, "container_name", scalar(f.o.Stack+"-"+proxyKey))
	set(proxy, "networks", flowList("socket"))
	set(f.svcs, proxyKey, proxy)

	addNetwork(svc, "socket")
	_, deps := get(svc, "depends_on")
	switch {
	case deps == nil:
		set(svc, "depends_on", flowList(proxyKey))
	case deps.Kind == yaml.SequenceNode:
		deps.Content = append(deps.Content, scalar(proxyKey))
	case deps.Kind == yaml.MappingNode:
		set(deps, proxyKey, &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{scalar("condition"), scalar("service_started")}})
	}
	setEnv(svc, "DOCKER_HOST", "tcp://"+proxyKey+":2375")
	topNetwork(f.root, "socket", &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{scalar("internal"), boolean(true)}})
	f.note("%s: docker.sock replaced by %s (read-only: CONTAINERS=1, POST=0) on internal network socket, DOCKER_HOST set; if the app reads the socket path from another variable, point it at tcp://%s:2375", name, proxyKey, proxyKey)
	return nil
}

func defaultProxy() *yaml.Node {
	m := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	set(m, "image", scalar("tecnativa/docker-socket-proxy:v0.5.0"))
	set(m, "restart", scalar("unless-stopped"))
	env := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	set(env, "CONTAINERS", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "1", Style: yaml.SingleQuotedStyle})
	set(env, "POST", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "0", Style: yaml.SingleQuotedStyle})
	set(m, "environment", env)
	vols := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	vols.Content = append(vols.Content, scalar("/var/run/docker.sock:/var/run/docker.sock:ro"))
	set(m, "volumes", vols)
	set(m, "cap_drop", flowList("ALL"))
	set(m, "security_opt", flowList("no-new-privileges:true"))
	return m
}

// httpPorts are container ports that almost always speak HTTP.
var httpPorts = map[string]bool{"80": true, "3000": true, "3001": true, "4000": true, "5000": true, "5055": true, "7878": true,
	"8000": true, "8080": true, "8081": true, "8083": true, "8088": true, "8096": true, "8123": true, "8384": true, "8443": false,
	"8686": true, "8787": true, "8888": true, "8989": true, "9000": true, "9090": true, "9696": true}

// notHTTP are ports that are never the web UI.
var notHTTP = map[string]bool{"22": true, "25": true, "53": true, "443": true, "465": true, "587": true, "993": true,
	"1883": true, "3306": true, "5432": true, "6379": true, "6881": true, "8883": true, "27017": true, "51413": true}

// traefik routes the service's HTTP port through the proxy instead of publishing
// it: router, entrypoint, network, middlewares, load-balancer port.
func (f *fixer) traefik(name string, svc *yaml.Node, n int) error {
	st := f.o.Style
	if st.Network == "" {
		return nil
	}
	_, labels := get(svc, "labels")
	if labels != nil {
		for _, k := range keys(labels) {
			if strings.HasPrefix(k, "traefik.http.routers.") {
				return nil // already routed: leave it to lint
			}
		}
	}
	type port struct {
		target, published string
		node              *yaml.Node
	}
	var ports []port
	_, pn := get(svc, "ports")
	if pn != nil && pn.Kind == yaml.SequenceNode {
		for _, p := range pn.Content {
			t, pub, proto := parsePort(p)
			if t != "" && (proto == "" || proto == "tcp") {
				ports = append(ports, port{t, pub, p})
			}
		}
	}
	if _, ex := get(svc, "expose"); ex != nil {
		for _, p := range ex.Content {
			t, _, _ := strings.Cut(p.Value, "/")
			ports = append(ports, port{t, "", nil})
		}
	}
	var cands []string
	for _, p := range ports {
		if !notHTTP[p.target] && !contains(cands, p.target) {
			cands = append(cands, p.target)
		}
	}
	chosen := ""
	for _, c := range cands {
		if httpPorts[c] {
			chosen = c
			break
		}
	}
	if chosen == "" && len(cands) == 1 {
		chosen = cands[0]
	}
	if chosen == "" && len(cands) > 0 && f.o.AskPort != nil {
		c, err := f.o.AskPort(name, cands)
		if err != nil {
			return err
		}
		chosen = c
	}
	if chosen == "" {
		if len(cands) > 0 {
			f.note("%s: couldn't tell which port serves HTTP (%s); not routed", name, strings.Join(cands, ", "))
		}
		return nil
	}
	// Unpublish the routed port: the proxy reaches it on the network.
	if pn != nil {
		kept := pn.Content[:0:0]
		for _, p := range pn.Content {
			if t, _, proto := parsePort(p); t == chosen && (proto == "" || proto == "tcp") {
				continue
			}
			kept = append(kept, p)
		}
		if len(kept) == 0 {
			del(svc, "ports")
		} else {
			pn.Content = kept
			f.note("%s: still publishes %d other port(s); declare each in x-stacks.ports with a reason, or remove it", name, len(kept))
		}
	}
	base := f.o.Stack
	if n > 1 {
		base = f.o.Stack + "-" + name
	}
	router := strings.ReplaceAll(st.RouterName, "{name}", base)
	if labels == nil {
		labels = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		set(svc, "labels", labels)
	}
	lbl := func(k, v string) { set(labels, k, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v}) }
	lbl("traefik.enable", "true")
	lbl("traefik.docker.network", st.Network)
	pre := "traefik.http.routers." + router + "."
	if st.Host != "" {
		lbl(pre+"rule", "Host(`"+strings.ReplaceAll(st.Host, "{name}", base)+"`)")
	} else {
		lbl(pre+"rule", "Host(`"+base+".example.com`)")
		f.note("%s: no host pattern learned; set style.host in the config, and fix the router rule", name)
	}
	if st.Entrypoint != "" {
		lbl(pre+"entrypoints", st.Entrypoint)
	}
	if len(st.Middlewares) > 0 {
		lbl(pre+"middlewares", strings.Join(st.Middlewares, ","))
	}
	lbl(pre+"service", router)
	lbl("traefik.http.services."+router+".loadbalancer.server.port", chosen)
	addNetwork(svc, st.NetworkKey)
	topNetwork(f.root, st.NetworkKey, &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{scalar("external"), boolean(true)}})
	mw := "no middleware"
	if len(st.Middlewares) > 0 {
		mw = strings.Join(st.Middlewares, ",")
	}
	f.note("%s: routed as %s on port %s via %s, behind %s", name, router, chosen, st.Network, mw)
	return nil
}

var oidcKey = regexp.MustCompile(`(?i)OIDC|OAUTH|OPENID|CLIENT_ID|SSO`)

// oidcHint: native OIDC is per-app, so it's never configured automatically. When
// the environment shows the app speaks it, say how to switch.
func (f *fixer) oidcHint(name string, svc *yaml.Node) {
	_, env := get(svc, "environment")
	if env == nil {
		return
	}
	var hits []string
	each(env, func(k string, _ *yaml.Node) {
		if oidcKey.MatchString(k) {
			hits = append(hits, k)
		}
	})
	if len(hits) > 0 {
		sort.Strings(hits)
		f.note("%s: speaks OIDC (%s). To use it natively instead of the middleware, set it up and add x-stacks.auth.exempt: native OIDC", name, strings.Join(hits, ", "))
	}
}

func (f *fixer) applyMetadata(name string, svc *yaml.Node) {
	if f.o.Metadata == nil {
		return
	}
	img := imageOf(svc)
	if img == "" {
		return
	}
	_, labels := get(svc, "labels")
	current := map[string]string{}
	if labels != nil && labels.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(labels.Content); i += 2 {
			current[labels.Content[i].Value] = labels.Content[i+1].Value
		}
	}
	add, notes := f.o.Metadata.Labels(img, current)
	if len(add) > 0 {
		if labels == nil {
			labels = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			set(svc, "labels", labels)
		}
		var keys []string
		for k := range add {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			set(labels, k, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: add[k]})
		}
	}
	for _, note := range notes {
		f.note("%s: %s", name, note)
	}
}

// applyLabels sets what Options.Labels asks for, noting each change.
func (f *fixer) applyLabels(name string, svc *yaml.Node) {
	if f.o.Labels == nil {
		return
	}
	_, labels := get(svc, "labels")
	current := map[string]string{}
	if labels != nil && labels.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(labels.Content); i += 2 {
			current[labels.Content[i].Value] = labels.Content[i+1].Value
		}
	}
	want := f.o.Labels(current)
	ks := make([]string, 0, len(want))
	for k := range want {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	for _, k := range ks {
		if v, ok := current[k]; ok && v == want[k] {
			continue
		}
		if labels == nil {
			labels = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			set(svc, "labels", labels)
		}
		set(labels, k, scalar(want[k]))
		f.note("%s: %s=%s", name, k, want[k])
	}
}

// parsePort reads a short ("8080:80/tcp", "127.0.0.1:8080:80") or long port entry.
func parsePort(p *yaml.Node) (target, published, proto string) {
	if p.Kind == yaml.MappingNode {
		_, t := get(p, "target")
		_, pub := get(p, "published")
		_, pr := get(p, "protocol")
		if t != nil {
			target = t.Value
		}
		if pub != nil {
			published = pub.Value
		}
		if pr != nil {
			proto = pr.Value
		}
		return
	}
	s := p.Value
	s, proto, _ = strings.Cut(s, "/")
	parts := strings.Split(s, ":")
	target = parts[len(parts)-1]
	if len(parts) > 1 {
		published = parts[len(parts)-2]
	}
	if _, err := strconv.Atoi(target); err != nil {
		return "", "", ""
	}
	return
}

func imageOf(svc *yaml.Node) string {
	if _, i := get(svc, "image"); i != nil {
		return i.Value
	}
	return ""
}
