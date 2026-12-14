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
	Disabled   bool           `json:"disabled,omitempty"`
	LintIgnore []string       `json:"lint_ignore,omitempty"`
	Raw        map[string]any `json:"-"`
}

// AuthSettings is x-stacks.auth on a service, or on one of its routers.
type AuthSettings struct {
	Exempt string `json:"exempt,omitempty"`
	Native string `json:"native,omitempty"`
}

// ServiceSettings is a service's x-stacks block.
type ServiceSettings struct {
	LintIgnore []string                `json:"lint_ignore,omitempty"`
	Ports      map[string]string       `json:"ports,omitempty"`   // published port -> reason
	Auth       AuthSettings            `json:"auth,omitzero"`     // shorthand for every router
	Routers    map[string]AuthSettings `json:"routers,omitempty"` // router name -> auth
	UpdateTag  string                  `json:"update_tag,omitempty"`
	Raw        map[string]any          `json:"-"`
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
	return s, d.diags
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
	if u, ok := asMap(m["update"]); ok {
		s.UpdateTag = d.str([]string{"update", "tag"}, u["tag"])
	}
	return s, d.diags
}
