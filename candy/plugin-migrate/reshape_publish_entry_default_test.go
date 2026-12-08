package migrate

import (
	"testing"

	"gopkg.in/yaml.v3"
)

// TestWritePublishEntryDefault proves the D-DEF-6 reshape: a pod or vm deployment that relied on
// the retired publish-all (no publish:, no port: pin, no default.publish anywhere in its visible
// chain) gains `publish: {default: {}}`; an authored publish, a port pin, a box/template without a
// publish, and a box or document default that already supplies publish are left alone; a
// non-pod/vm deployment kind is not visited; and a second pass is a no-op.
func TestWritePublishEntryDefault(t *testing.T) {
	src := `default:
  image_registry: ghcr.io/opencharly
app:
  candy:
    base: quay.io/fedora/fedora:43
    provide:
      endpoint:
        page: {port: 8080, protocol: http}
publishall:
  pod:
    image: app
explicit:
  pod:
    image: app
    publish:
      page: {port: 8080}
pinned:
  pod:
    image: app
    port: ["8080:8080"]
vm-all:
  vm:
    from: base-vm
base-vm:
  vm:
    source: {kind: cloud_image, distro: fedora}
boxdefault:
  pod:
    image: appwithdefault
appwithdefault:
  candy:
    base: quay.io/fedora/fedora:43
    default:
      publish:
        default: {}
k8s-all:
  kubernetes:
    from: a-cluster
`
	doc := parseDoc(t, src)
	if !writePublishEntryDefault(doc) {
		t.Fatal("first pass reported no change")
	}
	post := reparse(t, doc)
	if !entryDefault(post, "publishall", "pod") {
		t.Errorf("publishall gained no publish.default: %s", renderDoc(t, post))
	}
	if !entryDefault(post, "vm-all", "vm") {
		t.Errorf("vm-all gained no publish.default: %s", renderDoc(t, post))
	}
	for _, tc := range []struct{ name, kind string }{
		{"explicit", "pod"},       // an authored publish map wins
		{"pinned", "pod"},         // a retired port pin is an explicit intent
		{"boxdefault", "pod"},     // the origin box's default.publish already supplies the map
		{"k8s-all", "kubernetes"}, // pod/vm are the only sdk DeploymentPublish consumers
	} {
		if mappingValue(mappingValue(post, tc.name), tc.kind) == nil {
			t.Fatalf("%s: %s body missing after the pass", tc.name, tc.kind)
		}
		if entryDefault(post, tc.name, tc.kind) {
			t.Errorf("%s.%s gained publish.default but must not", tc.name, tc.kind)
		}
	}
	if writePublishEntryDefault(reparse(t, doc)) {
		t.Error("second pass changed the document")
	}
}

// TestWritePublishEntryDefault_DocumentDefaultSuppliesPublish: a document-level
// `default: {publish: …}` made every deployment's resolved map non-empty, so no deployment
// relied on the interim and none is rewritten.
func TestWritePublishEntryDefault_DocumentDefaultSuppliesPublish(t *testing.T) {
	src := `default:
  publish:
    default: {}
app:
  candy:
    base: quay.io/fedora/fedora:43
web:
  pod:
    image: app
`
	doc := parseDoc(t, src)
	if writePublishEntryDefault(doc) {
		t.Fatalf("a document default publish must leave the deployments alone:\n%s", renderDoc(t, doc))
	}
}

// TestWritePublishEntryDefault_BaseChainSuppliesPublish: a base box's default.publish is a step
// of the deployment's chain too.
func TestWritePublishEntryDefault_BaseChainSuppliesPublish(t *testing.T) {
	src := `base:
  candy:
    base: quay.io/fedora/fedora:43
    default:
      publish:
        default: {}
box:
  candy:
    from: base
web:
  pod:
    image: box
`
	doc := parseDoc(t, src)
	if writePublishEntryDefault(doc) {
		t.Fatalf("a base box's default publish must leave the deployment alone:\n%s", renderDoc(t, doc))
	}
}

// entryDefault reports whether name's kind body carries the empty `publish: {default: {}}`.
func entryDefault(root *yaml.Node, name, kind string) bool {
	body := mappingValue(mappingValue(root, name), kind)
	if body == nil || body.Kind != yaml.MappingNode {
		return false
	}
	pub := mappingValue(body, "publish")
	if pub == nil || pub.Kind != yaml.MappingNode {
		return false
	}
	def := mappingValue(pub, "default")
	return def != nil && def.Kind == yaml.MappingNode && len(def.Content) == 0
}

func reparse(t *testing.T, doc *yaml.Node) *yaml.Node {
	t.Helper()
	var out yaml.Node
	if err := yaml.Unmarshal([]byte(renderDoc(t, doc)), &out); err != nil {
		t.Fatalf("reparse rendered doc: %v", err)
	}
	if out.Kind == yaml.DocumentNode && len(out.Content) > 0 {
		return out.Content[0]
	}
	return &out
}
