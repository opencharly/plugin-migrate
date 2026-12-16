package migrate

// reshape_defaults_homes.go — the retired repository-wide `defaults:` block (DESIGN D-DEF-1,
// D-DEF-2, D-CANDY-10, D-STORE-15, D-STORE-16, D-DOC-2). DESIGN keeps no `defaults` block: "A box's
// own fields — its platform, user, tag, candies — are never defaulted". Every key the block
// carried therefore moves to the one home DESIGN gives it, and two table steps do the moving:
//
//   - defaults-to-local-section (touches_host): the build and operations tunables are the
//     MACHINE's, never a project's (D-DOC-2), so they leave the repository document and land in
//     the local document's `section.build` / `section.operations` (D-STORE-15, D-STORE-16), renamed
//     on the way (jobs → concurrency, stage_parallelism → action_concurrency with 0 → auto,
//     stage_parallelism_cap → action_concurrency_limit, buildkit → daemon, cache gha → ci,
//     keep_images / keep_check_runs → retention.image / retention.check_run). An authored local
//     value wins. A remote-cache run (project-only) drops them from the cache without writing
//     anywhere: another repository's tunables were never this host's.
//   - defaults-to-default-and-boxes: `registry` becomes the document's `default.image_registry`
//     (D-CANDY-10), and each box field is written onto every box whose resolved value would
//     otherwise change. The step replays the retired resolution (box → base chain → defaults →
//     fallback) against the new one (box → base chain → fallback) and inlines exactly the
//     difference: a tag or uid equal to the fallback is dropped, `build` and `distro` land on the
//     boxes whose own value and base chain are empty (a base box first, so its children inherit
//     it), `merge` lands everywhere it was absent (nil is not the defaults' value), `builder` lands
//     per key where no other rung supplies it, and `user` is never dropped (an authored user,
//     even "user", suppresses `user_policy: auto` adoption).
//
// `readiness` has no home in DESIGN (opencharly/spec#504), so a project carrying it fails the
// migration loudly instead of losing it. A box field nothing ever read (env, candy, plan, …) is
// dropped with the block, and `base` is dropped because no box could fall back to it: a candy is a
// box only when it carries `base:` or `from:` itself.
//
// Both steps need the whole project before they rewrite one document (a box in box/x/charly.yml
// takes its defaults from the root charly.yml), so both are projectHooks.

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/spec/spec"
)

const defaultsBlock = "defaults"

// defaultsTunableHome is each retired tunable's path inside the local document's `section:`.
var defaultsTunableHome = map[string][]string{
	"jobs":                  {"build", "concurrency"},
	"stage_parallelism":     {"build", "action_concurrency"},
	"stage_parallelism_cap": {"build", "action_concurrency_limit"},
	"context_ignore":        {"build", "context_ignore"},
	"cache":                 {"build", "cache"},
	"buildkit":              {"build", "daemon"},
	"keep_images":           {"operations", "retention", "image"},
	"keep_check_runs":       {"operations", "retention", "check_run"},
}

// defaultsTunableOrder is the order the tunables are written in: the sections' own field order.
var defaultsTunableOrder = []string{"jobs", "stage_parallelism", "stage_parallelism_cap", "context_ignore", "cache", "buildkit", "keep_images", "keep_check_runs"}

// defaultsBoxFields are the box fields the retired resolver read from `defaults:`, in the order
// they are written onto a box.
var defaultsBoxFields = []string{"platform", "tag", "distro", "build", "user", "uid", "gid", "user_policy", "network", "merge", "builder"}

// defaultsDropped are the keys that leave with the block and land nowhere: box fields no resolver
// ever read from `defaults:`, and `base`, which no box could fall back to.
var defaultsDropped = setOfWords(
	"base", "name", "description", "enabled", "from", "bootstrap_builder_image", "candy", "produce",
	"env", "env_file", "security", "init", "data_image", "bootc", "entrypoint", "cmd", "alias",
	"plan", "check_level", "shell",
)

// defaultsReadinessRefusal is the loud failure for `defaults.readiness`, which has no home yet.
func defaultsReadinessRefusal(where string) error {
	return fmt.Errorf("%s carries `defaults.readiness`, which has no home in DESIGN yet (opencharly/spec#504); "+
		"charly migrate will not drop it silently. Remove it by hand once you have recorded it on spec#504, then re-run `charly migrate`", where)
}

