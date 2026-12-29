package migrate

// engine.go — the shape-driven, VERSION-FREE declarative migration engine
// (`charly migrate`). There are no schema HEAD/floor and no version stamp: the
// authored `version:` field was removed from the schema, so a charly.yml still
// carrying it is an unknown field and fails closed-CUE. `charly migrate` is a
// pure, idempotent reshape pass. There are two moving parts:
//
//   1. A declarative migration TABLE (migrations.cue), validated at process start
//      against #Migration and interpreted by ONE generic op-walker. It is an
//      ORDERED list — steps run in declaration order and each MUST be idempotent.
//   2. A universal final `strip-version-stamp` step that removes the top-level and
//      per-entity `version:` keys a pre-cutover file may still carry.
//
// A future migration is DATA (rename_key / delete_key / remap_scalar / move_key) —
// zero new Go for the common case; a structural reshape registers one goHooks entry.

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
	cueerrors "cuelang.org/go/cue/errors"
	"gopkg.in/yaml.v3"

	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/spec/spec"
)

// migCtx is the plugin-local CUE context (this plugin owns the migration engine, so it
// no longer shares charly's core cueSchemaCtx). migrationSchema is #Migration compiled
// standalone from this plugin's OWN schema/migration.cue (embedded below — a plugin-only
// schema living in its plugin per the kernel/plugin boundary law, not the SDK contract) —
// it pulls neither charly's full ingress schema nor any SDK version def (there is none).

//go:embed schema/migration.cue
var migrationSchemaCUE []byte

var (
	migCtx          = cuecontext.New()
	migrationSchema = compileMigrationDefs()
)

func compileMigrationDefs() cue.Value {
	v := migCtx.CompileString(string(migrationSchemaCUE))
	if v.Err() != nil {
		panic(fmt.Sprintf("compileMigrationDefs: #Migration schema does not compile: %v", cueerrors.Details(v.Err(), nil)))
	}
	return v
}

// migrationsCUE is the declarative migration table (charly/migrations.cue). It is
// engine DATA, not ingress schema — it lives outside sdk/schema/ so it never
// enters the spec codegen / vocab concatenation.
//
//go:embed migrations.cue
var migrationsCUE []byte

// migration is one decoded table step. Exactly one of Ops / Apply is set.
type migration struct {
	Name        string
	TouchesHost bool
	// HostConfig selects the per-host file a TouchesHost step rewrites: "overlay"
	// (the default — spec.DeployConfig at ~/.config/charly/charly.yml) or
	// "runtime_config" (hostenv.RuntimeConfig at ~/.config/charly/config.yml).
	HostConfig string
	Ops        []migrationOp
	Apply      string // names a goHooks entry (the structural-reshape escape hatch)
}

// migrationOp is one declarative op. The relevant fields depend on Op (validated
// against #MigrationOp's closed arms in migration.cue before decode).
type migrationOp struct {
	Op         string `json:"op"`
	From       string `json:"from"`
	To         string `json:"to"`
	Key        string `json:"key"`
	Scope      string `json:"scope"`
	UnderKind  string `json:"under_kind"`
	FromParent string `json:"from_parent"`
	ToParent   string `json:"to_parent"`
	Parent     string `json:"parent"`
	Value      string `json:"value"`
}

