package workspace

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// x-stacks is read from the source view, not the resolved one: a disabled stack must
// read as disabled even when its .env is missing and compose can't load it.
// Core owns disabled, lint.ignore and ports; other keys are kept raw for the
// rulesets that declare them (unknown-key validation lands with the lint engine).

// StackSettings is the top-level x-stacks block.
type StackSettings struct {
	Disabled   bool     `json:"disabled,omitempty"`
	LintIgnore []string `json:"lint_ignore,omitempty"`
	// DependsOn names the other stacks this one needs, in Compose's depends_on shape
	// at stack granularity. Most edges are inferred from references instead.
	DependsOn map[string]DependsOn `json:"depends_on,omitempty"`
	Raw       map[string]any       `json:"-"`
}

// DependsOn is one x-stacks.depends_on entry.
type DependsOn struct {
	Condition string `json:"condition"` // stack_started | stack_healthy
	Required  bool   `json:"required"`
}

// Dependency conditions.
const (
	StackStarted = "stack_started"
	StackHealthy = "stack_healthy"
)

// AuthSettings is x-stacks.auth on a service, or on one of its routers.
type AuthSettings struct {
	Exempt string `json:"exempt,omitempty"`
	Native string `json:"native,omitempty"`
}

// ServiceSettings is a service's x-stacks block.
type ServiceSettings struct {
	LintIgnore []string                `json:"lint_ignore,omitempty"`
	Ports      map[string]string       `json:"ports,omitempty"`          // published port -> reason
	Auth       AuthSettings            `json:"auth,omitzero"`            // shorthand for every router
	Routers    map[string]AuthSettings `json:"routers,omitempty"`        // router name -> auth
	UpdateTag  string                  `json:"update_tag,omitempty"`     // tag include pattern
	UpdateExcl string                  `json:"update_exclude,omitempty"` // tag exclude pattern
	UpdateSkip string                  `json:"update_skip,omitempty"`    // reason stacks update leaves it alone
	Monitor    MonitorSettings         `json:"monitor,omitzero"`
	Raw        map[string]any          `json:"-"`
}

// MonitorSettings is x-stacks.monitor on a service: overrides for the endpoint
// stacks derives, or the reason it has none.
type MonitorSettings struct {
	Skip        string   `json:"skip,omitempty"`        // reason this service is not monitored
	Healthcheck string   `json:"healthcheck,omitempty"` // reason it declares no compose healthcheck
	Name        string   `json:"name,omitempty"`
	Group       string   `json:"group,omitempty"`
	URL         string   `json:"url,omitempty"`  // full override
	Path        string   `json:"path,omitempty"` // on the derived URL
	Port        string   `json:"port,omitempty"` // container port, when no router names one
	Interval    string   `json:"interval,omitempty"`
	Conditions  []string `json:"conditions,omitempty"`
	TCP         []string `json:"tcp,omitempty"` // container ports probed by TCP connect
}

type decoder struct {
	stack, service string
	src            *Source
	path           []string
	diags          []Diagnostic
}

func (d *decoder) errf(sub []string, format string, a ...any) {
	p := append(append([]string{}, d.path...), sub...)
	d.diags = append(d.diags, Diagnostic{
		Level: Error, Rule: "x-stacks/type", Stack: d.stack, Service: d.service,
		Pos: d.src.KeyPos(p...), Message: "x-stacks." + strings.Join(p[len(d.basePath()):], ".") + ": " + fmt.Sprintf(format, a...),
	})
}

func (d *decoder) basePath() []string {
	if d.service == "" {
		return []string{"x-stacks"}
	}
	return []string{"services", d.service, "x-stacks"}
}

func asMap(v any) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	return m, ok
}

