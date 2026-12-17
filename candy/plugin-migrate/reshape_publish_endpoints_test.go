package migrate

import (
	"io"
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
	var note strings.Builder
	if !reshapePublishEndpoints(doc, &note) {
		t.Fatal("first pass reported no change")
	}
	if !strings.Contains(note.String(), "no endpoint protocol word") {
		t.Errorf("the scheme-less endpoint's note was not printed to the operator: %q", note.String())
	}
	out := renderDoc(t, doc)
	for _, want := range []string{
		"port-8080: {port: 8080}",
		"port-9090: {port: 9090, protocol: http}",
		"port-47998: {port: 47998, transport: udp}",
		"port-5900: {port: 5900}\n",               // exact line: the history note must not follow it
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
	if strings.Contains(out, "# was") {
		t.Errorf("the history note was written into the authored file:\n%s", out)
	}
	for _, gone := range []string{"port: [", "port_auto", "resolved_port", "2222", "ssh:\n      port"} {
		if strings.Contains(out, gone) {
			t.Errorf("retired %q survived in:\n%s", gone, out)
		}
	}
	if strings.Count(out, "ssh:") != 1 {
		t.Errorf("an ssh: mapping emptied by the rewrite must be removed:\n%s", out)
	}
	if reshapePublishEndpoints(doc, io.Discard) {
		t.Errorf("second pass changed the document:\n%s", renderDoc(t, doc))
	}
}

// TestDeployPortPinsToPublish proves a deployment's retired port pins become publish: entries named
// like the candy migration names the endpoint (port-<container>): a host:container pin keeps its
// host port, a bare container port is derived, auto stays auto, an authored publish entry wins, and
// a second pass is a no-op. The operator overlay that stopped loading carried exactly
// `port: ["8188:8188"]` (opencharly/opencharly#1390).
func TestDeployPortPinsToPublish(t *testing.T) {
	src := `comfyui-cdi:
  pod:
    image: comfyui
    port: ["8188:8188", 9000, "auto:7000"]
web:
  pod:
    publish: {port-80: {port: 41080}}
    port: ["8080:80"]
`
	doc := parseDoc(t, src)
	if !reshapePublishEndpoints(doc, io.Discard) {
		t.Fatal("first pass reported no change")
	}
	out := renderDoc(t, doc)
	for _, want := range []string{
		"port-8188: {port: 8188}",
		"port-9000: {}",
		"port-7000: {port: auto}",
		"port-80: {port: 41080}", // the authored entry wins over the pin
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "port: [") || strings.Contains(out, "8080") {
		t.Errorf("a retired pin survived:\n%s", out)
	}
	if reshapePublishEndpoints(doc, io.Discard) {
		t.Errorf("second pass changed the document:\n%s", renderDoc(t, doc))
	}
}

// TestHostStepsReachTheLocalDocument: every step that rewrites a deployment field the local
// document carries runs over it (touches_host). deploy-volume-path-removed did not, so an operator
// overlay kept its retired volume path: and stopped loading (opencharly/opencharly#1390).
func TestHostStepsReachTheLocalDocument(t *testing.T) {
	for _, name := range []string{"deploy-volume-path-removed", "publish-endpoints"} {
		found := false
		for _, m := range migrationTable {
			if m.Name == name {
				found = true
				if !m.TouchesHost {
					t.Errorf("%s must touch the host's local document", name)
				}
			}
		}
		if !found {
			t.Errorf("step %s not in the migration table", name)
		}
	}
}

// TestVmPortForwardsToEndpoints proves the retired vm network.port_forwards rewrite: a TEMPLATE's
// forwards move onto every vm deployment in the document made from it (a template carries no
// provide/publish), a deployment's own forwards are rewritten in place, the pinned host port is
// kept, an emptied network: is removed, an authored endpoint wins, and a second pass is a no-op.
// distro-cachyos's cachyos-vm (port_forwards: ["18765:18765"], four deployments from it) is the
// shape that kept charly's project from loading.
func TestVmPortForwardsToEndpoints(t *testing.T) {
	src := `cachyos-vm:
  vm:
    source: {kind: cloud_image, url: http://x}
    network:
      port_forwards: ["18765:18765"]
check-mcp-vm:
  vm:
    from: cachyos-vm
    disposable: true
check-other-vm:
  vm:
    from: cachyos-vm
    provide: {endpoint: {port-18765: {port: 18765, protocol: mcp}}}
own-vm:
  vm:
    from: some-template
    network:
      mode: user
      port_forwards: ["auto:6443"]
`
	doc := parseDoc(t, src)
	if !reshapePublishEndpoints(doc, io.Discard) {
		t.Fatal("first pass reported no change")
	}
	out := renderDoc(t, doc)
	for _, want := range []string{
		"port-18765: {port: 18765}",                // a deployment from the template: endpoint + publication
		"port-18765: {port: 18765, protocol: mcp}", // an authored endpoint wins
		"port-6443: {port: 6443}",                  // a deployment's own forward, in place
		"port-6443: {port: auto}",
		"mode: user", // a network: that keeps other keys stays
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "port_forwards") {
		t.Errorf("a retired port_forwards survived:\n%s", out)
	}
	if strings.Count(out, "network:") != 1 {
		t.Errorf("the template's emptied network: must be removed (only own-vm keeps one):\n%s", out)
	}
	if reshapePublishEndpoints(doc, io.Discard) {
		t.Errorf("second pass changed the document:\n%s", renderDoc(t, doc))
	}
}
