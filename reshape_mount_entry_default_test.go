package migrate

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

// TestWriteMountEntryDefault proves the D-DEF-6 mount reshape: a pod or vm deployment whose
// composed box chain declares a mount point and whose mount map carries no entry default gains
// `mount: {default: {}}`; a deployment that already carries one (its own, a box's default, or a
// document default) and a deployment composing a box with no declared mount point are left
// alone; a non-pod/vm deployment kind is not visited; and a second pass is a no-op.
func TestWriteMountEntryDefault(t *testing.T) {
	src := `default:
  image_registry: ghcr.io/opencharly
app:
  candy:
    base: quay.io/fedora/fedora:43
    candy: [cached]
cached:
  candy:
    base: quay.io/fedora/fedora:43
    mount:
      cache:
        path: ~/.cache/app
plain:
  candy:
    base: quay.io/fedora/fedora:43
declared:
  pod:
    image: app
instance:
  pod:
    from: declared
parentbox:
  candy:
    base: quay.io/fedora/fedora:43
    candy: [cached]
childbox:
  candy:
    from: parentbox
childboxpod:
  pod:
    image: childbox
named:
  pod:
    image: app
    mount:
      cache: {type: bind, host: /var/tmp/cache}
own-default:
  pod:
    image: app
    mount:
      default: {type: bind, host: /var/tmp/cache}
nodirective:
  pod:
    image: plain
boxdefault:
  pod:
    image: appwithdefault
appwithdefault:
  candy:
    base: quay.io/fedora/fedora:43
    candy: [cached]
    default:
      mount:
        default: {}
`
	doc := parseDoc(t, src)
	if !writeMountEntryDefault(doc) {
		t.Fatal("first pass reported no change")
	}
	post := reparse(t, doc)
	for _, name := range []string{"declared", "named", "childboxpod"} {
		if !mountEntryDefault(post, name, "pod") {
			t.Errorf("%s gained no mount.default: %s", name, renderDoc(t, post))
		}
	}
	// An instance of a deployment inherits its origin's map: the origin is written once and the
	// instance needs no default of its own.
	if mountEntryDefault(post, "instance", "pod") {
		t.Errorf("instance gained a mount.default of its own; it inherits declared's: %s", renderDoc(t, post))
	}
	for _, name := range []string{"own-default", "nodirective", "boxdefault"} {
		if mappingValue(mappingValue(post, name), "pod") == nil {
			t.Fatalf("%s: pod body missing after the pass", name)
		}
		if !mountEntryDefault(post, name, "pod") && name == "own-default" {
			t.Errorf("%s lost the mounted body it already had", name)
		}
		if mountEntryDefault(post, name, "pod") && name != "own-default" {
			t.Errorf("%s gained mount.default but must not", name)
		}
	}
	if writeMountEntryDefault(reparse(t, doc)) {
		t.Error("second pass changed the document")
	}
}

// TestWriteMountEntryDefault_NamedOnlyDefaultsStillNeedTheEntryDefault: a `default:` block whose
// mount map names entries but carries no `default` key expands over nothing (D-DEF-6), so the
// deployment still needs its entry default — whether the block sits on the document or a box.
func TestWriteMountEntryDefault_NamedOnlyDefaultsStillNeedTheEntryDefault(t *testing.T) {
	const candies = `cached:
  candy:
    base: quay.io/fedora/fedora:43
    mount:
      cache:
        path: /var/cache/app
`
	for name, src := range map[string]string{
		"document": `default:
  mount:
    models: {name: models}
` + candies + `app:
  candy:
    base: quay.io/fedora/fedora:43
    candy: [cached]
web:
  pod:
    image: app
`,
		"box": candies + `app:
  candy:
    base: quay.io/fedora/fedora:43
    candy: [cached]
    default:
      mount:
        models: {name: models}
web:
  pod:
    image: app
`,
	} {
		t.Run(name, func(t *testing.T) {
			doc := parseDoc(t, src)
			if !writeMountEntryDefault(doc) {
				t.Fatalf("a named-only default supplies no entry default; the deployment must be rewritten:\n%s", renderDoc(t, doc))
			}
			if !mountEntryDefault(reparse(t, doc), "web", "pod") {
				t.Fatalf("web gained no mount.default:\n%s", renderDoc(t, doc))
			}
		})
	}
}

// mountEntryDefault reports whether name's kind body carries `mount: {default: {}}`.
func mountEntryDefault(root *yaml.Node, name, kind string) bool {
	body := mappingValue(mappingValue(root, name), kind)
	if body == nil || body.Kind != yaml.MappingNode {
		return false
	}
	m := mappingValue(body, "mount")
	if m == nil || m.Kind != yaml.MappingNode {
		return false
	}
	def := mappingValue(m, "default")
	return def != nil && def.Kind == yaml.MappingNode
}

// TestWriteMountEntryDefault_DocumentDefaultSuppliesMount: a document-level
// `default: {mount: …}` supplies the entry default for every deployment, so none is rewritten.
func TestWriteMountEntryDefault_DocumentDefaultSuppliesMount(t *testing.T) {
	src := `default:
  mount:
    default: {}
app:
  candy:
    base: quay.io/fedora/fedora:43
    candy: [cached]
cached:
  candy:
    base: quay.io/fedora/fedora:43
    mount:
      cache:
        path: /var/cache/app
web:
  pod:
    image: app
`
	doc := parseDoc(t, src)
	if writeMountEntryDefault(doc) {
		t.Fatalf("a document default mount must leave the deployments alone:\n%s", renderDoc(t, doc))
	}
}

// TestRunMigrations_MountEntryDefault drives the real engine table (not the hook alone): a
// project whose pod composes a box declaring a mount point gains `mount: {default: {}}`, the
// migration reports the applied step, and a second run is a no-op.
func TestRunMigrations_MountEntryDefault(t *testing.T) {
	dir := t.TempDir()
	src := `cachecandy:
  candy:
    description: a fixture layer that declares the cache mount point
    distro:
      fedora:
        package: [coreutils]
    mount:
      cache:
        path: ~/.cache/app
box:
  candy:
    description: the fixture box composing the cache mount point
    base: quay.io/fedora/fedora:43
    candy: [cachecandy]
web:
  pod:
    image: box
`
	if err := os.WriteFile(filepath.Join(dir, "charly.yml"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	changed, err := runMigrations(&MigrateContext{Dir: dir, Out: &out}, true)
	if err != nil {
		t.Fatalf("runMigrations: %v\n%s", err, out.String())
	}
	if !changed || !strings.Contains(out.String(), "applied mount-entry-default") {
		t.Fatalf("the mount-entry-default step did not apply:\n%s", out.String())
	}
	after, err := os.ReadFile(filepath.Join(dir, "charly.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(after), "default: {}") {
		t.Fatalf("the deployment gained no mount default:\n%s", after)
	}
	var out2 bytes.Buffer
	changed, err = runMigrations(&MigrateContext{Dir: dir, Out: &out2}, true)
	if err != nil {
		t.Fatalf("second runMigrations: %v\n%s", err, out2.String())
	}
	if changed || !strings.Contains(out2.String(), "nothing to migrate") {
		t.Fatalf("the second run was not a no-op:\n%s", out2.String())
	}
}