// stringList accepts a list of strings or a comma-separated string.
func (d *decoder) stringList(sub []string, v any) []string {
	var out []string
	switch t := v.(type) {
	case nil:
	case string:
		for _, s := range strings.Split(t, ",") {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
	case []any:
		for _, e := range t {
			s, ok := e.(string)
			if !ok {
				d.errf(sub, "want a list of strings, got %T", e)
				return nil
			}
			out = append(out, strings.TrimSpace(s))
		}
	default:
		d.errf(sub, "want a list or comma string, got %T", v)
	}
	return out
}

func (d *decoder) str(sub []string, v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	default:
		d.errf(sub, "want a string, got %T", v)
		return ""
	}
}

func (d *decoder) auth(sub []string, v any) AuthSettings {
	m, ok := asMap(v)
	if !ok {
		if v != nil {
			d.errf(sub, "want a map, got %T", v)
		}
		return AuthSettings{}
	}
	return AuthSettings{
		Exempt: d.str(append(sub, "exempt"), m["exempt"]),
		Native: d.str(append(sub, "native"), m["native"]),
	}
}

func decodeStack(stack string, src *Source, v any) (StackSettings, []Diagnostic) {
	d := &decoder{stack: stack, src: src, path: []string{"x-stacks"}}
	var s StackSettings
	m, ok := asMap(v)
	if !ok {
		if v != nil {
			d.errf(nil, "want a map, got %T", v)
		}
		return s, d.diags
	}
	s.Raw = m
	switch t := m["disabled"].(type) {
	case nil:
	case bool:
		s.Disabled = t
	default:
		d.errf([]string{"disabled"}, "want true or false, got %v", t)
	}
	if lint, ok := asMap(m["lint"]); ok {
		s.LintIgnore = d.stringList([]string{"lint", "ignore"}, lint["ignore"])
	}
	if v, ok := m["depends_on"]; ok {
		s.DependsOn = d.dependsOn([]string{"depends_on"}, v)
	}
	return s, d.diags
}

// dependsOn reads the short form (a list of stack names: stack_healthy, required)
// or the long form (stack: {condition, required}).
func (d *decoder) dependsOn(sub []string, v any) map[string]DependsOn {
	out := map[string]DependsOn{}
	if l, ok := v.([]any); ok {
		for _, name := range d.stringList(sub, l) {
			out[name] = DependsOn{Condition: StackHealthy, Required: true}
		}
		return out
	}
	m, ok := asMap(v)
	if !ok {
		d.errf(sub, "want a list of stacks or a map of stack to {condition, required}, got %T", v)
		return out
	}
	for name, e := range m {
		dep := DependsOn{Condition: StackHealthy, Required: true}
		em, ok := asMap(e)
		if !ok && e != nil {
			d.errf(append(sub, name), "want {condition, required}, got %T", e)
			continue
		}
		for k, x := range em {
			switch k {
			case "condition":
				c := d.str(append(sub, name, k), x)
				if c != StackStarted && c != StackHealthy {
					d.errf(append(sub, name, k), "want %s or %s, got %q", StackStarted, StackHealthy, c)
					continue
				}
				dep.Condition = c
			case "required":
				b, ok := x.(bool)
				if !ok {
					d.errf(append(sub, name, k), "want true or false, got %v", x)
					continue
				}
				dep.Required = b
			default:
				d.errf(append(sub, name, k), "unknown key (want condition or required)")
			}
		}
		out[name] = dep
	}
	return out
}

