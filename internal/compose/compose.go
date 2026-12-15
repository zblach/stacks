// Package compose runs docker compose (or the configured command) in a stack's
// directory. Output streams straight through, so it behaves as it does by hand.
package compose

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// Runner runs one compose command, such as [docker compose] or [docker-compose].
type Runner struct {
	Command []string
	Stdout  io.Writer
	Stderr  io.Writer
}

// New returns a runner on stdout and stderr.
func New(command []string) *Runner {
	return &Runner{Command: command, Stdout: os.Stdout, Stderr: os.Stderr}
}

func (r *Runner) cmd(ctx context.Context, dir string, args ...string) *exec.Cmd {
	full := append(append([]string{}, r.Command[1:]...), args...)
	c := exec.CommandContext(ctx, r.Command[0], full...)
	c.Dir = dir
	return c
}

// Run streams output.
func (r *Runner) Run(ctx context.Context, dir string, args ...string) error {
	c := r.cmd(ctx, dir, args...)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, r.Stdout, r.Stderr
	return c.Run()
}

// Output captures stdout; on failure the error carries stderr's first line.
func (r *Runner) Output(ctx context.Context, dir string, args ...string) ([]byte, error) {
	c := r.cmd(ctx, dir, args...)
	var errb bytes.Buffer
	c.Stderr = &errb
	out, err := c.Output()
	if err != nil {
		line, _, _ := strings.Cut(strings.TrimSpace(errb.String()), "\n")
		if line == "" {
			line = err.Error()
		}
		return out, fmt.Errorf("%s", line)
	}
	return out, nil
}

// Container is one row of `compose ps --format json`.
type Container struct {
	Service    string      `json:"Service"`
	Name       string      `json:"Name"`
	Image      string      `json:"Image"`
	Status     string      `json:"Status"`
	State      string      `json:"State"`
	Labels     string      `json:"Labels"`
	Publishers []Publisher `json:"Publishers"`
}

// Publisher is one port binding.
type Publisher struct {
	URL           string `json:"URL"`
	TargetPort    int    `json:"TargetPort"`
	PublishedPort int    `json:"PublishedPort"`
	Protocol      string `json:"Protocol"`
}

// Label returns one label from the comma-joined Labels field.
func (c Container) Label(key string) string {
	for _, kv := range strings.Split(c.Labels, ",") {
		if k, v, ok := strings.Cut(kv, "="); ok && k == key {
			return v
		}
	}
	return ""
}

// PS lists a stack's containers, stopped ones included. Compose prints either one
// JSON object per line or one array, depending on version; both are accepted.
func (r *Runner) PS(ctx context.Context, dir string) ([]Container, error) {
	out, err := r.Output(ctx, dir, "ps", "-a", "--format", "json")
	if err != nil {
		return nil, err
	}
	out = bytes.TrimSpace(out)
	if len(out) == 0 {
		return nil, nil
	}
	var cs []Container
	if out[0] == '[' {
		err = json.Unmarshal(out, &cs)
		return cs, err
	}
	for _, line := range bytes.Split(out, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var c Container
		if err := json.Unmarshal(line, &c); err != nil {
			return nil, err
		}
		cs = append(cs, c)
	}
	return cs, nil
}

// ConfigHashes maps service -> the config hash compose would use now, from the
// host's own compose (the hash input changes between releases, so never in-process).
func (r *Runner) ConfigHashes(ctx context.Context, dir string) (map[string]string, error) {
	out, err := r.Output(ctx, dir, "config", "--hash", "*")
	if err != nil {
		return nil, err
	}
	h := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if svc, hash, ok := strings.Cut(strings.TrimSpace(line), " "); ok {
			h[svc] = strings.TrimSpace(hash)
		}
	}
	return h, nil
}

// Version is the compose command's own version (compose version --short), with
// any leading v dropped. Empty when the command can't be run.
func (r *Runner) Version(ctx context.Context) string {
	out, err := r.Output(ctx, "", "version", "--short")
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.TrimSpace(string(out)), "v")
}

// Project is one row of `compose ls --format json`.
type Project struct {
	Name        string `json:"Name"`
	Status      string `json:"Status"`
	ConfigFiles string `json:"ConfigFiles"` // comma separated
}

// Ls lists the compose projects the engine knows, stopped ones included.
func (r *Runner) Ls(ctx context.Context) ([]Project, error) {
	out, err := r.Output(ctx, "", "ls", "-a", "--format", "json")
	if err != nil {
		return nil, err
	}
	var ps []Project
	if len(bytes.TrimSpace(out)) == 0 {
		return nil, nil
	}
	return ps, json.Unmarshal(out, &ps)
}