// goHooks holds the structural-reshape escape hatches a declarative step names via
// `apply:`. Registered HERE in the literal (never via init() — the migrationTable
// var below validates hook names during var initialization, which precedes every
// init() but follows this literal in dependency order).
var goHooks = map[string]func(*yaml.Node) bool{
	"compactNodeForm":          compactNodeForm,          // the schema-compaction reshaper (reshape_compact.go)
	"stripCandyLibvirtField":   stripCandyLibvirtField,   // candy-level libvirt: field removal (reshape_strip_candy_libvirt.go)
	"stripDeployShellOverlay":  stripDeployShellOverlay,  // deploy-scope shell: overlay field removal (reshape_strip_deploy_shell.go)
	"installTemplateToPhases":  installTemplateToPhases,  // format/builder install_template → phase.install.container move (reshape_install_template_to_phases.go)
	"reshapeGraphicsGL":        reshapeGraphicsGL,        // vm libvirt.devices.graphics[].gl scalar → {enable} mapping (reshape_graphics_gl.go)
	"recordFieldToInstrument":  recordFieldToInstrument,  // deploy record: field → instrument: entry harvest (reshape_record_field.go)
	"unrollGroupDeploy":        unrollGroupDeploy,        // targetless deploy group: node → primary substrate + deploy-level siblings (reshape_group_deploy.go)
	"reshapeDeployCPU":         reshapeDeployCPU,         // deploy override cpus: → cpu: direct-child rename, path-scoped (reshape_deploy_cpu.go)
	"rekeyLegacyVMOverlay":     rekeyLegacyVMOverlay,     // per-host overlay legacy vm:<identity> deploy keys → drop-on-twin / hard-error (reshape_rekey_vm_overlay.go)
	"reshapePipelineLobster":   reshapePipelineLobster,   // legacy kind:pipeline stages: grammar → lobster steps:/verb-sugar grammar (reshape_pipeline_lobster.go)
	"retireEmptyGroupNode":     retireEmptyGroupNode,     // barren `group:` node with nothing to promote → retired (reshape_retire_empty_group.go)
	"stripDeployVolumePath":    stripDeployVolumePath,    // deploy volume placement `path:` removal (reshape_deploy_volume_path.go)
	"reshapePackagingVariant":  reshapePackagingVariant,  // packaging variants/plugins/formats.depends/default_variant → depend + variant{plugin} (reshape_packaging_variant.go)
	"reshapeCandyVolumeMount":  reshapeCandyVolumeMount,  // candy volume: [{name,path,sharing}] → mount: {name: {path}}; shared → default mount name (reshape_candy_volume_mount.go)
	"reshapeSharedMountLease":  reshapeSharedMountLease,  // a key-named shared store over a lease-less mount point → lease: shared, <candy>-<key> (reshape_shared_mount_lease.go)
	"envDefaultToEnvUse":       envDefaultToEnvUse,       // pod template env_default: {K: V} → env: {K: {default: V}} (reshape_env_default.go)
	"writePublishEntryDefault": writePublishEntryDefault, // D-DEF-6 entry default on a pod/vm deployment with no publish source of its own (reshape_publish_entry_default.go)
	"writeMountEntryDefault":   writeMountEntryDefault,   // D-DEF-6 entry default on a pod/vm deployment composing a box that declares mount points (reshape_mount_entry_default.go)
	"portRelayToService":       portRelayToService,       // candy port_relay: list → one relay service entry per port (reshape_port_relay.go)
	"pluginKeyToWord":          pluginKeyToWord,          // plugin: entries keyed plugin-<word> → the word of their repo (reshape_plugin_key.go)
	"reshapeServiceListToMap":  reshapeServiceListToMap,  // candy service: list of #CandyService entries → DESIGN's map keyed by name (reshape_service_list_to_map.go)
	"reshapeNeedUseRows":       reshapeNeedUseRows,       // need/use nesting.userns → isolation.userns, container/vm dropped, mount refused (reshape_need_use_nesting_mount.go)
}

// projectReshape is what a project hook hands the engine: the transform for the project's own
// documents and the one for the per-host document a touches_host step rewrites. A project-only
// step leaves host nil.
type projectReshape struct {
	project func(*yaml.Node) bool
	host    func(*yaml.Node) bool
}

// projectHooks holds the reshapes that cannot be decided one document at a time: they READ the
// whole project first (every candidate document, and the per-host document when the run has one)
// and only then rewrite each document. A step names one through `apply:` exactly like a goHooks
// entry. The hook runs once per step, before any document of that step is written, so its error is
// the step failing loudly with nothing half-written by it.
var projectHooks = map[string]func(*MigrateContext) (projectReshape, error){
	"defaultsToLocalSection":    defaultsToLocalSection,      // defaults: build/operations tunables → the local document's section: (reshape_defaults_homes.go)
	"defaultsToDefaultAndBoxes": defaultsToDefaultAndBoxes,   // defaults: registry → default.image_registry; box fields → each box (reshape_defaults_homes.go)
	"adoptDeployedVolumes":      adoptDeployedVolumes,        // the named volumes a deployed unit mounts → mount.<key>.name in the per-host document (reshape_adopt_deployed_volumes.go)
	"deployVolumeListToMount":   deployVolumeListToMount,     // a per-host volume: list → the entry's mount: map, each store kept (reshape_deploy_volume_list.go)
	"reshapePublishEndpoints":   reshapePublishEndpointsHook, // candy port: → provide.endpoint; a scheme-less note prints to the run's writer (reshape_publish_endpoints.go)
	"placeAdoptedVolumes":       placeAdoptedVolumes,         // the volume node of an adopted name (reshape_place_adopted_volumes.go)
	"authorDocIdentity":         authorDocIdentity,           // skill location/description/agent/trigger and marketplace metadata/bundle (reshape_doc_identity.go)
}

// hookRegistered reports whether an `apply:` name is a registered hook of either kind.
func hookRegistered(name string) bool {
	if _, ok := goHooks[name]; ok {
		return true
	}
	_, ok := projectHooks[name]
	return ok
}

// migrationTable is the validated, declaration-ordered step list, loaded once at
// process start. A malformed table panics here (fail-fast, like registerCueKind).
var migrationTable = loadMigrationTable()

