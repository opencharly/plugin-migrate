package migrate

// reshape_box_starting_point.go — the box starting-point migration (DESIGN §14.1, D-SRC-2, D-IR-7).
//
// A box starts from a box or a source, named by `from:`, and its builders by `build_with:`. An
// authored box that still carries the retired starting-point fields is rewritten:
//   - `base:` becomes `from:`; a `base:` naming another box keeps its value, and a `base:` naming
//     an external image gets a `source` node beside the box (`oci:` the image, `os:` the os node
//     its `distro:` tags stood for) and `from:` naming that source;
//   - the os node carries the os the box's `distro:` tags stood for: family and version from the
//     most-specific tag, the package manager from its `build:` format, `inherit:` the less-specific
//     tags, `base_user:` the family's account where the old vocabulary declared one, and the
//     standard init pair (`supervisord` container, `systemd` system);
//   - `builder:` becomes `build_with:`, and `build:`, `distro:`, `produce:` and
//     `bootstrap_builder_image:` leave.
//
// Three kinds of box are left untouched and named in a notice (the content wave handles them by
// hand): a bootstrap builder box (`from: builder:<word>` or `bootstrap_builder_image:`, which
// migrates with the DESIGN builder-node form), a box with an external base and no `distro:` tags,
// and a box whose `build:` formats do not map to one package manager.

import (
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/opencharly/sdk/kit"
)

// boxBuildManagers are the build-time manager words that may key `build_with:` (DESIGN
// `_buildManagerWord`: the registry rows with time build).
var boxBuildManagers = map[string]bool{
	"npm": true, "cargo": true, "pip": true, "aur": true, "flatpak": true, "pixi": true, "mise": true,
}

// boxPackageManagers maps a box build format to the package manager that installs it.
var boxPackageManagers = map[string]string{
	"pac": "pacman",
	"deb": "apt",
	"rpm": "dnf",
}

// boxOsBaseUsers is the account the old vocabulary declared for a family; an os node carries one
// where the family had one, because `user_policy: auto` adopts it.
var boxOsBaseUsers = map[string]string{
	"ubuntu": "ubuntu",
}

// boxOsPlan describes the os node a migrated source names.
type boxOsPlan struct {
	name           string
	family         string
	version        string
	packageManager string
	inherit        []string
	baseUser       string
}

// boxPlan is the rewrite decided for one box node.
type boxPlan struct {
	from       string // the value `from:` takes: the box ref or the new source's name
	addSource  bool
	sourceName string
	oci        string
	osName     string
	addOs      bool // this box's document carries the new os node
	os         *boxOsPlan
}

// reshapeBoxStartingPoint is the project hook for the box-starting-point step: it reads the whole
// project first (node-name collisions and one shared os node per family), prints a notice for each
// box it leaves untouched, and returns the per-document transform.
func reshapeBoxStartingPoint(ctx *MigrateContext) (projectReshape, error) {
	docs := readProjectDocuments(ctx.Dir)
	existing := map[string]bool{}
	for _, d := range docs {
		for i := 0; i+1 < len(d.root.Content); i += 2 {
			existing[d.root.Content[i].Value] = true
		}
	}
	plans := map[string]boxPlan{}
	generatedOs := map[string]*boxOsPlan{}
	var notices []string
	for _, d := range docs {
		for i := 0; i+1 < len(d.root.Content); i += 2 {
			name := d.root.Content[i].Value
			body := boxBodyForMigration(d.root.Content[i+1])
			if body == nil || !boxNeedsMigration(body) {
				continue
			}
			p, notice, used := planBoxMigration(name, body, existing, generatedOs)
			if notice != "" {
				notices = append(notices, notice)
				continue
			}
			for _, n := range used {
				existing[n] = true
			}
			plans[name] = p
		}
	}
	if ctx.Out != nil {
		for _, n := range notices {
			fmt.Fprintln(ctx.Out, n)
		}
	}
	if len(plans) == 0 {
		return projectReshape{project: func(*yaml.Node) bool { return false }}, nil
	}
	transform := func(doc *yaml.Node) bool {
		root := kit.MappingRoot(doc)
		if root == nil {
			return false
		}
		var additions []*yaml.Node
		changed := false
		for i := 0; i+1 < len(root.Content); i += 2 {
			p, ok := plans[root.Content[i].Value]
			if !ok {
				continue
			}
			body := boxBodyForMigration(root.Content[i+1])
			if body == nil || !rewriteBoxBody(body, p) {
				continue
			}
			changed = true
			if p.addSource {
				additions = append(additions, yamlScalar(p.sourceName), sourceNodeValue(p))
			}
			if p.addOs {
				additions = append(additions, yamlScalar(p.os.name), osNodeValue(p.os))
			}
		}
		if len(additions) > 0 {
			root.Content = append(root.Content, additions...)
		}
		return changed
	}
	return projectReshape{project: transform}, nil
}