func decodeService(stack, service string, src *Source, v any) (ServiceSettings, []Diagnostic) {
	d := &decoder{stack: stack, service: service, src: src, path: []string{"services", service, "x-stacks"}}
	var s ServiceSettings
	m, ok := asMap(v)
	if !ok {
		if v != nil {
			d.errf(nil, "want a map, got %T", v)
		}
		return s, d.diags
	}
	s.Raw = m
	if lint, ok := asMap(m["lint"]); ok {
		s.LintIgnore = d.stringList([]string{"lint", "ignore"}, lint["ignore"])
	}
	s.Auth = d.auth([]string{"auth"}, m["auth"])
	if p, ok := m["ports"]; ok {
		pm, ok := asMap(p)
		if !ok {
			d.errf([]string{"ports"}, "want a map of published port to reason, got %T", p)
		}
		for k, reason := range pm {
			if _, err := strconv.Atoi(k); err != nil {
				d.errf([]string{"ports", k}, "%q is not a port number", k)
				continue
			}
			r := d.str([]string{"ports", k}, reason)
			if r == "" {
				d.errf([]string{"ports", k}, "needs a reason")
				continue
			}
			if s.Ports == nil {
				s.Ports = map[string]string{}
			}
			s.Ports[k] = r
		}
	}
	if r, ok := m["routers"]; ok {
		rm, ok := asMap(r)
		if !ok {
			d.errf([]string{"routers"}, "want a map of router name to settings, got %T", r)
		}
		names := make([]string, 0, len(rm))
		for k := range rm {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, name := range names {
			rs, ok := asMap(rm[name])
			if !ok {
				d.errf([]string{"routers", name}, "want a map, got %T", rm[name])
				continue
			}
			if s.Routers == nil {
				s.Routers = map[string]AuthSettings{}
			}
			s.Routers[name] = d.auth([]string{"routers", name, "auth"}, rs["auth"])
		}
	}
	if v, ok := m["monitor"]; ok {
		s.Monitor = d.monitor([]string{"monitor"}, v)
	}
	if u, ok := asMap(m["update"]); ok {
		// Patterns are read from the source, where Compose wants $$ for a literal
		// $; both spellings mean the same pattern.
		s.UpdateTag = strings.ReplaceAll(d.str([]string{"update", "tag"}, u["tag"]), "$$", "$")
		s.UpdateExcl = strings.ReplaceAll(d.str([]string{"update", "exclude"}, u["exclude"]), "$$", "$")
		s.UpdateSkip = d.str([]string{"update", "skip"}, u["skip"])
	}
	return s, d.diags
}

func (d *decoder) monitor(sub []string, v any) MonitorSettings {
	var ms MonitorSettings
	mm, ok := asMap(v)
	if !ok {
		if v != nil {
			d.errf(sub, "want a map, got %T", v)
		}
		return ms
	}
	at := func(k string) []string { return append(append([]string{}, sub...), k) }
	ms.Skip = d.str(at("skip"), mm["skip"])
	ms.Healthcheck = d.str(at("healthcheck"), mm["healthcheck"])
	ms.Name = d.str(at("name"), mm["name"])
	ms.Group = d.str(at("group"), mm["group"])
	ms.URL = d.str(at("url"), mm["url"])
	ms.Path = d.str(at("path"), mm["path"])
	ms.Interval = d.str(at("interval"), mm["interval"])
	ms.Conditions = d.stringList(at("conditions"), mm["conditions"])
	ms.Port = d.port(at("port"), mm["port"])
	switch t := mm["tcp"].(type) {
	case nil:
	case []any:
		for _, e := range t {
			if p := d.port(at("tcp"), e); p != "" {
				ms.TCP = append(ms.TCP, p)
			}
		}
	default:
		if p := d.port(at("tcp"), t); p != "" {
			ms.TCP = []string{p}
		}
	}
	if ms.Path != "" && !strings.HasPrefix(ms.Path, "/") {
		d.errf(at("path"), "want a path starting with /, got %q", ms.Path)
	}
	known := map[string]bool{"skip": true, "healthcheck": true, "name": true, "group": true, "url": true,
		"path": true, "port": true, "interval": true, "conditions": true, "tcp": true}
	var unknown []string
	for k := range mm {
		if !known[k] {
			unknown = append(unknown, k)
		}
	}
	sort.Strings(unknown)
	for _, k := range unknown {
		d.errf(at(k), "unknown key (known: conditions, group, healthcheck, interval, name, path, port, skip, tcp, url)")
	}
	return ms
}

// port accepts a port number as an int or a numeric string.
func (d *decoder) port(sub []string, v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case int:
		return strconv.Itoa(t)
	case string:
		if _, err := strconv.Atoi(t); err == nil {
			return t
		}
	}
	d.errf(sub, "want a port number, got %v", v)
	return ""
}