// loadMigrationTable compiles migrations.cue, validates each entry against
// #Migration (from the compiled plugin schema), enforces exactly-one ops/apply + a
// registered hook name, and decodes. The table is a plain ordered list — there is no
// version to validate.
func loadMigrationTable() []migration {
	v := migCtx.CompileString(string(migrationsCUE))
	if v.Err() != nil {
		panic(fmt.Sprintf("migrations.cue failed to compile: %v", cueerrors.Details(v.Err(), nil)))
	}
	list := v.LookupPath(cue.ParsePath("migrations"))
	if !list.Exists() {
		panic("migrations.cue: missing top-level `migrations:` list")
	}
	migDef := migrationSchema.LookupPath(cue.ParsePath("#Migration"))
	if migDef.Err() != nil {
		panic(fmt.Sprintf("#Migration schema not found: %v", migDef.Err()))
	}
	iter, err := list.List()
	if err != nil {
		panic(fmt.Sprintf("migrations.cue: `migrations:` is not a list: %v", err))
	}
	var out []migration
	for i := 0; iter.Next(); i++ {
		elem := iter.Value()
		if verr := elem.Unify(migDef).Validate(cue.Concrete(true)); verr != nil {
			panic(fmt.Sprintf("migrations.cue: step %d invalid: %v", i, cueerrors.Details(verr, nil)))
		}
		var raw struct {
			Name        string        `json:"name"`
			TouchesHost bool          `json:"touches_host"`
			HostConfig  string        `json:"host_config"`
			Ops         []migrationOp `json:"ops"`
			Apply       string        `json:"apply"`
		}
		if derr := elem.Decode(&raw); derr != nil {
			panic(fmt.Sprintf("migrations.cue: step %d decode: %v", i, derr))
		}
		if raw.Name == "" {
			panic(fmt.Sprintf("migrations.cue: step %d has an empty name", i))
		}
		if (len(raw.Ops) > 0) == (raw.Apply != "") {
			panic(fmt.Sprintf("migrations.cue: step %q must set EXACTLY one of `ops:` or `apply:`", raw.Name))
		}
		if raw.Apply != "" {
			if !hookRegistered(raw.Apply) {
				panic(fmt.Sprintf("migrations.cue: step %q names unknown Go hook %q (register it in goHooks or projectHooks)", raw.Name, raw.Apply))
			}
		}
		if raw.HostConfig == "" {
			raw.HostConfig = "overlay" // CUE default, applied here too for a direct struct decode
		}
		if !raw.TouchesHost && raw.HostConfig != "overlay" {
			panic(fmt.Sprintf("migrations.cue: step %q sets host_config=%q without touches_host — a project-only step has no per-host file", raw.Name, raw.HostConfig))
		}
		out = append(out, migration{Name: raw.Name, TouchesHost: raw.TouchesHost, HostConfig: raw.HostConfig, Ops: raw.Ops, Apply: raw.Apply})
	}
	return out
}

// runMigrations applies EVERY table step in declaration order to the project files
// (and, unless projectOnly, to the per-host file a touches_host step names via
// host_config), then runs the universal strip-version-stamp step. Each step is
// idempotent, so running the whole set is a no-op on an already-current file. Returns
// whether anything changed.
func runMigrations(ctx *MigrateContext, projectOnly bool) (bool, error) {
	if ctx == nil {
		return false, errors.New("migrate: nil context")
	}
	out := ctx.Out
	if out == nil {
		out = io.Discard
	}

	rootPath := filepath.Join(ctx.Dir, spec.UnifiedFileName)
	if _, err := os.ReadFile(rootPath); err != nil {
		if os.IsNotExist(err) {
			_, _ = fmt.Fprintf(out, "no %s in %s — nothing to migrate\n", spec.UnifiedFileName, ctx.Dir)
			return false, nil
		}
		return false, fmt.Errorf("reading %s: %w", rootPath, err)
	}

	var applied []string
	for _, m := range migrationTable {
		reshape, terr := buildTransform(m, ctx)
		if terr != nil {
			return len(applied) > 0, terr
		}
		transform := reshape.project
		files, ferr := runDocMigration(ctx.Dir, ctx.Dir, ctx.DryRun, kit.OpUnifyCandidateFiles, transform, ctx.Out)
		if ferr != nil {
			return len(applied) > 0, ferr
		}
		hostChanged := false
		if m.TouchesHost && !projectOnly && reshape.host != nil {
			transform = reshape.host
			switch m.HostConfig {
			case "runtime_config":
				hostChanged, ferr = migrateHostRuntimeConfigDoc(ctx, transform)
			default: // "overlay" — the pre-existing host surface
				hostChanged, ferr = migrateHostOverlayDoc(ctx, transform)
			}
			if ferr != nil {
				return len(applied) > 0, ferr
			}
		}
		if len(files) > 0 || hostChanged {
			applied = append(applied, m.Name)
			_, _ = fmt.Fprintf(out, "applied %s\n", m.Name)
		}
	}
	stripped, serr := stripVersionStamp(ctx, projectOnly)
	if serr != nil {
		return len(applied) > 0, serr
	}
	if len(stripped) > 0 {
		applied = append(applied, "strip-version-stamp")
		_, _ = fmt.Fprintf(out, "applied strip-version-stamp\n")
	}
	if len(applied) > 0 {
		_, _ = fmt.Fprintf(out, "migrated\n")
	} else {
		_, _ = fmt.Fprintf(out, "nothing to migrate\n")
	}
	return len(applied) > 0, nil
}

