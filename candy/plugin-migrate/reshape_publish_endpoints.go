package migrate

import (
	"fmt"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// reshape_publish_endpoints.go — the D-PUB cutover (DESIGN D-PUB-1..4, D-CAP-8, D-DOC-4).
//
// A box's ports are the endpoints its candies provide, and a deployment publishes them by
// name. Three authored forms are retired, and this hook rewrites each one:
//
//   - a candy's `port:` list (`[8080, "tcp:5900", "udp:47998"]`) becomes
//     `provide: {endpoint: {port-<n>: {port: <n>, …}}}`. A `udp:` prefix becomes
//     `transport: udp` and `http:` becomes `protocol: http`; any other scheme has no
//     endpoint word (the protocol vocabulary is http/mcp/grpc), so the endpoint carries
//     the old spelling as a line comment for the author to act on, never silently.
//   - a vm's `ssh.port` and `ssh.port_auto` are host-bound: the ssh host port is the
//     deployment's `ssh` publication, derived from its identity when nothing pins it.
//     Both keys are dropped (and an `ssh:` mapping left empty with them).
//   - a deployment's `resolved_port` is a REALIZED value, which lives in state and is
//     never written to a document (D-DOC-4), so it is dropped from the local document.
//
// The candy rewrite is scoped to the body of a `candy:` key whose value is a MAPPING (a
// candy's own `candy:` composition list is a sequence and is never touched), and the
// other two to the direct children of a substrate body, so no unrelated `port:` key — a
// check step's verb input, an endpoint's own `port:` — is ever rewritten.
func reshapePublishEndpoints(doc *yaml.Node) bool {
	root := doc
	if root.Kind == yaml.DocumentNode && len(root.Content) > 0 {
		root = root.Content[0]
	}
	return reshapePublishEndpointsRec(root)
}

func reshapePublishEndpointsRec(n *yaml.Node) bool {
	if n == nil {
		return false
	}
	changed := false
	switch n.Kind {
	case yaml.DocumentNode, yaml.SequenceNode:
		for _, c := range n.Content {
			if reshapePublishEndpointsRec(c) {
				changed = true
			}
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			key, val := n.Content[i].Value, n.Content[i+1]
			if val.Kind == yaml.MappingNode {
				if key == "candy" && candyPortsToEndpoints(val) {
					changed = true
				}
				if deploySubstrateKeys[key] && stripHostBoundPorts(val) {
					changed = true
				}
			}
		}
		for i := 1; i < len(n.Content); i += 2 {
			if reshapePublishEndpointsRec(n.Content[i]) {
				changed = true
			}
		}
	}
	return changed
}

// stripHostBoundPorts drops a substrate body's realized `resolved_port` and its `ssh:`
// mapping's `port` / `port_auto`.
func stripHostBoundPorts(body *yaml.Node) bool {
	changed := deleteDirectChildKey(body, "resolved_port")
	if deployPortPinsToPublish(body) {
		changed = true
	}
	if ssh := mappingValue(body, "ssh"); ssh != nil && ssh.Kind == yaml.MappingNode {
		for _, k := range []string{"port", "port_auto"} {
			if deleteDirectChildKey(ssh, k) {
				changed = true
			}
		}
		if len(ssh.Content) == 0 {
			deleteDirectChildKey(body, "ssh")
		}
	}
	return changed
}

// deployPortPinsToPublish rewrites a deployment's retired `port:` pins into `publish:` entries
// (D-PUB-1). A pin `"<host>:<container>"` publishes the endpoint `port-<container>` — the name
// candyPortsToEndpoints gives the candy's port, so the two halves of one cutover agree — at the
// pinned host port; a bare `<container>` (or `"auto:<container>"`) publishes it with a derived (or
// `auto`) port. An authored `publish:` entry of the same name wins. A pin it cannot read stays in
// place, so the closed schema names it at load.
func deployPortPinsToPublish(body *yaml.Node) bool {
	list := mappingValue(body, "port")
	if list == nil || list.Kind != yaml.SequenceNode {
		return false
	}
	type pin struct {
		name, host string
	}
	var pins []pin
	var keep []*yaml.Node
	for _, item := range list.Content {
		host, container, ok := parseDeployPin(item)
		if !ok {
			keep = append(keep, item)
			continue
		}
		pins = append(pins, pin{name: "port-" + strconv.Itoa(container), host: host})
	}
	if len(pins) == 0 {
		return false
	}
	if len(keep) > 0 {
		list.Content = keep
	} else {
		deleteDirectChildKey(body, "port")
	}
	publish := mappingValue(body, "publish")
	if publish == nil {
		publish = &yaml.Node{Kind: yaml.MappingNode}
		body.Content = append(body.Content, scalar("publish"), publish)
	}
	for _, p := range pins {
		if mappingValue(publish, p.name) != nil {
			continue
		}
		def := &yaml.Node{Kind: yaml.MappingNode, Style: yaml.FlowStyle}
		switch p.host {
		case "":
		case "auto":
			def.Content = append(def.Content, scalar("port"), scalar("auto"))
		default:
			def.Content = append(def.Content, scalar("port"), &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: p.host})
		}
		publish.Content = append(publish.Content, scalar(p.name), def)
	}
	return true
}