// ---------------------------------------------------------------------------
// reading the project
// ---------------------------------------------------------------------------

// projectDocument is one parsed YAML document of a candidate file.
type projectDocument struct {
	path string
	root *yaml.Node // the top-level mapping
}

// readProjectDocuments parses every document of every candidate file the engine walks. A file
// that does not parse is skipped, exactly as runDocMigration skips it.
func readProjectDocuments(dir string) []projectDocument {
	var out []projectDocument
	for _, path := range kit.OpUnifyCandidateFiles(dir) {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		dec := yaml.NewDecoder(strings.NewReader(string(data)))
		for {
			var doc yaml.Node
			if dec.Decode(&doc) != nil {
				break
			}
			if root := kit.MappingRoot(&doc); root != nil {
				out = append(out, projectDocument{path: path, root: root})
			}
		}
	}
	return out
}

// defaultsScope is one project's documents and its merged `defaults:`. The engine walks every
// YAML file under candy/ and box/, which can hold a whole nested project (a scratch fixture with
// its own charly.yml and its own `defaults:`), so a `defaults:` block in a charly.yml rules the
// documents below its own directory, and the nearest such charly.yml wins.
type defaultsScope struct {
	dir  string
	docs []projectDocument
	defs map[string]*yaml.Node
}

// readDefaultsScopes reads the project and splits its documents into scopes, the project root
// first. Every scope's `defaults:` is merged by collectDefaults.
func readDefaultsScopes(dir string) ([]projectDocument, []*defaultsScope, error) {
	docs := readProjectDocuments(dir)
	scopes := []*defaultsScope{{dir: filepath.Clean(dir)}}
	for _, d := range docs {
		if filepath.Base(d.path) == spec.UnifiedFileName && kit.MapValue(d.root, defaultsBlock) != nil {
			if sd := filepath.Dir(d.path); sd != scopes[0].dir && !slices.ContainsFunc(scopes, func(s *defaultsScope) bool { return s.dir == sd }) {
				scopes = append(scopes, &defaultsScope{dir: sd})
			}
		}
	}
	for _, d := range docs {
		owner := scopes[0]
		for _, sc := range scopes[1:] {
			if within(d.path, sc.dir) && len(sc.dir) > len(owner.dir) {
				owner = sc
			}
		}
		owner.docs = append(owner.docs, d)
	}
	for _, sc := range scopes {
		defs, err := collectDefaults(sc.docs)
		if err != nil {
			return nil, nil, err
		}
		sc.defs = defs
	}
	return docs, scopes, nil
}