// buildTransform returns a step's transforms: the generic op-walker for a declarative step, the
// named Go hook for an `apply:` step (the same transform for the project and the per-host
// document), or what a project hook decides after reading the whole project.
func buildTransform(m migration, ctx *MigrateContext) (projectReshape, error) {
	if m.Apply != "" {
		if hook, ok := goHooks[m.Apply]; ok {
			return projectReshape{project: hook, host: hook}, nil
		}
		factory, ok := projectHooks[m.Apply]
		if !ok {
			return projectReshape{}, fmt.Errorf("migration %q: unknown Go hook %q", m.Name, m.Apply)
		}
		r, err := factory(ctx)
		if err != nil {
			return projectReshape{}, fmt.Errorf("migration %q: %w", m.Name, err)
		}
		return r, nil
	}
	ops := m.Ops
	walk := func(doc *yaml.Node) bool {
		root := kit.MappingRoot(doc)
		if root == nil {
			return false
		}
		changed := false
		for _, op := range ops {
			if applyOp(root, op) {
				changed = true
			}
		}
		return changed
	}
	return projectReshape{project: walk, host: walk}, nil
}

// applyOp applies one declarative op to the target mappings selected by its scope /
// under_kind. Returns whether anything changed.
func applyOp(root *yaml.Node, op migrationOp) bool {
	changed := false
	for _, m := range opTargetMappings(root, op) {
		if applyOpToMapping(m, op) {
			changed = true
		}
	}
	return changed
}

// opTargetMappings selects the mapping nodes an op applies to:
//   - under_kind K: every mapping that is (or is nested within) an entity value
//     carrying a direct `K:` discriminator key;
//   - scope root: the document root mapping only;
//   - scope any (default): every mapping in the tree.
func opTargetMappings(root *yaml.Node, op migrationOp) []*yaml.Node {
	if op.Parent != "" {
		return parentMappings(root, op.Parent)
	}
	if op.UnderKind != "" {
		var out []*yaml.Node
		var rec func(n *yaml.Node, inside bool)
		rec = func(n *yaml.Node, inside bool) {
			if n == nil {
				return
			}
			switch n.Kind {
			case yaml.MappingNode:
				here := inside || mappingHasKey(n, op.UnderKind)
				if here {
					out = append(out, n)
				}
				for i := 0; i+1 < len(n.Content); i += 2 {
					rec(n.Content[i+1], here)
				}
			case yaml.DocumentNode, yaml.SequenceNode:
				for _, c := range n.Content {
					rec(c, inside)
				}
			}
		}
		rec(root, false)
		return out
	}
	if op.Scope == "root" {
		return []*yaml.Node{root}
	}
	return allMappings(root)
}

// applyOpToMapping applies an op to a single mapping node (comment-preserving).
func applyOpToMapping(m *yaml.Node, op migrationOp) bool {
	if m == nil || m.Kind != yaml.MappingNode {
		return false
	}
	switch op.Op {
	case "rename_key":
		// Under an under_kind scope where the renamed key IS the kind, the mapping's
		// first key is the kind DISCRIMINATOR of the entity that established the
		// scope (compact node form: first child key = kind). It must never be
		// renamed — only same-named fields nested inside the entity (e.g. the
		// deploy-knobs block) are. Skip it; a mapping whose first key is not the
		// kind is a plain nested field map and searches from index 0 as usual.
		start := 0
		if op.UnderKind != "" && op.From == op.UnderKind && len(m.Content) >= 2 && m.Content[0].Value == op.From {
			start = 2
		}
		for i := start; i+1 < len(m.Content); i += 2 {
			if m.Content[i].Value == op.From {
				m.Content[i].Value = op.To
				return true
			}
		}
	case "delete_key":
		for i := 0; i+1 < len(m.Content); i += 2 {
			if m.Content[i].Value == op.Key {
				// carry the deleted key's head comment onto the following key so a
				// section banner is not lost.
				if i+2 < len(m.Content) && m.Content[i].HeadComment != "" && m.Content[i+2].HeadComment == "" {
					m.Content[i+2].HeadComment = m.Content[i].HeadComment
				}
				m.Content = append(m.Content[:i], m.Content[i+2:]...)
				return true
			}
		}
	case "remap_scalar":
		return remapScalarDirectChild(m, op.Key, op.From, op.To)
	case "remove_list_value":
		return removeListValueDirectChild(m, op.Key, op.Value)
	case "move_key":
		from := childMapping(m, op.FromParent)
		to := childMapping(m, op.ToParent)
		if from == nil || to == nil {
			return false
		}
		for i := 0; i+1 < len(from.Content); i += 2 {
			if from.Content[i].Value == op.Key {
				k, v := from.Content[i], from.Content[i+1]
				from.Content = append(from.Content[:i:i], from.Content[i+2:]...)
				to.Content = append(to.Content, k, v)
				return true
			}
		}
	}
	return false
}

