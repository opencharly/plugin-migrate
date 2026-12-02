package migrate

import (
	"strings"
	"testing"
)

// TestReshapePublishEndpoints proves the D-PUB rewrite: a candy's port list becomes its
// provided endpoints (udp → transport, http → protocol, an unmapped scheme carried as a
// comment), a vm's host-bound ssh port fields and a deployment's realized resolved_port are
// dropped, every unrelated `port:` key survives, and a second pass is a no-op.
func TestReshapePublishEndpoints(t *testing.T) {
	src := `svc:
  candy:
    description: svc
    candy: [base]
    port: [8080, "http:9090", "udp:47998", "tcp:5900"]
    plan:
      - check: listens
        port: 8080
web:
  candy:
    provide:
      endpoint:
        port-8080: {port: 8080, protocol: grpc}
    port: [8080, 18794]
k3s:
  vm:
    ssh:
      port: 2222
      port_auto: true
    resolved_port: 41000
arch:
  vm:
    ssh: {user: arch, port_auto: true}
`
	doc := parseDoc(t, src)
	if !reshapePublishEndpoints(doc) {
		t.Fatal("first pass reported no change")
	}
	out := renderDoc(t, doc)
	for _, want := range []string{
		"port-8080: {port: 8080}",
		"port-9090: {port: 9090, protocol: http}",
		"port-47998: {port: 47998, transport: udp}",
		"port-5900: {port: 5900} # was tcp:5900",
		"port-8080: {port: 8080, protocol: grpc}", // the authored endpoint wins
		"port-18794: {port: 18794}",
		"port: 8080\n", // the check step's verb input is untouched
		"candy: [base]",
		"ssh: {user: arch}",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	for _, gone := range []string{"port: [", "port_auto", "resolved_port", "2222", "ssh:\n      port"} {
		if strings.Contains(out, gone) {
			t.Errorf("retired %q survived in:\n%s", gone, out)
		}
	}
	if strings.Count(out, "ssh:") != 1 {
		t.Errorf("an ssh: mapping emptied by the rewrite must be removed:\n%s", out)
	}
	if reshapePublishEndpoints(doc) {
		t.Errorf("second pass changed the document:\n%s", renderDoc(t, doc))
	}
}