// within reports whether path lies under dir.
func within(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// collectDefaults merges the documents' root `defaults:` mappings by key. Two documents giving
// one key different values cannot be merged honestly, so that is an error.
func collectDefaults(docs []projectDocument) (map[string]*yaml.Node, error) {
	out := map[string]*yaml.Node{}
	from := map[string]string{}
	for _, d := range docs {
		block := kit.MapValue(d.root, defaultsBlock)
		if block == nil {
			continue
		}
		if block.Kind != yaml.MappingNode {
			return nil, fmt.Errorf("%s: `defaults:` is not a mapping", d.path)
		}
		for i := 0; i+1 < len(block.Content); i += 2 {
			key, val := block.Content[i].Value, block.Content[i+1]
			if prev, ok := out[key]; ok && nodeText(prev) != nodeText(val) {
				return nil, fmt.Errorf("`defaults.%s` differs between %s and %s; make them agree, then re-run `charly migrate`", key, from[key], d.path)
			}
			out[key], from[key] = val, d.path
		}
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// defaults-to-local-section
// ---------------------------------------------------------------------------

// defaultsToLocalSection moves the build and operations tunables to the local document.
func defaultsToLocalSection(ctx *MigrateContext) (projectReshape, error) {
	_, scopes, err := readDefaultsScopes(ctx.Dir)
	if err != nil {
		return projectReshape{}, err
	}
	values := map[string]*yaml.Node{} // tunable key → the value written to the local document
	from := map[string]string{}
	for _, sc := range scopes {
		if _, ok := sc.defs["readiness"]; ok {
			return projectReshape{}, defaultsReadinessRefusal("the project in " + sc.dir)
		}
		for key, val := range sc.defs {
			if _, ok := defaultsTunableHome[key]; !ok {
				continue
			}
			v, err := tunableValue(key, val)
			if err != nil {
				return projectReshape{}, err
			}
			// One host has one local document: two projects of this tree asking it for different
			// values cannot both be honoured.
			if prev, ok := values[key]; ok && nodeText(prev) != nodeText(v) {
				return projectReshape{}, fmt.Errorf("`defaults.%s` differs between the projects in %s and %s, and the local document holds one value; make them agree, then re-run `charly migrate`", key, from[key], sc.dir)
			}
			values[key], from[key] = v, sc.dir
		}
	}
	// The local document's own `defaults:` (the per-host document once carried a `defaults:
	// {buildkit: …}`) folds into the same section, and wins over the project's value.
	if ctx.HostDeployPath != "" {
		if err := localDefaultsTunables(ctx.HostDeployPath, values); err != nil {
			return projectReshape{}, err
		}
	}
	project := func(doc *yaml.Node) bool { return dropTunables(kit.MappingRoot(doc)) }
	host := func(doc *yaml.Node) bool {
		root := kit.MappingRoot(doc)
		if root == nil {
			return false
		}
		changed := dropTunables(root)
		for _, k := range defaultsTunableOrder {
			if values[k] != nil && setIfAbsent(root, append([]string{"section"}, defaultsTunableHome[k]...), cloneBare(values[k])) {
				changed = true
			}
		}
		return changed
	}
	return projectReshape{project: project, host: host}, nil
}

// localDefaultsTunables reads the local document's own `defaults:` into values (its value wins).
// A key there that is not a tunable has no home in the local document, so it fails loudly.
func localDefaultsTunables(path string, values map[string]*yaml.Node) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil // no local document yet: nothing of its own to fold
	}
	var doc yaml.Node
	if yaml.Unmarshal(data, &doc) != nil {
		return nil
	}
	block := kit.MapValue(kit.MappingRoot(&doc), defaultsBlock)
	if block == nil || block.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(block.Content); i += 2 {
		key := block.Content[i].Value
		if key == "readiness" {
			return defaultsReadinessRefusal("the local document " + path)
		}
		if _, ok := defaultsTunableHome[key]; !ok {
			return fmt.Errorf("the local document %s carries `defaults.%s`, which has no home in the local document; move it by hand, then re-run `charly migrate`", path, key)
		}
		v, err := tunableValue(key, block.Content[i+1])
		if err != nil {
			return fmt.Errorf("the local document %s: %w", path, err)
		}
		values[key] = v
	}
	return nil
}

// tunableValue converts a retired tunable's value to its section shape.
func tunableValue(key string, val *yaml.Node) (*yaml.Node, error) {
	v := cloneBare(val)
	switch key {
	case "stage_parallelism":
		if v.Kind == yaml.ScalarNode && v.Value == "0" {
			v.Value, v.Tag = "auto", "" // 0 meant "auto": the host's CPU count, at most the limit
		}
	case "cache":
		if v.Kind == yaml.ScalarNode && v.Value == "gha" {
			v.Value = "ci" // the GitHub Actions cache is the CI cache (the build cache vocabulary)
		}
	case "keep_images", "keep_check_runs":
		if v.Kind == yaml.ScalarNode && v.Value == "0" {
			return nil, fmt.Errorf("`defaults.%s: 0` has no section value: retention is a count of at least 1 (#Retention); set the count you mean, then re-run `charly migrate`", key)
		}
	case "context_ignore":
		if v.Kind == yaml.SequenceNode { // the section's list is a set (#TextSet)
			seen := map[string]bool{}
			kept := v.Content[:0:0]
			for _, item := range v.Content {
				if item.Kind == yaml.ScalarNode && seen[item.Value] {
					continue
				}
				seen[item.Value] = true
				kept = append(kept, item)
			}
			v.Content = kept
		}
	}
	return v, nil
}

// dropTunables removes every tunable from root's `defaults:`, and the block when that empties it.
func dropTunables(root *yaml.Node) bool {
	block := childMapping(root, defaultsBlock)
	if block == nil {
		return false
	}
	changed := false
	for key := range defaultsTunableHome {
		if deleteDirectChildKey(block, key) {
			changed = true
		}
	}
	if changed && len(block.Content) == 0 {
		deleteDirectChildKey(root, defaultsBlock)
	}
	return changed
}

// setIfAbsent writes val at path under m, creating the mappings on the way, unless a value is
// already there (an authored local value wins). It reports whether it wrote.
func setIfAbsent(m *yaml.Node, path []string, val *yaml.Node) bool {
	for _, key := range path[:len(path)-1] {
		if v := kit.MapValue(m, key); v != nil && v.Kind != yaml.MappingNode {
			return false // an authored non-mapping: leave it for the schema to report
		}
		m = ensureMapping(m, key)
	}
	last := path[len(path)-1]
	if kit.MapValue(m, last) != nil {
		return false
	}
	m.Content = append(m.Content, scalar(last), val)
	return true
}

// ---------------------------------------------------------------------------
// defaults-to-default-and-boxes
// ---------------------------------------------------------------------------

// boxInfo is one box of the project, as the resolver saw it.
type boxInfo struct {
	name    string
	path    string // the file the box is authored in
	base    string // "" when the box's base is scratch (a `from:` builder or a data image)
	enabled bool
	own     map[string]*yaml.Node // the box's own value of each defaultsBoxFields key
	distro  []string              // the box's own distro, then whatever this migration adds
	build   []string              // the box's own build, then whatever this migration adds
	builder map[string]string     // the box's own builder map, then whatever this migration adds
	depth   int                   // local base hops to an external base (bases sort first)
}

// boxProject is the project's boxes and the import namespaces a base ref can name.
type boxProject struct {
	boxes   map[string]*boxInfo
	order   []*boxInfo // base boxes before the boxes built on them, then by name
	imports map[string]bool
}

// boxInlines is what the step writes onto one box: whole fields, and builder keys.
type boxInlines struct {
	values  map[string]*yaml.Node
	builder map[string]string
}

// defaultsToDefaultAndBoxes moves `registry` to `default.image_registry` and writes each box
// field onto the boxes whose resolved value would otherwise change.
func defaultsToDefaultAndBoxes(ctx *MigrateContext) (projectReshape, error) {
	docs, scopes, err := readDefaultsScopes(ctx.Dir)
	if err != nil {
		return projectReshape{}, err
	}
	for _, sc := range scopes {
		for key := range sc.defs {
			_, tunable := defaultsTunableHome[key]
			// `readiness` never reaches here: defaults-to-local-section, earlier in the table, refuses it.
			if !tunable && key != "registry" && !defaultsDropped[key] && !slices.Contains(defaultsBoxFields, key) {
				return projectReshape{}, fmt.Errorf("the project in %s: `defaults.%s` is not a field charly migrate knows a home for; move it by hand, then re-run `charly migrate`", sc.dir, key)
			}
		}
	}
	for _, d := range docs {
		if err := checkDefaultHome(d); err != nil {
			return projectReshape{}, err
		}
	}
	plan := map[string]*boxInlines{}
	p := readBoxProject(docs)
	for _, sc := range scopes {
		if len(sc.defs) == 0 {
			continue
		}
		if err := p.inlines(sc, plan); err != nil {
			return projectReshape{}, err
		}
	}
	project := func(doc *yaml.Node) bool {
		root := kit.MappingRoot(doc)
		if root == nil {
			return false
		}
		changed := false
		for i := 0; i+1 < len(root.Content); i += 2 {
			if in := plan[root.Content[i].Value]; in != nil {
				if body := boxBody(root.Content[i+1]); body != nil && in.writeOnto(body) {
					changed = true
				}
			}
		}
		if retireDefaultsBlock(root) {
			changed = true
		}
		return changed
	}
	return projectReshape{project: project}, nil
}

// checkDefaultHome refuses a document whose `default:` cannot take the registry: an ENTITY named
// `default` (the word is the document's directive now, so the entity must be renamed, and only its
// author knows the new name), or a `default.image_registry` that already names a different
// registry than `defaults.registry` (one of them would be lost).
func checkDefaultHome(d projectDocument) error {
	if kit.NodeShapedValue(kit.MapValue(d.root, "default")) {
		return fmt.Errorf("%s: an entity is named `default`, which is the document's `default:` directive now (DESIGN D-DEF-2); rename the entity (and every reference to it), then re-run `charly migrate`", d.path)
	}
	block := childMapping(d.root, defaultsBlock)
	reg := kit.MapValue(block, "registry")
	if block == nil || reg == nil {
		return nil
	}
	if existing := kit.MapValue(childMapping(d.root, "default"), "image_registry"); existing != nil && existing.Value != reg.Value {
		return fmt.Errorf("%s: `defaults.registry: %s` and `default.image_registry: %s` disagree; keep one, then re-run `charly migrate`", d.path, reg.Value, existing.Value)
	}
	return nil
}

// retireDefaultsBlock removes root's `defaults:`, leaving its registry as the document's
// `default.image_registry` in the block's place.
func retireDefaultsBlock(root *yaml.Node) bool {
	block := childMapping(root, defaultsBlock)
	if block == nil {
		return false
	}
	reg := kit.MapValue(block, "registry")
	if reg == nil {
		return deleteDirectChildKey(root, defaultsBlock)
	}
	if def := childMapping(root, "default"); def != nil {
		if kit.MapValue(def, "image_registry") == nil {
			def.Content = append(def.Content, scalar("image_registry"), cloneBare(reg))
		}
		return deleteDirectChildKey(root, defaultsBlock)
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == defaultsBlock {
			root.Content[i].Value = "default"
			root.Content[i+1] = &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{scalar("image_registry"), cloneBare(reg)}}
		}
	}
	return true
}