// parentMappings returns every mapping that is the value of a key named parent, at any depth,
// so an op can act on a field only where it is a direct child of that parent (a `pull_policy`
// under `placement:`, a `run` under `engine:`) and never on a same-named field elsewhere.
func parentMappings(root *yaml.Node, parent string) []*yaml.Node {
	var out []*yaml.Node
	for _, m := range allMappings(root) {
		for i := 0; i+1 < len(m.Content); i += 2 {
			if m.Content[i].Value == parent && m.Content[i+1].Kind == yaml.MappingNode {
				out = append(out, m.Content[i+1])
			}
		}
	}
	return out
}

// allMappings returns every mapping node in the tree (document root first).
func allMappings(n *yaml.Node) []*yaml.Node {
	var out []*yaml.Node
	var rec func(*yaml.Node)
	rec = func(n *yaml.Node) {
		if n == nil {
			return
		}
		if n.Kind == yaml.MappingNode {
			out = append(out, n)
		}
		for _, c := range n.Content {
			rec(c)
		}
	}
	rec(n)
	return out
}

// mappingHasKey reports whether mapping m has a direct child key named key.
func mappingHasKey(m *yaml.Node, key string) bool {
	if m == nil || m.Kind != yaml.MappingNode {
		return false
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return true
		}
	}
	return false
}

// remapScalarDirectChild rewrites the scalar VALUE of a DIRECT child key from → to on
// mapping m, returning whether it changed anything. It is the ONE implementation of the
// declarative `remap_scalar` arm; an op's `parent` selects which mappings it runs on. Only the
// immediate mapping is inspected; nested mappings are never descended. Idempotent: after
// one run the value is `to`, so a second pass does nothing.
func remapScalarDirectChild(m *yaml.Node, key, from, to string) bool {
	if m == nil || m.Kind != yaml.MappingNode {
		return false
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			if v := m.Content[i+1]; v.Kind == yaml.ScalarNode && v.Value == from {
				v.Value = to
				return true
			}
		}
	}
	return false
}

// removeListValueDirectChild removes every scalar `value` from the list under the DIRECT child
// `key` of mapping m — the ONE implementation of the declarative `remove_list_value` arm. A list
// the removal empties, or a key whose scalar value is exactly `value`, loses the key (its head
// comment carried onto the next key, like delete_key), so the field falls back to its default.
// Idempotent: after one run the value is gone, so a second pass changes nothing.
func removeListValueDirectChild(m *yaml.Node, key, value string) bool {
	if m == nil || m.Kind != yaml.MappingNode {
		return false
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value != key {
			continue
		}
		v := m.Content[i+1]
		drop := false
		switch v.Kind {
		case yaml.ScalarNode:
			drop = v.Value == value
		case yaml.SequenceNode:
			kept := v.Content[:0:0]
			for _, item := range v.Content {
				if item.Kind == yaml.ScalarNode && item.Value == value {
					continue
				}
				kept = append(kept, item)
			}
			if len(kept) == len(v.Content) {
				return false
			}
			if len(kept) > 0 {
				v.Content = kept
				return true
			}
			drop = true
		}
		if !drop {
			return false
		}
		if i+2 < len(m.Content) && m.Content[i].HeadComment != "" && m.Content[i+2].HeadComment == "" {
			m.Content[i+2].HeadComment = m.Content[i].HeadComment
		}
		m.Content = append(m.Content[:i], m.Content[i+2:]...)
		return true
	}
	return false
}

