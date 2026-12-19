package migrate

import (
	"go.yaml.in/yaml/v4"

	"github.com/opencharly/sdk/kit"
)

// reshape_port_relay.go — a relay is a program the candy runs. A candy's `port_relay: [<port>]`
// list becomes one `service:` entry per port, running `relay-wrapper <port>` from the socat candy,
// under the program name `relay-<port>`, and the list is deleted.
//
// The value moves from a list into entries of another list, which the declarative ops cannot
// express, so this is a Go hook.
func portRelayToService(doc *yaml.Node) bool {
	changed := false
	for _, body := range allMappings(doc) {
		relay := kit.MapValue(body, "port_relay")
		if relay == nil || relay.Kind != yaml.SequenceNode {
			continue
		}
		services := kit.MapValue(body, "service")
		if services == nil {
			services = &yaml.Node{Kind: yaml.SequenceNode}
			body.Content = append(body.Content, scalar("service"), services)
		}
		for _, port := range relay.Content {
			services.Content = append(services.Content, relayService(port.Value))
		}
		deleteDirectChildKey(body, "port_relay")
		changed = true
	}
	return changed
}

// relayService is the service entry that relays port from the guest interface to its loopback.
func relayService(port string) *yaml.Node {
	entry := &yaml.Node{Kind: yaml.MappingNode}
	for _, field := range [][2]string{
		{"name", "relay-" + port},
		{"exec", "/usr/local/bin/relay-wrapper " + port},
		{"restart", "always"},
		{"enable", "true"},
		{"scope", "system"},
	} {
		entry.Content = append(entry.Content, scalar(field[0]), scalar(field[1]))
	}
	return entry
}