// boxBody returns a top-level entity's candy body when that candy is a box (it carries `base:`
// or `from:`, the box⊻layer marker), or nil.
func boxBody(entity *yaml.Node) *yaml.Node {
	body := childMapping(entity, "candy")
	if body == nil || (kit.MapValue(body, "base") == nil && kit.MapValue(body, "from") == nil) {
		return nil
	}
	return body
}

// readBoxProject collects every box and import namespace of the project.
func readBoxProject(docs []projectDocument) *boxProject {
	p := &boxProject{boxes: map[string]*boxInfo{}, imports: map[string]bool{}}
	for _, d := range docs {
		for _, ns := range importNamespaces(kit.MapValue(d.root, "import")) {
			p.imports[ns] = true
		}
		for i := 0; i+1 < len(d.root.Content); i += 2 {
			name := d.root.Content[i].Value
			body := boxBody(d.root.Content[i+1])
			if body == nil || reshapeDocDirectives[name] {
				continue
			}
			b := &boxInfo{name: name, path: d.path, enabled: true, own: map[string]*yaml.Node{}, builder: map[string]string{}}
			for _, f := range defaultsBoxFields {
				if v := kit.MapValue(body, f); v != nil {
					b.own[f] = v
				}
			}
			if v := kit.MapValue(body, "enabled"); v != nil && v.Value == "false" {
				b.enabled = false
			}
			dataImage := kit.MapValue(body, "data_image")
			if kit.MapValue(body, "from") == nil && (dataImage == nil || dataImage.Value != "true") {
				if v := kit.MapValue(body, "base"); v != nil {
					b.base = v.Value
				}
			}
			b.distro, b.build = nodeStrings(b.own["distro"]), nodeStrings(b.own["build"])
			if m := b.own["builder"]; m != nil && m.Kind == yaml.MappingNode {
				for j := 0; j+1 < len(m.Content); j += 2 {
					b.builder[m.Content[j].Value] = m.Content[j+1].Value
				}
			}
			p.boxes[name] = b
		}
	}
	for _, b := range p.boxes {
		b.depth = p.depthOf(b)
		p.order = append(p.order, b)
	}
	sort.Slice(p.order, func(i, j int) bool {
		if p.order[i].depth != p.order[j].depth {
			return p.order[i].depth < p.order[j].depth
		}
		return p.order[i].name < p.order[j].name
	})
	return p
}