// childMapping returns the mapping value of key in m, or nil.
func childMapping(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key && m.Content[i+1].Kind == yaml.MappingNode {
			return m.Content[i+1]
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// universal version-stamp removal
// ---------------------------------------------------------------------------

// universalStampFiles are the project files that historically carried a top-level
// schema `version:` stamp. In the single-filename world that is charly.yml alone
// (box/candy manifests carry a per-ENTITY version nested under their kind value,
// never a top-level stamp).
var universalStampFiles = []string{spec.UnifiedFileName}

// stripVersionStamp is the universal final migration step: it REMOVES the top-level
// `version:` key from every universalStampFiles entry (and, unless projectOnly, the
// per-host overlay), then removes the per-entity `version:` key from every authored
// candy/box/deploy entity body in the project files (and the overlay). Returns the
// changed paths. Idempotent — a file with no version keys is untouched.
func stripVersionStamp(ctx *MigrateContext, projectOnly bool) ([]string, error) {
	var changed []string
	for _, name := range universalStampFiles {
		did, err := stripVersionField(ctx.Dir, filepath.Join(ctx.Dir, name), ctx.DryRun, ctx.Out)
		if err != nil {
			return changed, err
		}
		if did {
			changed = append(changed, name)
		}
	}
	// The top-level `version:` stamp also rides every NON-root project document —
	// candy/<name>/charly.yml, box/<name>/charly.yml, and imported project
	// manifests (e.g. a distro repo's candy/…/charly.yml). Sweep every candidate
	// document's TOP-LEVEL stamp too, not only the root charly.yml above.
	// stripVersionField is idempotent (a file with no top-level stamp is
	// untouched), so re-visiting the root is a no-op.
	for _, p := range kit.OpUnifyCandidateFiles(ctx.Dir) {
		did, err := stripVersionField(ctx.Dir, p, ctx.DryRun, ctx.Out)
		if err != nil {
			return changed, err
		}
		if did {
			changed = append(changed, p)
		}
	}
	if !projectOnly && ctx.HostDeployPath != "" {
		did, err := stripVersionField(ctx.Dir, ctx.HostDeployPath, ctx.DryRun, ctx.Out)
		if err != nil {
			return changed, err
		}
		if did {
			changed = append(changed, ctx.HostDeployPath)
		}
	}
	files, err := runDocMigration(ctx.Dir, ctx.Dir, ctx.DryRun, kit.OpUnifyCandidateFiles, stripEntityVersionKey, ctx.Out)
	if err != nil {
		return changed, err
	}
	changed = append(changed, files...)
	if !projectOnly && ctx.HostDeployPath != "" {
		hostChanged, herr := rewriteDocFile(ctx.Dir, ctx.HostDeployPath, ctx.DryRun, stripEntityVersionKey, ctx.Out)
		if herr != nil {
			return changed, herr
		}
		if hostChanged {
			changed = append(changed, ctx.HostDeployPath)
		}
	}
	return changed, nil
}

// ---------------------------------------------------------------------------
// migration rollback backups — ONE gitignored location under the migrate root
// ---------------------------------------------------------------------------

const (
	// migrationStateDir is the per-project migrate state dir. Its own .gitignore
	// ignores the WHOLE tree (see migrationGitignore), so nothing under it ever
	// appears in `git status` — in ANY repo, with no per-repo .gitignore edit.
	migrationStateDir = ".charly"
	// migrationGitignore is the content of <root>/.charly/.gitignore. A bare `*`
	// ignores every entry in .charly/ (including the .gitignore itself), which
	// makes the untracked directory invisible to `git status` entirely.
	migrationGitignore = "*\n"
)

// writeMigrationBackup writes a rollback copy of data for path into the ONE
// gitignored backup location under root:
//
//	<root>/.charly/backups/<relpath-from-root>.<unix-ts>
//
// It idempotently ensures <root>/.charly/.gitignore exists with migrationGitignore
// (a bare `*`), so every rollback copy is invisible to `git status` in every repo
// WITHOUT a per-repo .gitignore change. The backups stay LOCAL to the tree they
// protect (never an XDG cache).
//
// A path inside root is keyed by its root-relative path. A path OUTSIDE root (the
// per-host overlay lives at ~/.config/charly/charly.yml, not under the project)
// is keyed under a synthetic `external/` prefix so it too stays inside the one
// backup tree — it can never escape via `..`. The result is a traversal-free
// relpath: the backup NEVER lands outside <root>/.charly/backups/. A path that
// cleans to root itself is refused (nothing to protect; "" is returned).
//
// The ONE helper both rewrite call sites share (R3) — the top-level version-strip
// and the node-form document rewrite. Returns the backup path written ("" when the
// path cleans to root).
func writeMigrationBackup(root, path string, data []byte) (string, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("resolving migrate root %s: %w", root, err)
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolving %s: %w", path, err)
	}
	rel, err := filepath.Rel(absRoot, absPath)
	if err != nil {
		return "", fmt.Errorf("relativizing %s under %s: %w", absPath, absRoot, err)
	}
	if rel == "." {
		return "", nil // path IS the root — nothing to back up
	}
	// Path-safety: keep the key traversal-free. A path outside root (or a crafted
	// `../…`) is re-keyed under `external/` from its cleaned absolute path, which
	// filepath.Abs+Clean guarantees carries no `..` components — so the backup can
	// never resolve outside <root>/.charly/backups/.
	if filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		rel = filepath.Join("external", strings.TrimPrefix(filepath.ToSlash(absPath), "/"))
	}

	stateDir := filepath.Join(absRoot, migrationStateDir)
	gitignore := filepath.Join(stateDir, ".gitignore")
	if _, err := os.Stat(gitignore); os.IsNotExist(err) {
		if err := os.MkdirAll(stateDir, 0o755); err != nil {
			return "", fmt.Errorf("creating %s: %w", stateDir, err)
		}
		if err := os.WriteFile(gitignore, []byte(migrationGitignore), 0o644); err != nil {
			return "", fmt.Errorf("writing %s: %w", gitignore, err)
		}
	}

	// Nanosecond resolution: ONE `charly migrate` run rewrites a given file in more
	// than one step (the top-level stamp step, then the entity-stamp step), so a
	// whole-second stamp would let a later backup silently clobber the earlier one
	// and lose the pre-migration rollback content.
	backup := fmt.Sprintf("%s.%d", filepath.Join(stateDir, "backups", rel), time.Now().UnixNano())
	if err := os.MkdirAll(filepath.Dir(backup), 0o755); err != nil {
		return "", fmt.Errorf("creating backup dir for %s: %w", backup, err)
	}
	if err := os.WriteFile(backup, data, 0o644); err != nil {
		return "", fmt.Errorf("writing backup %s: %w", backup, err)
	}
	return backup, nil
}