// parseDeployPin reads one retired deployment port pin: `<container>`, `"<host>:<container>"` or
// `"auto:<container>"`. host is "" for a bare container port (a derived publication).
func parseDeployPin(n *yaml.Node) (host string, container int, ok bool) {
	if n.Kind != yaml.ScalarNode {
		return "", 0, false
	}
	v := n.Value
	if i := strings.LastIndex(v, ":"); i >= 0 {
		host, v = v[:i], v[i+1:]
		if host != "auto" {
			if h, err := strconv.Atoi(host); err != nil || h < 1 || h > 65535 {
				return "", 0, false
			}
		}
	}
	c, err := strconv.Atoi(v)
	if err != nil || c < 1 || c > 65535 {
		return "", 0, false
	}
	return host, c, true
}

// candyPortsToEndpoints rewrites a candy body's `port:` list into `provide.endpoint`.
// A list entry it cannot read is left in place, so the closed schema names it at load.
func candyPortsToEndpoints(body *yaml.Node) bool {
	idx := -1
	for i := 0; i+1 < len(body.Content); i += 2 {
		if body.Content[i].Value == "port" {
			idx = i
			break
		}
	}
	if idx < 0 || body.Content[idx+1].Kind != yaml.SequenceNode {
		return false
	}
	list := body.Content[idx+1]
	type ep struct {
		name, scheme string
		port         int
	}
	var eps []ep
	var keep []*yaml.Node
	seen := map[string]bool{}
	for _, item := range list.Content {
		port, scheme, ok := parsePortEntry(item)
		if !ok {
			keep = append(keep, item)
			continue
		}
		name := "port-" + strconv.Itoa(port)
		if seen[name] {
			name += "-" + strings.ReplaceAll(scheme, "+", "-")
		}
		seen[name] = true
		eps = append(eps, ep{name: name, scheme: scheme, port: port})
	}
	if len(eps) == 0 {
		return false
	}

	provide := mappingValue(body, "provide")
	if provide == nil {
		provide = &yaml.Node{Kind: yaml.MappingNode}
		// the new key takes the retired key's place, so the body keeps its order.
		body.Content[idx] = &yaml.Node{Kind: yaml.ScalarNode, Value: "provide", HeadComment: body.Content[idx].HeadComment}
		body.Content[idx+1] = provide
		if len(keep) > 0 {
			body.Content = append(body.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "port"}, &yaml.Node{Kind: yaml.SequenceNode, Content: keep})
		}
	} else if len(keep) > 0 {
		list.Content = keep
	} else {
		deleteDirectChildKey(body, "port")
	}
	endpoint := mappingValue(provide, "endpoint")
	if endpoint == nil {
		endpoint = &yaml.Node{Kind: yaml.MappingNode}
		provide.Content = append(provide.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "endpoint"}, endpoint)
	}
	for _, e := range eps {
		if mappingValue(endpoint, e.name) != nil {
			continue // an authored endpoint of that name wins
		}
		def := &yaml.Node{Kind: yaml.MappingNode, Style: yaml.FlowStyle}
		def.Content = append(def.Content, scalar("port"), &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.Itoa(e.port)})
		keyNode := scalar(e.name)
		switch e.scheme {
		case "", "http":
			if e.scheme == "http" {
				def.Content = append(def.Content, scalar("protocol"), scalar("http"))
			}
		case "udp":
			def.Content = append(def.Content, scalar("transport"), scalar("udp"))
		default:
			def.LineComment = fmt.Sprintf("# was %s:%d — no endpoint protocol word for %q; set protocol: if it is http, mcp or grpc", e.scheme, e.port, e.scheme)
		}
		endpoint.Content = append(endpoint.Content, keyNode, def)
	}
	return true
}

// parsePortEntry reads one retired candy port entry: a bare number, or a `<scheme>:<n>`
// string.
func parsePortEntry(n *yaml.Node) (port int, scheme string, ok bool) {
	if n.Kind != yaml.ScalarNode {
		return 0, "", false
	}
	v := n.Value
	if i := strings.LastIndex(v, ":"); i >= 0 {
		scheme, v = v[:i], v[i+1:]
	}
	p, err := strconv.Atoi(v)
	if err != nil || p < 1 || p > 65535 {
		return 0, "", false
	}
	return p, scheme, true
}

func mappingValue(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func scalar(v string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Value: v} }
