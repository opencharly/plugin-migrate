package migrate

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const boxTestRoot = `repo: github.com/opencharly/example
discover:
  - path: box
    recursive: true
`

// runBoxRow writes files into a temp project, runs the project hook, and applies its transform
// to each file, returning the changed files' YAML and the notices.
func runBoxRow(t *testing.T, files map[string]string) (map[string]string, string) {
	t.Helper()
	dir := t.TempDir()
	for rel, content := range files {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var notice strings.Builder
	r, err := reshapeBoxStartingPoint(&MigrateContext{Dir: dir, DryRun: true, Out: &notice})
	if err != nil {
		t.Fatalf("reshapeBoxStartingPoint: %v", err)
	}
	out := map[string]string{}
	for rel, content := range files {
		var doc yaml.Node
		if err := yaml.Unmarshal([]byte(content), &doc); err != nil {
			t.Fatalf("unmarshal %s: %v", rel, err)
		}
		if r.project(&doc) {
			b, err := yaml.Marshal(&doc)
			if err != nil {
				t.Fatal(err)
			}
			out[rel] = string(b)
		} else {
			out[rel] = content
		}
	}
	return out, notice.String()
}

func mustContain(t *testing.T, got, want, label string) {
	t.Helper()
	if !strings.Contains(got, want) {
		t.Errorf("%s: missing %q in:\n%s", label, want, got)
	}
}

func mustNotContain(t *testing.T, got, bad, label string) {
	t.Helper()
	if strings.Contains(got, bad) {
		t.Errorf("%s: unexpected %q in:\n%s", label, bad, got)
	}
}

// A box on an external image gets from: a new source node, which names a new os node carrying
// the os the box's distro: tags and build: format stood for; builder: becomes build_with:, and the
// retired fields leave.
func TestBoxStartingPoint_ExternalBaseGetsSourceAndOs(t *testing.T) {
	out, notice := runBoxRow(t, map[string]string{
		"charly.yml": boxTestRoot,
		"box/app/charly.yml": `app:
    candy:
        description: An app box
        base: quay.io/fedora/fedora:43
        build:
            - rpm
        builder:
            pixi: fedora-builder
        produce:
            - pixi
        distro:
            - fedora:43
            - fedora
`,
	})
	if notice != "" {
		t.Fatalf("unexpected notice: %s", notice)
	}
	got := out["box/app/charly.yml"]
	mustContain(t, got, "from: app-image", "box")
	mustContain(t, got, "build_with:", "box")
	mustContain(t, got, "pixi: fedora-builder", "box")
	for _, gone := range []string{"base:", "build:", "distro:", "produce:"} {
		mustNotContain(t, got, gone, "box")
	}
	mustContain(t, got, "app-image:", "source node")
	mustContain(t, got, "oci: quay.io/fedora/fedora:43", "source node")
	mustContain(t, got, "os: fedora-os", "source node")
	mustContain(t, got, "fedora-os:", "os node")
	mustContain(t, got, "family: fedora", "os node")
	mustContain(t, got, `version: "43"`, "os node")
	mustContain(t, got, "package_manager: dnf", "os node")
	mustContain(t, got, "container: supervisord", "os node init")
	mustContain(t, got, "system: systemd", "os node init")
}

// A box starting from another box keeps that ref as from:, loses the retired fields, and adds no
// source or os node; a namespace-qualified box ref is kept as a box ref.
func TestBoxStartingPoint_InternalBaseBecomesFrom(t *testing.T) {
	out, notice := runBoxRow(t, map[string]string{
		"charly.yml": boxTestRoot,
		"box/leaf/charly.yml": `leaf:
    base: app
    build:
        - rpm
    distro:
        - fedora
`,
		"box/nsbox/charly.yml": `nsbox:
    base: arch.arch
`,
	})
	if notice != "" {
		t.Fatalf("unexpected notice: %s", notice)
	}
	leaf := out["box/leaf/charly.yml"]
	mustContain(t, leaf, "from: app", "leaf")
	for _, gone := range []string{"base:", "build:", "distro:", "image:"} {
		mustNotContain(t, leaf, gone, "leaf")
	}
	ns := out["box/nsbox/charly.yml"]
	mustContain(t, ns, "from: arch.arch", "nsbox")
	mustNotContain(t, ns, "base:", "nsbox")
}

// Two boxes of the same family share one new os node; each gets its own source.
func TestBoxStartingPoint_SharedOsNodeAddedOnce(t *testing.T) {
	out, notice := runBoxRow(t, map[string]string{
		"charly.yml": boxTestRoot,
		"box/a/charly.yml": `a:
    base: quay.io/archlinux/archlinux:base
    build: [pac]
    distro: [arch]
`,
		"box/b/charly.yml": `b:
    base: quay.io/archlinux/archlinux:base
    build: [pac]
    distro: [arch]
`,
	})
	if notice != "" {
		t.Fatalf("unexpected notice: %s", notice)
	}
	osCount := strings.Count(out["box/a/charly.yml"], "\narch-os:") + strings.Count(out["box/b/charly.yml"], "\narch-os:")
	if osCount != 1 {
		t.Fatalf("arch-os node declared %d times, want 1:\n--- a ---\n%s\n--- b ---\n%s", osCount, out["box/a/charly.yml"], out["box/b/charly.yml"])
	}
	mustContain(t, out["box/a/charly.yml"], "from: a-image", "a")
	mustContain(t, out["box/b/charly.yml"], "from: b-image", "b")
	mustContain(t, out["box/a/charly.yml"], "os: arch-os", "a source")
	mustContain(t, out["box/b/charly.yml"], "os: arch-os", "b source")
}

// The less-specific distro tags become the os's inherit words; ubuntu carries its base_user.
func TestBoxStartingPoint_InheritAndBaseUser(t *testing.T) {
	out, notice := runBoxRow(t, map[string]string{
		"charly.yml": boxTestRoot,
		"box/cachy/charly.yml": `cachy:
    base: docker.io/cachyos/cachyos-v3:latest
    build: [pac]
    distro: [cachyos, arch]
`,
		"box/ubu/charly.yml": `ubu:
    base: ubuntu:26.04
    build: [deb]
    distro: [ubuntu:26.04, ubuntu]
`,
	})
	if notice != "" {
		t.Fatalf("unexpected notice: %s", notice)
	}
	c := out["box/cachy/charly.yml"]
	mustContain(t, c, "cachyos-os:", "cachy os")
	mustContain(t, c, "inherit:", "cachy os")
	mustContain(t, c, "    - arch", "cachy inherit word")
	mustContain(t, c, "package_manager: pacman", "cachy os")
	u := out["box/ubu/charly.yml"]
	mustContain(t, u, "ubuntu-os:", "ubuntu os")
	mustContain(t, u, "package_manager: apt", "ubuntu os")
	mustContain(t, u, "base_user: ubuntu", "ubuntu base_user")
}

// Bootstrap builder boxes, external bases with no distro tags, ambiguous build formats and
// unknown builder manager keys are left untouched and named in a notice.
func TestBoxStartingPoint_UnsupportedBoxesLeftWithNotice(t *testing.T) {
	files := map[string]string{
		"charly.yml": boxTestRoot,
		"box/boot/charly.yml": `boot:
    from: builder:pacstrap
    bootstrap_builder_image: arch-pacstrap-builder
    build: [pac]
    distro: [arch]
`,
		"box/amb/charly.yml": `amb:
    base: quay.io/x/y:1
    build: [rpm]
`,
		"box/multi/charly.yml": `multi:
    base: quay.io/x/y:1
    build: [pac, rpm]
    distro: [arch]
`,
		"box/badmgr/charly.yml": `badmgr:
    base: quay.io/x/y:1
    build: [pac]
    distro: [arch]
    builder:
        helm: helm-builder
`,
	}
	out, notice := runBoxRow(t, files)
	for rel, content := range files {
		if rel == "charly.yml" {
			continue
		}
		if out[rel] != content {
			t.Errorf("%s was changed:\n%s", rel, out[rel])
		}
	}
	for _, want := range []string{`box "boot"`, "bootstrap builder box", `box "amb"`, "no distro: tags", `box "multi"`, "not one format", `box "badmgr"`, "not a build-time manager"} {
		mustContain(t, notice, want, "notice")
	}
}

// A keyless box node (no candy: wrapper) migrates the same way.
func TestBoxStartingPoint_KeylessBox(t *testing.T) {
	out, notice := runBoxRow(t, map[string]string{
		"charly.yml": boxTestRoot,
		"box/web/charly.yml": `web:
    description: A web box
    base: quay.io/fedora/fedora:43
    build: [rpm]
    distro: [fedora:43, fedora]
`,
	})
	if notice != "" {
		t.Fatalf("unexpected notice: %s", notice)
	}
	got := out["box/web/charly.yml"]
	mustContain(t, got, "from: web-image", "box")
	mustContain(t, got, "web-image:", "source")
	mustContain(t, got, "fedora-os:", "os")
}

// The migration is idempotent: a second run changes nothing and returns no notices.
func TestBoxStartingPoint_Idempotent(t *testing.T) {
	first, notice := runBoxRow(t, map[string]string{
		"charly.yml": boxTestRoot,
		"box/app/charly.yml": `app:
    base: quay.io/fedora/fedora:43
    build: [rpm]
    distro: [fedora:43, fedora]
    builder:
        npm: fedora-builder
`,
	})
	if notice != "" {
		t.Fatalf("unexpected notice: %s", notice)
	}
	second, notice2 := runBoxRow(t, first)
	if notice2 != "" {
		t.Fatalf("second run notice: %s", notice2)
	}
	if second["box/app/charly.yml"] != first["box/app/charly.yml"] {
		t.Errorf("second run changed the file:\n--- first ---\n%s\n--- second ---\n%s", first["box/app/charly.yml"], second["box/app/charly.yml"])
	}
}

// The engine's migration table wires the step: runMigrations rewrites the box, adds the source
// and os nodes, writes the file, and a second run is a no-op.
func TestBoxStartingPoint_EngineWiresTheStep(t *testing.T) {
	dir := t.TempDir()
	boxPath := filepath.Join(dir, "box", "app", "charly.yml")
	if err := os.MkdirAll(filepath.Dir(boxPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "charly.yml"), []byte(boxTestRoot), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(boxPath, []byte(`app:
    candy:
        description: An app box
        base: quay.io/fedora/fedora:43
        build:
            - rpm
        builder:
            npm: fedora-builder
        distro:
            - fedora:43
            - fedora
`), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	changed, err := runMigrations(&MigrateContext{Dir: dir, Out: &out}, true)
	if err != nil {
		t.Fatalf("runMigrations: %v", err)
	}
	if !changed {
		t.Fatalf("runMigrations reported no change:\n%s", out.String())
	}
	data, err := os.ReadFile(boxPath)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	for _, want := range []string{"from: app-image", "build_with:", "app-image:", "fedora-os:", "package_manager: dnf"} {
		mustContain(t, got, want, "migrated file")
	}
	for _, gone := range []string{"base:", "build:", "distro:"} {
		mustNotContain(t, got, gone, "migrated file")
	}
	var out2 bytes.Buffer
	again, err := runMigrations(&MigrateContext{Dir: dir, Out: &out2}, true)
	if err != nil {
		t.Fatalf("second runMigrations: %v", err)
	}
	if again {
		t.Fatalf("second run changed the project:\n%s", out2.String())
	}
}