// stripVersionField DELETES the first top-level `version:` line of one AUTHORED
// charly manifest (spec.UnifiedFileName). Returns (changed, err); changed is false
// when the file is absent, is not a charly manifest, or has no top-level `version:`
// key. A rollback copy is written to the gitignored <root>/.charly/backups/ tree
// (never adjacent) before any rewrite, and its path is printed to out.
//
// The manifest-name guard is load-bearing: the top-level `version:` is a charly
// SCHEMA stamp ONLY in a charly.yml. Every other candidate YAML a `version:` key
// belongs to a DIFFERENT tool — `.golangci.yml`'s `version: "2"` is golangci-lint's
// config-schema version. The candidate sweep (kit.OpUnifyCandidateFiles) covers
// every root-level *.yml/*.yaml sibling, so without this guard `charly migrate`
// silently deleted that key from unrelated tooling configs
// (opencharly/plugin-migrate#16).
func stripVersionField(root, path string, dryRun bool, out io.Writer) (bool, error) {
	if filepath.Base(path) != spec.UnifiedFileName {
		return false, nil // not an authored charly manifest — leave foreign keys alone
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, fmt.Errorf("reading %s: %w", path, err)
	}
	lines := strings.Split(string(data), "\n")
	idx := -1
	for i, line := range lines {
		if strings.HasPrefix(line, "version:") {
			idx = i
			break
		}
	}
	if idx == -1 {
		return false, nil // no top-level version: key
	}
	if dryRun {
		return true, nil
	}
	if backup, berr := writeMigrationBackup(root, path, data); berr != nil {
		return false, berr
	} else if backup != "" && out != nil {
		_, _ = fmt.Fprintf(out, "backup: %s\n", backup)
	}
	lines = append(lines[:idx], lines[idx+1:]...)
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
		return false, fmt.Errorf("writing %s: %w", path, err)
	}
	return true, nil
}

// stripEntityVersionKey removes a direct `version:` child from every authored
// candy/box/deploy entity body (the per-entity stamp that lived under the kind
// discriminator). It mirrors stripCandyLibvirtField's walk style: a mapping that
// directly carries a `candy:`/`box:`/`deploy:` key is an entity wrapper, and the
// version is a direct child of that kind's value mapping — never a same-named key
// nested deeper inside the entity.
func stripEntityVersionKey(doc *yaml.Node) bool {
	root := doc
	if root.Kind == yaml.DocumentNode && len(root.Content) > 0 {
		root = root.Content[0]
	}
	return stripEntityVersionKeyRec(root)
}

// stripEntityVersionKeyRec walks the whole document tree (entity member nesting is a
// general document capability, so it recurses defensively) and removes a direct
// `version:` child of every candy/box/deploy entity body it finds.
func stripEntityVersionKeyRec(n *yaml.Node) bool {
	if n == nil {
		return false
	}
	changed := false
	switch n.Kind {
	case yaml.DocumentNode, yaml.SequenceNode:
		for _, c := range n.Content {
			if stripEntityVersionKeyRec(c) {
				changed = true
			}
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			key, val := n.Content[i], n.Content[i+1]
			switch key.Value {
			case "candy", "box", "deploy":
				if val.Kind == yaml.MappingNode && deleteDirectChildKey(val, "version") {
					changed = true
				}
			}
			if stripEntityVersionKeyRec(val) {
				changed = true
			}
		}
	}
	return changed
}

// ---------------------------------------------------------------------------
// generic file-walk drivers (relocated verbatim from the retired candy — R3)
// ---------------------------------------------------------------------------