// importNamespaces lists the namespaces an `import:` directive declares: a list of one-key
// mappings (`- arch: '@github.com/…'`) or one mapping of them.
func importNamespaces(imp *yaml.Node) []string {
	var out []string
	add := func(m *yaml.Node) {
		if m != nil && m.Kind == yaml.MappingNode {
			for i := 0; i+1 < len(m.Content); i += 2 {
				out = append(out, m.Content[i].Value)
			}
		}
	}
	if imp == nil {
		return nil
	}
	if imp.Kind == yaml.SequenceNode {
		for _, item := range imp.Content {
			add(item)
		}
	} else {
		add(imp)
	}
	return out
}

// depthOf counts the local base hops below b (a cycle stops the count).
func (p *boxProject) depthOf(b *boxInfo) int {
	seen := map[string]bool{b.name: true}
	depth := 0
	for cur := p.boxes[b.base]; cur != nil && !seen[cur.name]; cur = p.boxes[cur.base] {
		seen[cur.name] = true
		depth++
	}
	return depth
}

// chain walks a base chain the way spec's WalkBaseChainBuild / WalkBaseChainDistro do, over this
// project's boxes and the value get returns for each. known is false when the walk reaches a box
// of an imported namespace, which this project cannot see.
func (p *boxProject) chain(base string, get func(*boxInfo) []string) (value []string, known bool) {
	seen := map[string]bool{}
	for cur := base; cur != "" && !seen[cur]; {
		seen[cur] = true
		if ns, _, ok := spec.SplitNamespaceRef(cur); ok {
			return nil, !p.imports[ns] // an imported box is unseen; any other dotted ref is external
		}
		b := p.boxes[cur]
		if b == nil || !b.enabled {
			return nil, true
		}
		if v := get(b); len(v) > 0 {
			return v, true
		}
		cur = b.base
	}
	return nil, true
}

