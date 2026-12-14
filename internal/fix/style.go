package fix

import "go.yaml.in/yaml/v3"

// Style is the house style a fix applies. It is supplied by the caller so the
// YAML transformation package doesn't need to know how conventions are learned.
type Style struct {
	Network     string   // traefik network name; "" means no traefik fixes
	NetworkKey  string   // its key under top-level networks (usually the same)
	Entrypoint  string   // router entrypoint
	Host        string   // router host pattern; {name} is the stack
	RouterName  string   // router (and load-balancer service) name pattern; {name} is the stack
	Middlewares []string // on every new router
	// SocketProxy is an existing proxy service to copy (image, env, mounts, labels,
	// hardening); nil means the built-in default.
	SocketProxy *yaml.Node
	Learned     []string // what came from the workspace, for the user
}