// boxBodyForMigration returns the mapping that carries a node's box fields: the `candy:` wrapper
// value while the legacy wrapper is still authored, else the node value itself when it carries a
// starting-point field.
func boxBodyForMigration(val *yaml.Node) *yaml.Node {
	if val == nil || val.Kind != yaml.MappingNode {
		return nil
	}
	if c := kit.MapValue(val, "candy"); c != nil && c.Kind == yaml.MappingNode {
		return c
	}
	for _, k := range []string{"base", "from", "build", "distro", "builder", "produce", "bootstrap_builder_image"} {
		if kit.MapValue(val, k) != nil {
			return val
		}
	}
	return nil
}

// boxNeedsMigration reports whether the box body still carries a retired starting-point field.
func boxNeedsMigration(body *yaml.Node) bool {
	for _, k := range []string{"base", "build", "distro", "builder", "produce", "bootstrap_builder_image"} {
		if kit.MapValue(body, k) != nil {
			return true
		}
	}
	if f := kit.MapValue(body, "from"); f != nil && f.Kind == yaml.ScalarNode && strings.HasPrefix(f.Value, "builder:") {
		return true
	}
	return false
}

// planBoxMigration decides one box's rewrite and its new nodes; a non-empty notice means the box
// is left untouched and the notice says why.
func planBoxMigration(name string, body *yaml.Node, existing map[string]bool, generatedOs map[string]*boxOsPlan) (boxPlan, string, []string) {
	notice := func(format string, a ...any) (boxPlan, string, []string) {
		return boxPlan{}, fmt.Sprintf("notice: box %q: ", name) + fmt.Sprintf(format, a...), nil
	}
	if bbi := kit.MapValue(body, "bootstrap_builder_image"); bbi != nil {
		return notice("bootstrap builder box (bootstrap_builder_image:) — left unchanged; it migrates with the DESIGN builder-node form")
	}
	if f := kit.MapValue(body, "from"); f != nil {
		if f.Kind == yaml.ScalarNode && strings.HasPrefix(f.Value, "builder:") {
			return notice("bootstrap builder box (from: %s) — left unchanged; it migrates with the DESIGN builder-node form", f.Value)
		}
		if boxNeedsMigration(body) {
			return notice("carries from: with retired starting-point fields — left unchanged for a manual migration")
		}
		return boxPlan{}, "", nil
	}
	baseNode := kit.MapValue(body, "base")
	if baseNode == nil {
		return notice("carries retired starting-point fields without base: — left unchanged for a manual migration")
	}
	if baseNode.Kind != yaml.ScalarNode || baseNode.Value == "" {
		return notice("base: is not a name or image reference — left unchanged")
	}
	base := baseNode.Value
	if bn := kit.MapValue(body, "builder"); bn != nil {
		if bn.Kind != yaml.MappingNode {
			return notice("builder: is not a mapping — left unchanged")
		}
		for i := 0; i+1 < len(bn.Content); i += 2 {
			if !boxBuildManagers[bn.Content[i].Value] {
				return notice("builder: names %q, which is not a build-time manager — left unchanged", bn.Content[i].Value)
			}
		}
	}
	// A base without "/" or ":" names a box (bare or namespace-qualified); an image reference
	// carries a registry path or a tag.
	external := strings.ContainsAny(base, "/:")
	if !external {
		return boxPlan{from: base}, "", nil
	}
	distroTags, ok := stringList(kit.MapValue(body, "distro"))
	if !ok || len(distroTags) == 0 {
		return notice("external base %q carries no distro: tags — choose its source and os node by hand; left unchanged", base)
	}
	formats, ok := stringList(kit.MapValue(body, "build"))
	if !ok || len(formats) == 0 {
		return notice("external base %q carries no build: format — choose its source and os node by hand; left unchanged", base)
	}
	formatSet := map[string]bool{}
	for _, f := range formats {
		formatSet[f] = true
	}
	var pm string
	if len(formatSet) != 1 {
		return notice("build formats %v are not one format — left unchanged", formats)
	}
	for f := range formatSet {
		m, ok := boxPackageManagers[f]
		if !ok {
			return notice("build format %q maps to no package manager — left unchanged", f)
		}
		pm = m
	}
	family, version, inherit := parseBoxDistroTags(distroTags)
	if family == "" {
		return notice("distro: tags %v name no family — left unchanged", distroTags)
	}
	osName := family + "-os"
	sourceName := name + "-image"
	if existing[sourceName] {
		return notice("the source node name %q is already taken — left unchanged", sourceName)
	}
	p := boxPlan{from: sourceName, addSource: true, sourceName: sourceName, oci: base, osName: osName}
	var used []string
	used = append(used, sourceName)
	if osPlan, gen := generatedOs[osName]; gen {
		p.os = osPlan
	} else if existing[osName] {
		// an os node of this name already exists in the project: the source names it
	} else {
		osPlan := &boxOsPlan{
			name:           osName,
			family:         family,
			version:        version,
			packageManager: pm,
			inherit:        inherit,
			baseUser:       boxOsBaseUsers[family],
		}
		generatedOs[osName] = osPlan
		p.os = osPlan
		p.addOs = true
		used = append(used, osName)
	}
	return p, "", used
}