func (p *boxProject) internalBase(b *boxInfo) *boxInfo {
	if base := p.boxes[b.base]; base != nil && base.enabled {
		return base
	}
	return nil
}

// inlines decides what every box of one scope takes from that scope's retired defaults, adding to
// plan. A box's base chain may cross into another scope: the chain is the loader's, not the scope's.
func (p *boxProject) inlines(sc *defaultsScope, plan map[string]*boxInlines) error {
	defs := sc.defs
	var mine []*boxInfo // this scope's boxes, in base-first order
	for _, b := range p.order {
		if slices.ContainsFunc(sc.docs, func(d projectDocument) bool { return d.path == b.path }) {
			mine = append(mine, b)
		}
	}
	entry := func(b *boxInfo) *boxInlines {
		if plan[b.name] == nil {
			plan[b.name] = &boxInlines{values: map[string]*yaml.Node{}, builder: map[string]string{}}
		}
		return plan[b.name]
	}
	// The retired distro of every box, decided before anything is added, for the builder replay.
	oldDistro := map[string][]string{}
	oldDistroKnown := map[string]bool{}
	for _, b := range mine {
		oldDistro[b.name], oldDistroKnown[b.name] = p.retiredChainValue(b, defs["distro"], func(x *boxInfo) []string { return x.distro })
	}
	// build and distro: the box's own, else its base chain, else (retired) the defaults. A box
	// whose own value and chain are empty takes the default; bases go first, so a box built on
	// one inherits the value instead of repeating it.
	for _, f := range []struct {
		field string
		get   func(*boxInfo) *[]string
	}{{"distro", func(b *boxInfo) *[]string { return &b.distro }}, {"build", func(b *boxInfo) *[]string { return &b.build }}} {
		def := defs[f.field]
		if len(nodeStrings(def)) == 0 {
			continue
		}
		for _, b := range mine {
			if len(*f.get(b)) > 0 {
				continue
			}
			if v, known := p.chain(b.base, func(x *boxInfo) []string { return *f.get(x) }); !known || len(v) > 0 {
				continue // an imported base resolves in its own repository, which migrates itself
			}
			*f.get(b) = nodeStrings(def)
			entry(b).values[f.field] = def
		}
	}
	// The fields with no base chain: the box's own, else (retired) the defaults, else a fallback.
	for _, b := range mine {
		for _, field := range []string{"platform", "tag", "user", "uid", "gid", "user_policy", "network", "merge"} {
			def := defs[field]
			if def == nil || b.own[field] != nil || equalsFallback(field, def) {
				continue
			}
			entry(b).values[field] = def
		}
	}
	return p.inlineBuilder(mine, defs["builder"], oldDistro, oldDistroKnown, entry)
}

// retiredChainValue is the retired resolution of a chained field: own, else base chain, else the
// defaults' value. known is false when the chain leaves for an imported namespace.
func (p *boxProject) retiredChainValue(b *boxInfo, def *yaml.Node, get func(*boxInfo) []string) ([]string, bool) {
	if v := get(b); len(v) > 0 {
		return v, true
	}
	v, known := p.chain(b.base, get)
	if !known {
		return nil, false
	}
	if len(v) == 0 {
		v = nodeStrings(def)
	}
	return v, true
}

