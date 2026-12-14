// Package composeconfig adapts compose-go's CLI project loader for stacks.
// It owns Compose file discovery, option construction, and warning extraction so the
// workspace package doesn't depend on compose-go's CLI API.
package composeconfig

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/compose-spec/compose-go/v2/cli"
	"github.com/compose-spec/compose-go/v2/dotenv"
	"github.com/compose-spec/compose-go/v2/loader"
	"github.com/compose-spec/compose-go/v2/template"
	"github.com/compose-spec/compose-go/v2/types"
)

var defaultFiles = []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"}

// Files returns the Compose files for a stack in merge order. Env replaces the
// process environment when non-nil, which is useful for callers with a controlled
// environment.
func Files(dir string, env []string) []string {
	value, configured := lookupEnv(env, "COMPOSE_FILE")
	if !configured || value == "" {
		lookup := func(key string) (string, bool) { return lookupEnv(env, key) }
		if vars, err := dotenv.ReadWithLookup(lookup, filepath.Join(dir, ".env")); err == nil {
			value, configured = vars["COMPOSE_FILE"]
		}
	}
	if configured && value != "" {
		sep := string(os.PathListSeparator)
		if custom, ok := lookupEnv(env, "COMPOSE_PATH_SEPARATOR"); ok && custom != "" {
			sep = custom
		}
		var files []string
		for _, name := range strings.Split(value, sep) {
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			if !filepath.IsAbs(name) {
				name = filepath.Join(dir, name)
			}
			files = append(files, name)
		}
		return files
	}
	for _, name := range defaultFiles {
		file := filepath.Join(dir, name)
		if info, err := os.Stat(file); err == nil && info.Mode().IsRegular() {
			files := []string{file}
			base, ext := strings.TrimSuffix(name, filepath.Ext(name)), filepath.Ext(name)
			override := filepath.Join(dir, base+".override"+ext)
			if overrideInfo, err := os.Stat(override); err == nil && overrideInfo.Mode().IsRegular() {
				files = append(files, override)
			}
			return files
		}
	}
	return nil
}

// LoadOptions define one compose-go project load.
type LoadOptions struct {
	Dir         string
	Files       []string
	Env         []string
	Interpolate bool
}

// Load returns the resolved project, unset-variable warnings, and any load error.
// Warnings are derived during the loader's own interpolation pass, so no global
// logger needs to be intercepted.
func Load(ctx context.Context, name string, opt LoadOptions) (*types.Project, []string, error) {
	return load(ctx, name, opt)
}

func load(ctx context.Context, name string, opt LoadOptions) (*types.Project, []string, error) {
	missing := map[string]struct{}{}
	var missingMu sync.Mutex
	fns := []cli.ProjectOptionsFn{
		cli.WithWorkingDirectory(opt.Dir),
		cli.WithInterpolation(opt.Interpolate),
		cli.WithConsistency(opt.Interpolate),
		cli.WithResolvedPaths(true),
	}
	if opt.Env != nil {
		fns = append(fns, cli.WithEnv(opt.Env))
	} else {
		fns = append(fns, cli.WithOsEnv)
	}
	fns = append(fns, cli.WithEnvFiles(), cli.WithDotEnv)
	if opt.Interpolate {
		// compose-go's default interpolation logs unset variables through its
		// process-global logger. Observe bare lookups and disable its
		// warning output, keeping diagnostics local to this load.
		fns = append(fns, cli.WithLoadOptions(func(o *loader.Options) {
			if o.Interpolate == nil {
				return
			}
			o.Interpolate.Substitute = func(value string, mapping template.Mapping) (string, error) {
				for _, key := range bareVariables(value) {
					if _, ok := mapping(key); !ok {
						missingMu.Lock()
						missing[key] = struct{}{}
						missingMu.Unlock()
					}
				}
				return template.SubstituteWithOptions(value, mapping, template.WithoutLogging)
			}
		}))
	}
	if !opt.Interpolate {
		fns = append(fns, cli.WithoutEnvironmentResolution,
			cli.WithLoadOptions(func(o *loader.Options) { o.SkipValidation = true }))
	}
	options, err := cli.NewProjectOptions(opt.Files, fns...)
	if err != nil {
		return nil, nil, err
	}
	project, err := options.LoadProject(ctx)
	if err != nil {
		return nil, unsetWarnings(missing), err
	}
	if project.Name == "" {
		project.Name = name
	}
	return project, unsetWarnings(missing), nil
}

func unsetWarnings(missing map[string]struct{}) []string {
	keys := make([]string, 0, len(missing))
	for key := range missing {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	warnings := make([]string, 0, len(keys))
	for _, key := range keys {
		warnings = append(warnings, `The "`+key+`" variable is not set. Defaulting to a blank string.`)
	}
	return warnings
}

func bareVariables(value string) []string {
	var keys []string
	group := map[string]int{}
	for i, name := range template.DefaultPattern.SubexpNames() {
		group[name] = i
	}
	for _, match := range template.DefaultPattern.FindAllStringSubmatch(value, -1) {
		if match[group["escaped"]] != "" {
			continue
		}
		key := match[group["named"]]
		if key == "" {
			braced := match[group["braced"]]
			if strings.ContainsAny(braced, ":?+-") {
				continue
			}
			key = braced
		}
		if key != "" {
			keys = append(keys, key)
		}
	}
	return keys
}

// Environment returns the resolved interpolation environment for schema checks.
func Environment(dir string, files, env []string) (types.Mapping, error) {
	fns := []cli.ProjectOptionsFn{cli.WithWorkingDirectory(dir)}
	if env != nil {
		fns = append(fns, cli.WithEnv(env))
	} else {
		fns = append(fns, cli.WithOsEnv)
	}
	fns = append(fns, cli.WithEnvFiles(), cli.WithDotEnv)
	options, err := cli.NewProjectOptions(files, fns...)
	if err != nil {
		return nil, err
	}
	return options.Environment, nil
}

func lookupEnv(env []string, key string) (string, bool) {
	if env == nil {
		return os.LookupEnv(key)
	}
	prefix := key + "="
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			return strings.TrimPrefix(entry, prefix), true
		}
	}
	return "", false
}
