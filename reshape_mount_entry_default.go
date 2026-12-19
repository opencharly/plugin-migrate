package migrate

import (
	"go.yaml.in/yaml/v4"
)

// reshape_mount_entry_default.go — the D-DEF-6 mount entry-default reshape (DESIGN D-DEF-6, D-VOL-2).
//
// A deployment mounts the volumes in its resolved `mount:` map. The explicit form of "mount every
// declared mount point" is the entry default `mount: {default: {}}`, which charly's linker
// expands over the mount points the composed candies declare (D-VOL-1) before a plugin sees the
// node (D-DEF-6). This hook writes that default on each pod/vm deployment whose composed box
// chain DECLARES at least one mount point and whose mount map carries no entry default from any
// step:
//
//   - the deployment's own `mount.default` — an authored default is the author's intent;
//   - the document's `default.mount.default`; or
//   - a same-document origin's `mount.default` (an instance's `from:` deploy, a box's
//     `candy.default.mount.default`, its base chain, or the candies it composes).
//
// A map that names entries but carries no `default` supplies none of these: the label surface
// mounted every declared point whatever the map named, so the deployment still needs it.
//
// The default is written ON THE DEPLOYMENT, not on the box's `default:`: a box default applies to
// every deployment of the box and the expansion would add the declared points to a sibling that
// names its own entries (over-mounting it). A deployment with no declared mount point gets
// nothing: there is nothing the expansion could add.
//
// Only the `pod` and `vm` kinds are visited: they are the sdk mount-surface consumers, and a vm
// TEMPLATE (`source:`, no from/image) is not a deployment. Project-only: the authored `mount:` is
// in the project, and the per-host overlay's entries are charly-written state.
func writeMountEntryDefault(doc *yaml.Node) bool {
	root := docRoot(doc)
	if root == nil || root.Kind != yaml.MappingNode {
		return false
	}
	if blockMountDefault(mappingValue(root, "default")) {
		return false
	}
	idx := entityBodies(root)
	changed := false
	for i := 0; i+1 < len(root.Content); i += 2 {
		name, body := root.Content[i].Value, root.Content[i+1]
		if body == nil || body.Kind != yaml.MappingNode {
			continue
		}
		deploy := deployBody(body)
		if deploy == nil {
			continue
		}
		if hasEntryDefault(mappingValue(deploy, "mount")) {
			continue
		}
		// Each walk gets its own seen set: they answer different questions over the same chain.
		if originMatches(deploy, idx, map[string]bool{name: true}, 0, mountDefaultSupplied) {
			continue
		}
		if !originMatches(deploy, idx, map[string]bool{name: true}, 0, mountDeclared) {
			continue
		}
		// `mount: {default: {}}` — the entry default with no fields of its own; each declared
		// mount point supplies its path and lease at resolution (D-VOL-1, D-DEF-6).
		ensureMapping(ensureMapping(deploy, "mount"), "default")
		changed = true
	}
	return changed
}

// hasEntryDefault reports whether m is a map carrying the reserved `default` entry. Only that
// entry makes the linker expand a map over its declarations (D-DEF-6): a map that merely names
// entries covers nothing else.
func hasEntryDefault(m *yaml.Node) bool {
	return m != nil && m.Kind == yaml.MappingNode && mappingValue(m, "default") != nil
}

// blockMountDefault reports whether a `default:` block carries a `mount` entry default.
func blockMountDefault(d *yaml.Node) bool {
	return d != nil && d.Kind == yaml.MappingNode && hasEntryDefault(mappingValue(d, "mount"))
}

// mountDefaultSupplied matches an entity that already supplies a mount entry default: a
// deployment origin's `mount.default`, or a box's or composed candy's `default.mount.default`.
var mountDefaultSupplied = compositionMatch{
	onDeploy: func(deploy *yaml.Node) bool { return hasEntryDefault(mappingValue(deploy, "mount")) },
	onCandy:  func(candy *yaml.Node) bool { return blockMountDefault(mappingValue(candy, "default")) },
}

// mountDeclared matches a composed candy or box that declares a mount point (D-VOL-1).
var mountDeclared = compositionMatch{onCandy: mappingHasDeclaredMount}

// mappingHasDeclaredMount reports whether a candy body's own `mount:` map declares a mount point.
func mappingHasDeclaredMount(candy *yaml.Node) bool {
	m := mappingValue(candy, "mount")
	if m == nil || m.Kind != yaml.MappingNode {
		return false
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value != "default" {
			return true
		}
	}
	return false
}