// equalsFallback reports whether a defaults value equals the resolver's own fallback, so dropping
// it changes nothing. `user` has none: an authored user, whatever its value, is what keeps
// `user_policy: auto` from adopting the distro's base user. `merge` has none either: its fallback
// is no merge at all.
func equalsFallback(field string, def *yaml.Node) bool {
	switch field {
	case "platform":
		return slices.Equal(nodeStrings(def), []string{"linux/amd64", "linux/arm64"})
	case "tag":
		return def.Value == "auto"
	case "uid", "gid":
		return def.Value == "1000"
	case "user_policy":
		return def.Value == "auto"
	case "network":
		return def.Value == ""
	}
	return false
}

// inlineBuilder replays the retired builder precedence (defaults → distro-keyed map → root-local
// base → own, self-references filtered) against the new one (the same without defaults) and adds
// to each box's own map exactly the keys whose value would otherwise change. A box's map is also a
// rung for others (its base's children, its distro's boxes), so the replay repeats until nothing
// changes; it only ever adds the retired value, so it ends.
func (p *boxProject) inlineBuilder(mine []*boxInfo, def *yaml.Node, oldDistro map[string][]string, oldKnown map[string]bool, entry func(*boxInfo) *boxInlines) error {
	if def == nil || def.Kind != yaml.MappingNode || len(def.Content) == 0 {
		return nil
	}
	defaults := map[string]string{}
	for i := 0; i+1 < len(def.Content); i += 2 {
		defaults[def.Content[i].Value] = def.Content[i+1].Value
	}
	// The retired rungs are read from the boxes as authored, before this migration adds anything.
	authoredBuilder := map[string]map[string]string{}
	authoredDistro := map[string][]string{}
	for _, b := range p.order {
		authoredBuilder[b.name] = copyMap(b.builder)
		authoredDistro[b.name] = nodeStrings(b.own["distro"])
	}
	retired := map[string]map[string]string{}
	for _, b := range mine {
		if !oldKnown[b.name] {
			if err := p.unknownDistroAgrees(b, defaults, authoredDistro, authoredBuilder); err != nil {
				return err
			}
		}
		retired[b.name] = p.effectiveBuilder(b, oldDistro[b.name], defaults, authoredDistro, authoredBuilder)
	}
	for changed := true; changed; {
		changed = false
		current := map[string][]string{}
		currentBuilder := map[string]map[string]string{}
		for _, b := range p.order {
			current[b.name], currentBuilder[b.name] = b.distro, b.builder
		}
		for _, b := range mine {
			now := p.effectiveBuilder(b, oldDistro[b.name], nil, current, currentBuilder)
			for k, v := range retired[b.name] {
				if now[k] == v {
					continue
				}
				b.builder[k] = v
				entry(b).builder[k] = v
				changed = true
			}
			for k := range now {
				if _, ok := retired[b.name][k]; !ok {
					return fmt.Errorf("box %q would gain builder key %q it never had (a distro-keyed builder map changed hands); set `builder:` on %q by hand, then re-run `charly migrate`", b.name, k, b.name)
				}
			}
		}
	}
	return nil
}

// unknownDistroAgrees decides a box whose distro comes from an imported namespace, which this
// project cannot see. Its distro-keyed rung is then one of this project's distro-keyed maps or
// none, and the replay takes "none" (the default fills every key its base and own map leave
// open). That is exact for every possible distro only when no distro-keyed map gives such a key a
// different value than the default; otherwise the box's builder is undecidable here and fails
// loudly.
func (p *boxProject) unknownDistroAgrees(b *boxInfo, defaults map[string]string, distro map[string][]string, builder map[string]map[string]string) error {
	supplied := copyMap(builder[b.name])
	if base := p.internalBase(b); base != nil {
		maps.Copy(supplied, builder[base.name])
	}
	for _, n := range slices.Sorted(maps.Keys(builder)) {
		if len(distro[n]) == 0 {
			continue
		}
		for _, k := range slices.Sorted(maps.Keys(builder[n])) {
			if dv, ok := defaults[k]; ok && dv != builder[n][k] && supplied[k] == "" {
				return fmt.Errorf("cannot decide box %q's builder for %s: its distro comes from an imported namespace, so its builder is `defaults.builder.%s: %s` or box %q's `%s: %s`, depending on that distro; set `builder: {%s: …}` on %q by hand, then re-run `charly migrate`",
					b.name, k, k, dv, n, k, builder[n][k], k, b.name)
			}
		}
	}
	return nil
}

