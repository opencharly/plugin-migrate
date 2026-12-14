package migrate

import (
	"path/filepath"
	"testing"
)

// TestPortRelayToService: each relayed port becomes a service after the candy's own, and a second
// run changes nothing.
func TestPortRelayToService(t *testing.T) {
	dir := writeProject(t, map[string]string{"charly.yml": "" +
		"gw:\n" +
		"    candy:\n" +
		"        port_relay:\n" +
		"            - 18789\n" +
		"        service:\n" +
		"            - name: gw\n" +
		"              exec: gw\n"})
	migrateTwice(t, dir, "")
	assertFile(t, filepath.Join(dir, "charly.yml"), ""+
		"gw:\n"+
		"    candy:\n"+
		"        service:\n"+
		"            - name: gw\n"+
		"              exec: gw\n"+
		"            - name: relay-18789\n"+
		"              exec: /usr/local/bin/relay-wrapper 18789\n"+
		"              restart: always\n"+
		"              enable: true\n"+
		"              scope: system\n")
}

// TestPortRelayToServiceWritesTheFirstService: a candy with no service gets the list.
func TestPortRelayToServiceWritesTheFirstService(t *testing.T) {
	doc := parseDoc(t, "cdp:\n    candy:\n        port_relay: [9222]\n")
	if !portRelayToService(doc) {
		t.Fatal("a port_relay list must be rewritten")
	}
	if portRelayToService(doc) {
		t.Fatal("the second run must change nothing")
	}
}