// runDocMigration scans candidateFiles(dir), decodes each as a YAML multi-document
// stream, applies transform to every document, and — when any document changed —
// writes the changed entries over the original bytes (spliceDocs, 0o644) unless
// dryRun. A rollback copy of each rewritten file is written to the ONE gitignored
// <root>/.charly/backups/ tree (never adjacent) and its path is printed to out.
// Returns the rewritten paths; unreadable files are skipped.
func runDocMigration(root, dir string, dryRun bool, candidateFiles func(string) []string, transform func(*yaml.Node) bool, out io.Writer) ([]string, error) {
	var rewritten []string
	for _, path := range candidateFiles(dir) {
		data, err := os.ReadFile(path)
		if err != nil {
			continue // skip unreadable siblings; don't abort
		}
		dec := yaml.NewDecoder(bytes.NewReader(data))
		var docs []*yaml.Node
		changed := false
		for {
			var doc yaml.Node
			if derr := dec.Decode(&doc); derr != nil {
				break
			}
			d := doc
			if transform(&d) {
				changed = true
			}
			docs = append(docs, &d)
		}
		if !changed {
			continue
		}
		migrated, serr := spliceDocs(data, docs)
		if serr != nil {
			return rewritten, fmt.Errorf("rewriting %s: %w", path, serr)
		}
		if !dryRun {
			if backup, berr := writeMigrationBackup(root, path, data); berr != nil {
				return rewritten, berr
			} else if backup != "" && out != nil {
				_, _ = fmt.Fprintf(out, "backup: %s\n", backup)
			}
			if werr := os.WriteFile(path, migrated, 0o644); werr != nil {
				return rewritten, fmt.Errorf("writing %s: %w", path, werr)
			}
		}
		rewritten = append(rewritten, path)
	}
	return rewritten, nil
}

// migrateHostOverlayDoc applies a document transform to the per-host deploy overlay
// (ctx.HostDeployPath) in addition to the project files. Gated on a non-empty
// HostDeployPath, so the project-only runner (remote-cache auto-migration) never
// touches the user's per-host state. Returns whether the overlay changed.
func migrateHostOverlayDoc(ctx *MigrateContext, transform func(*yaml.Node) bool) (bool, error) {
	if ctx.HostDeployPath == "" {
		return false, nil
	}
	return rewriteDocFile(ctx.Dir, ctx.HostDeployPath, ctx.DryRun, transform, ctx.Out)
}

// migrateHostRuntimeConfigDoc applies a document transform to the per-host RUNTIME
// config (ctx.HostRuntimePath, ~/.config/charly/config.yml — hostenv.RuntimeConfig),
// which is a DIFFERENT type from the deploy overlay. A step selects this surface with
// `host_config: "runtime_config"`; no step ever runs against both, because a transform
// written for one shape can corrupt the other (reshapeDeployCPU would rename the
// RuntimeVmConfig `cpus:` field). Gated on a non-empty path, so project-only/remote-cache
// never touches it.
func migrateHostRuntimeConfigDoc(ctx *MigrateContext, transform func(*yaml.Node) bool) (bool, error) {
	if ctx.HostRuntimePath == "" {
		return false, nil
	}
	return rewriteDocFile(ctx.Dir, ctx.HostRuntimePath, ctx.DryRun, transform, ctx.Out)
}

// rewriteDocFile reads path, decodes ONE YAML document, applies transform, and —
// when it changed — writes the changed entries over the original bytes (0644) unless
// dryRun, after saving a rollback copy in the gitignored <root>/.charly/backups/
// tree (its path printed to out). A missing/unparseable file is a no-op.
func rewriteDocFile(root, path string, dryRun bool, transform func(*yaml.Node) bool, out io.Writer) (bool, error) {
	data, err := os.ReadFile(path)
	var doc yaml.Node
	switch {
	case os.IsNotExist(err):
		// A per-host document that does not exist yet is an EMPTY one: a step that moves a value
		// into it (defaults-to-local-section) must create it, and every other step finds nothing
		// to change in an empty mapping, so nothing is written for them.
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode}}}
	case err != nil:
		return false, nil
	default:
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return false, nil
		}
	}
	if !transform(&doc) {
		return false, nil
	}
	// A document that does not exist yet has no bytes to keep.
	var migrated []byte
	if data == nil {
		migrated, err = yaml.Marshal(&doc)
	} else {
		migrated, err = spliceDocs(data, []*yaml.Node{&doc})
	}
	if err != nil {
		return false, fmt.Errorf("rewriting %s: %w", path, err)
	}
	if dryRun {
		return true, nil
	}
	if data == nil {
		// No prior content, so nothing to back up; the document's directory may not exist yet.
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return false, err
		}
	} else if backup, berr := writeMigrationBackup(root, path, data); berr != nil {
		return false, berr
	} else if backup != "" && out != nil {
		_, _ = fmt.Fprintf(out, "backup: %s\n", backup)
	}
	if err := os.WriteFile(path, migrated, 0644); err != nil {
		return false, err
	}
	return true, nil
}
