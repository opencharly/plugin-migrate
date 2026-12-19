package migrate

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v4"
)

// reshape_publish_endpoints.go — the D-PUB cutover (DESIGN D-PUB-1..4, D-CAP-8, D-DOC-4).
//
// A box's ports are the endpoints its candies provide, and a deployment publishes them by
// name. Three authored forms are retired, and this hook rewrites each one:
//
//   - a candy's `port:` list (`[8080, "tcp:5900", "udp:47998"]`) becomes
//     `provide: {endpoint: {port-<n>: {port: <n>, …}}}`. A `udp:` prefix becomes
//     `transport: udp` and `http:` becomes `protocol: http`; any other scheme has no
//     endpoint word (the protocol vocabulary is http/mcp/grpc), so the note naming the old
//     spelling is printed to the run's progress writer for the author to act on — never
//     written into the authored file, which describes the present state (AGENTS.md, *Present state only*).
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
func reshapePublishEndpoints(doc *yaml.Node, out io.Writer) bool {
	root := doc
	if root.Kind == yaml.DocumentNode && len(root.Content) > 0 {
		root = root.Content[0]
	}
	changed := vmPortForwardsToEndpoints(root)
	if reshapePublishEndpointsRec(root, out) {
		changed = true
	}
	return changed
}

// reshapePublishEndpointsHook is the project-hook form of the rewrite: it is the same per-document
// transform, but it hands the rewrite the run's progress writer (ctx.Out), because the scheme-less
// endpoint's note goes to the operator rather than into the authored file, which describes the
// present state (AGENTS.md, *Present state only*).
func reshapePublishEndpointsHook(ctx *MigrateContext) (projectReshape, error) {
	project := func(doc *yaml.Node) bool { return reshapePublishEndpoints(doc, ctx.Out) }
	return projectReshape{project: project}, nil
}

// vmPortForwardsToEndpoints rewrites the retired vm `network.port_forwards: ["<host>:<guest>"]`.
// A forwarded guest port is an endpoint the deployment provides and publishes (D-PUB-1, D-CAP-3),
// and only a deployment carries provide/publish (a template is not a deployment). So:
//   - a vm DEPLOYMENT body (it has `from:`) gains, per forward, `provide.endpoint.port-<guest>`
//     and `publish.port-<guest>` (the host port kept, `auto` kept, a bare guest port derived);
//   - a vm TEMPLATE's forwards move onto every vm deployment in this document made `from:` that
//     template, then leave the template. A deployment of it in ANOTHER document (a namespaced
//     `from: ns.<template>`) cannot be seen from here; its author declares the endpoint there.
//
// The `port-<n>` name is the one the candy migration gives, so every half of the cutover agrees,
// and an authored endpoint or publication of that name wins. An emptied `network:` is removed.
func vmPortForwardsToEndpoints(root *yaml.Node) bool {
	if root == nil || root.Kind != yaml.MappingNode {
		return false
	}
	type vmNode struct {
		name string
		body *yaml.Node
	}
	var vms []vmNode
	for i := 0; i+1 < len(root.Content); i += 2 {
		node := root.Content[i+1]
		if node.Kind != yaml.MappingNode {
			continue
		}
		if body := mappingValue(node, "vm"); body != nil && body.Kind == yaml.MappingNode {
			vms = append(vms, vmNode{name: root.Content[i].Value, body: body})
		}
	}
	changed := false
	templateForwards := map[string][]*yaml.Node{}
	for _, v := range vms {
		fwds := takePortForwards(v.body)
		if fwds == nil {
			continue
		}
		changed = true
		if mappingValue(v.body, "from") != nil {
			addPublishedEndpoints(v.body, fwds)
		} else {
			templateForwards[v.name] = fwds
		}
	}
	for _, v := range vms {
		from := mappingValue(v.body, "from")
		if from == nil || from.Kind != yaml.ScalarNode {
			continue
		}
		if fwds, ok := templateForwards[from.Value]; ok {
			addPublishedEndpoints(v.body, fwds)
		}
	}
	return changed
}

// takePortForwards removes a vm body's `network.port_forwards` list and returns its entries
// (nil when absent); a `network:` mapping it empties is removed with it.
func takePortForwards(body *yaml.Node) []*yaml.Node {
	network := mappingValue(body, "network")
	if network == nil || network.Kind != yaml.MappingNode {
		return nil
	}
	list := mappingValue(network, "port_forwards")
	if list == nil || list.Kind != yaml.SequenceNode {
		return nil
	}
	deleteDirectChildKey(network, "port_forwards")
	if len(network.Content) == 0 {
		deleteDirectChildKey(body, "network")
	}
	return list.Content
}

// addPublishedEndpoints adds, per forward, the endpoint the deployment provides and its
// publication. An entry it cannot read is skipped; an authored entry of the same name wins.
func addPublishedEndpoints(body *yaml.Node, fwds []*yaml.Node) {
	readable := false
	for _, f := range fwds {
		if _, _, ok := parseDeployPin(f); ok {
			readable = true
		}
	}
	if !readable {
		return
	}
	provide := ensureMapping(body, "provide")
	endpoint := ensureMapping(provide, "endpoint")
	publish := ensureMapping(body, "publish")
	for _, f := range fwds {
		host, guest, ok := parseDeployPin(f)
		if !ok {
			continue
		}
		name := "port-" + strconv.Itoa(guest)
		if mappingValue(endpoint, name) == nil {
			ep := &yaml.Node{Kind: yaml.MappingNode, Style: yaml.FlowStyle}
			ep.Content = append(ep.Content, scalar("port"), &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.Itoa(guest)})
			endpoint.Content = append(endpoint.Content, scalar(name), ep)
		}
		if mappingValue(publish, name) == nil {
			pub := &yaml.Node{Kind: yaml.MappingNode, Style: yaml.FlowStyle}
			switch host {
			case "":
			case "auto":
				pub.Content = append(pub.Content, scalar("port"), scalar("auto"))
			default:
				pub.Content = append(pub.Content, scalar("port"), &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: host})
			}
			publish.Content = append(publish.Content, scalar(name), pub)
		}
	}
}

// ensureMapping returns m's mapping child key, creating an empty one when absent.
func ensureMapping(m *yaml.Node, key string) *yaml.Node {
	if v := mappingValue(m, key); v != nil && v.Kind == yaml.MappingNode {
		return v
	}
	v := &yaml.Node{Kind: yaml.MappingNode}
	m.Content = append(m.Content, scalar(key), v)
	return v
}

func reshapePublishEndpointsRec(n *yaml.Node, out io.Writer) bool {
	if n == nil {
		return false
	}
	changed := false
	switch n.Kind {
	case yaml.DocumentNode, yaml.SequenceNode:
		for _, c := range n.Content {
			if reshapePublishEndpointsRec(c, out) {
				changed = true
			}
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			key, val := n.Content[i].Value, n.Content[i+1]
			if val.Kind == yaml.MappingNode {
				if key == "candy" && candyPortsToEndpoints(val, out) {
					changed = true
				}
				if deploySubstrateKeys[key] && stripHostBoundPorts(val) {
					changed = true
				}
			}
		}
		for i := 1; i < len(n.Content); i += 2 {
			if reshapePublishEndpointsRec(n.Content[i], out) {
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
func candyPortsToEndpoints(body *yaml.Node, out io.Writer) bool {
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
			_, _ = fmt.Fprintf(out, "note: port %s:%d has no endpoint protocol word; set protocol: if it is http, mcp or grpc\n", e.scheme, e.port)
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
