package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/compose-spec/compose-go/v2/schema"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

// compose-go stops at the first schema violation. Lint should show all of them, so
// stacks validates against the same embedded compose-spec schema itself and reports
// the most specific error per service field (services.<name>.<field>), instead of
// every branch of every oneOf.

var (
	schemaOnce sync.Once
	schemaC    *jsonschema.Schema
	schemaErr  error
)

func compiled() (*jsonschema.Schema, error) {
	schemaOnce.Do(func() {
		doc, err := jsonschema.UnmarshalJSON(strings.NewReader(schema.Schema))
		if err != nil {
			schemaErr = err
			return
		}
		c := jsonschema.NewCompiler()
		if err := c.AddResource("compose-spec.json", doc); err != nil {
			schemaErr = err
			return
		}
		c.RegisterFormat(&jsonschema.Format{Name: "duration", Validate: func(v any) error {
			s, ok := v.(string)
			if !ok {
				return errors.New("expected string")
			}
			_, err := time.ParseDuration(s)
			return err
		}})
		schemaC, schemaErr = c.Compile("compose-spec.json")
	})
	return schemaC, schemaErr
}

// SchemaError is one violation, with its path in the model.
type SchemaError struct {
	Path    []string
	Message string
}

// validateAll returns every schema violation in model, one per field group.
func validateAll(model map[string]any) ([]SchemaError, error) {
	sc, err := compiled()
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(model)
	if err != nil {
		return nil, err
	}
	var raw any
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, err
	}
	err = sc.Validate(raw)
	var verr *jsonschema.ValidationError
	if !errors.As(err, &verr) {
		return nil, err
	}
	best := map[string]*jsonschema.ValidationError{}
	var walk func(*jsonschema.ValidationError)
	walk = func(e *jsonschema.ValidationError) {
		if len(e.Causes) > 0 {
			for _, c := range e.Causes {
				walk(c)
			}
			return
		}
		loc := e.InstanceLocation
		n := len(loc)
		if n > 3 {
			n = 3 // services.<name>.<field>
		}
		group := strings.Join(loc[:n], ".")
		if cur, ok := best[group]; !ok || specificity(e) > specificity(cur) {
			best[group] = e
		}
	}
	walk(verr)
	groups := make([]string, 0, len(best))
	for g := range best {
		groups = append(groups, g)
	}
	sort.Strings(groups)
	p := message.NewPrinter(language.English)
	out := make([]SchemaError, 0, len(groups))
	for _, g := range groups {
		e := best[g]
		path := strings.Join(e.InstanceLocation, ".")
		var msg string
		switch k := e.ErrorKind.(type) {
		case *kind.Type:
			want := strings.Join(k.Want, " or ")
			article := "a"
			if strings.ContainsAny(want[:1], "aeiou") {
				article = "an"
			}
			msg = fmt.Sprintf("%s must be %s %s", path, article, want)
		case *kind.FalseSchema:
			loc := e.InstanceLocation
			msg = fmt.Sprintf("%s: unknown key %q", strings.Join(loc[:len(loc)-1], "."), loc[len(loc)-1])
		default:
			msg = strings.TrimSpace(path + " " + e.ErrorKind.LocalizedString(p))
		}
		out = append(out, SchemaError{Path: e.InstanceLocation, Message: msg})
	}
	return out, nil
}

func specificity(e *jsonschema.ValidationError) int {
	if _, ok := e.ErrorKind.(*kind.AdditionalProperties); ok {
		return len(e.InstanceLocation) + 1
	}
	return len(e.InstanceLocation)
}