// parseBoxDistroTags reads a box's `distro:` tag list (most specific first): the first tag names
// the family and its version (`debian:13`), and the tags after it that name another family are
// the os words the os extends (`cachyos, arch` → inherit arch).
func parseBoxDistroTags(tags []string) (family, version string, inherit []string) {
	family, version = splitBoxDistroTag(tags[0])
	seen := map[string]bool{family: true}
	for _, t := range tags[1:] {
		w, _ := splitBoxDistroTag(t)
		if w == "" || seen[w] {
			continue
		}
		seen[w] = true
		inherit = append(inherit, w)
	}
	return family, version, inherit
}

func splitBoxDistroTag(tag string) (string, string) {
	if w, v, ok := strings.Cut(tag, ":"); ok {
		return w, v
	}
	return tag, ""
}

// rewriteBoxBody rewrites one planned box body in place: base → from (to the source for an
// external base, the same value for a box), builder → build_with, and the retired fields leave.
func rewriteBoxBody(body *yaml.Node, p boxPlan) bool {
	changed := false
	out := make([]*yaml.Node, 0, len(body.Content))
	for i := 0; i+1 < len(body.Content); i += 2 {
		k, v := body.Content[i], body.Content[i+1]
		switch k.Value {
		case "base":
			k.Value = "from"
			if v.Kind == yaml.ScalarNode {
				v.Value = p.from
			}
			out = append(out, k, v)
			changed = true
		case "build", "distro", "produce", "bootstrap_builder_image":
			changed = true
		case "builder":
			k.Value = "build_with"
			out = append(out, k, v)
			changed = true
		default:
			out = append(out, k, v)
		}
	}
	body.Content = out
	return changed
}

// sourceNodeValue is the `source:` node for an external image: its `oci` origin and the os node.
func sourceNodeValue(p boxPlan) *yaml.Node {
	return yamlMap(
		yamlScalar("source"), yamlMap(
			yamlScalar("description"), yamlScalar(fmt.Sprintf("The %s image for box %s.", p.oci, p.sourceName[:len(p.sourceName)-len("-image")])),
			yamlScalar("oci"), yamlScalar(p.oci),
			yamlScalar("os"), yamlScalar(p.osName),
		),
	)
}

// osNodeValue is the `os:` node the box's distro tags stood for.
func osNodeValue(os *boxOsPlan) *yaml.Node {
	inner := []*yaml.Node{
		yamlScalar("description"), yamlScalar(fmt.Sprintf("The %s operating system.", os.family)),
		yamlScalar("family"), yamlScalar(os.family),
	}
	if os.version != "" {
		inner = append(inner, yamlScalar("version"), yamlScalar(os.version))
	}
	inner = append(inner,
		yamlScalar("package_manager"), yamlScalar(os.packageManager),
		yamlScalar("init"), yamlMap(
			yamlScalar("container"), yamlScalar("supervisord"),
			yamlScalar("system"), yamlScalar("systemd"),
		),
	)
	if len(os.inherit) > 0 {
		items := make([]*yaml.Node, 0, len(os.inherit))
		for _, w := range os.inherit {
			items = append(items, yamlScalar(w))
		}
		inner = append(inner, yamlScalar("inherit"), yamlSeq(items...))
	}
	if os.baseUser != "" {
		inner = append(inner, yamlScalar("base_user"), yamlScalar(os.baseUser))
	}
	return yamlMap(yamlScalar("os"), yamlMap(inner...))
}

// stringList reads a scalar or a sequence of scalars as strings.
func stringList(n *yaml.Node) ([]string, bool) {
	if n == nil {
		return nil, false
	}
	switch n.Kind {
	case yaml.ScalarNode:
		if n.Value == "" {
			return nil, false
		}
		return []string{n.Value}, true
	case yaml.SequenceNode:
		var out []string
		for _, c := range n.Content {
			if c.Kind != yaml.ScalarNode {
				return nil, false
			}
			out = append(out, c.Value)
		}
		return out, true
	}
	return nil, false
}

func yamlScalar(s string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s}
}

func yamlSeq(items ...*yaml.Node) *yaml.Node {
	return &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: items}
}

// yamlMap builds a mapping node from alternating key/value nodes.
func yamlMap(pairs ...*yaml.Node) *yaml.Node {
	return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: pairs}
}