// effectiveBuilder is spec.ResolveEffectiveBuilder over this project: defaults (nil in the new
// resolution) → the distro-keyed map (the first box by name, per distro tag, whose own distro
// carries the tag and whose map is non-empty) → a root-local enabled base's own map → the box's
// own map, with the self-references filtered.
func (p *boxProject) effectiveBuilder(b *boxInfo, distroTags []string, defaults map[string]string, distro map[string][]string, builder map[string]map[string]string) map[string]string {
	out := copyMap(defaults)
	names := make([]string, 0, len(p.boxes))
	for n := range p.boxes {
		names = append(names, n)
	}
	sort.Strings(names)
pick:
	for _, tag := range distroTags {
		for _, n := range names {
			if len(builder[n]) > 0 && slices.Contains(distro[n], tag) {
				maps.Copy(out, builder[n])
				break pick
			}
		}
	}
	if base := p.internalBase(b); base != nil {
		maps.Copy(out, builder[base.name])
	}
	maps.Copy(out, builder[b.name])
	for k, v := range out {
		if v == b.name {
			delete(out, k)
		}
	}
	return out
}

// writeOnto writes the inlines onto a box body: each field right after the box's `base:` /
// `from:` (or into its own `builder:` map), never over an authored value. It reports a change.
func (in *boxInlines) writeOnto(body *yaml.Node) bool {
	changed := false
	anchor := "base"
	if kit.MapValue(body, "base") == nil {
		anchor = "from"
	}
	for _, field := range defaultsBoxFields {
		val := in.values[field]
		if field == "builder" {
			if len(in.builder) > 0 && writeBuilderKeys(body, &anchor, in.builder) {
				changed = true
			}
			continue
		}
		if val == nil || kit.MapValue(body, field) != nil {
			continue
		}
		insertAfter(body, anchor, field, cloneBare(val))
		anchor = field
		changed = true
	}
	return changed
}

// writeBuilderKeys adds keys to the box's own builder map, creating it after anchor when absent.
func writeBuilderKeys(body *yaml.Node, anchor *string, keys map[string]string) bool {
	names := make([]string, 0, len(keys))
	for k := range keys {
		names = append(names, k)
	}
	sort.Strings(names)
	m := childMapping(body, "builder")
	if m == nil {
		if kit.MapValue(body, "builder") != nil {
			return false // an authored non-mapping: leave it for the schema to report
		}
		m = &yaml.Node{Kind: yaml.MappingNode}
		insertAfter(body, *anchor, "builder", m)
		*anchor = "builder"
	}
	changed := false
	for _, k := range names {
		if kit.MapValue(m, k) == nil {
			m.Content = append(m.Content, scalar(k), scalar(keys[k]))
			changed = true
		}
	}
	return changed
}

// insertAfter inserts key: val into m right after the anchor key (at the end when it is absent).
func insertAfter(m *yaml.Node, anchor, key string, val *yaml.Node) {
	at := len(m.Content)
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == anchor {
			at = i + 2
			break
		}
	}
	m.Content = slices.Insert(m.Content, at, scalar(key), val)
}

// ---------------------------------------------------------------------------
// node helpers
// ---------------------------------------------------------------------------

// nodeStrings reads a scalar or a list of scalars as a string list (`build: pac` is `[pac]`).
func nodeStrings(n *yaml.Node) []string {
	if n == nil {
		return nil
	}
	switch n.Kind {
	case yaml.ScalarNode:
		if n.Value == "" {
			return nil
		}
		return []string{n.Value}
	case yaml.SequenceNode:
		out := make([]string, 0, len(n.Content))
		for _, item := range n.Content {
			out = append(out, item.Value)
		}
		return out
	}
	return nil
}

// cloneBare deep-copies a node without its comments or position, so one value can be written into
// many places and no comment is repeated.
func cloneBare(n *yaml.Node) *yaml.Node {
	if n == nil {
		return nil
	}
	c := &yaml.Node{Kind: n.Kind, Style: n.Style, Tag: n.Tag, Value: n.Value, Anchor: n.Anchor, Alias: n.Alias}
	for _, child := range n.Content {
		c.Content = append(c.Content, cloneBare(child))
	}
	return c
}

// nodeText renders a node's value for comparison.
func nodeText(n *yaml.Node) string {
	out, err := yaml.Marshal(cloneBare(n))
	if err != nil {
		return ""
	}
	return string(out)
}

// copyMap returns a writable copy of m (a nil m gives an empty map).
func copyMap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	maps.Copy(out, m)
	return out
}
