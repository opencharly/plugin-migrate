package migrate

import (
	"strings"

	"gopkg.in/yaml.v3"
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
//   - the document's `default.mount` — a step of the defaults chain; or
//   - a same-document origin's `mount.default` (an instance's `from:` deploy, a box's
//     `candy.default.mount`, its base chain, or the candies it composes).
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
	if d := mappingValue(root, "default"); d != nil && d.Kind == yaml.MappingNode && mappingValue(d, "mount") != nil {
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
		if m := mappingValue(deploy, "mount"); m != nil && m.Kind == yaml.MappingNode && mappingValue(m, "default") != nil {
			continue
		}
		// Each walk gets its own seen set: they answer different questions over the same chain.
		if originSuppliesMountDefault(deploy, idx, map[string]bool{name: true}, 0) {
			continue
		}
		if !originDeclaresMounts(deploy, idx, map[string]bool{name: true}, 0) {
			continue
		}
		// `mount: {default: {}}` — the entry default with no fields of its own; each declared
		// mount point supplies its path and lease at resolution (D-VOL-1, D-DEF-6).
		ensureMapping(ensureMapping(deploy, "mount"), "default")
		changed = true
	}
	return changed
}

// originSuppliesMountDefault reports whether any step of the deployment's composition chain
// already carries an entry default for `mount`: an authored deployment origin's `mount.default`,
// or a composed box/candy's `candy.default.mount`. A cross-document/namespace origin and an
// external `@github` candy are not visible here; a repo whose such origin supplies a mount
// default is a per-repo item (the automatic step cannot decide it).
func originSuppliesMountDefault(deploy *yaml.Node, idx map[string]*yaml.Node, seen map[string]bool, depth int) bool {
	if depth > 32 {
		return false
	}
	for _, key := range []string{"from", "image"} {
		ref := mappingValue(deploy, key)
		if ref == nil || ref.Kind != yaml.ScalarNode || ref.Value == "" {
			continue
		}
		for _, candidate := range []string{ref.Value, strings.SplitN(ref.Value, ":", 2)[0]} {
			if candidate == "" || seen[candidate] {
				continue
			}
			body, ok := idx[candidate]
			if !ok {
				continue
			}
			seen[candidate] = true
			if entitySuppliesMountDefault(body, idx, seen, depth+1) {
				return true
			}
		}
	}
	return false
}

// entitySuppliesMountDefault reports whether one resolved entity carries a mount entry default.
func entitySuppliesMountDefault(body *yaml.Node, idx map[string]*yaml.Node, seen map[string]bool, depth int) bool {
	if body == nil || body.Kind != yaml.MappingNode || depth > 32 {
		return false
	}
	if deploy := deployBody(body); deploy != nil {
		if m := mappingValue(deploy, "mount"); m != nil && m.Kind == yaml.MappingNode && mappingValue(m, "default") != nil {
			return true
		}
		return originSuppliesMountDefault(deploy, idx, seen, depth+1)
	}
	candy := mappingValue(body, "candy")
	if candy == nil || candy.Kind != yaml.MappingNode {
		return false
	}
	if d := mappingValue(candy, "default"); d != nil && d.Kind == yaml.MappingNode && mappingValue(d, "mount") != nil {
		return true
	}
	if base := mappingValue(candy, "from"); base != nil && base.Kind == yaml.ScalarNode {
		if originSuppliesMountDefault(&yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{scalar("from"), base}}, idx, seen, depth+1) {
			return true
		}
	}
	for _, listKey := range []string{"candy", "require"} {
		list := mappingValue(candy, listKey)
		if list == nil {
			continue
		}
		refs := []*yaml.Node{list}
		if list.Kind == yaml.SequenceNode {
			refs = list.Content
		}
		for _, ref := range refs {
			if ref == nil || ref.Kind != yaml.ScalarNode || seen[ref.Value] {
				continue
			}
			body, ok := idx[ref.Value]
			if !ok {
				continue
			}
			seen[ref.Value] = true
			if entitySuppliesMountDefault(body, idx, seen, depth+1) {
				return true
			}
		}
	}
	return false
}

// originDeclaresMounts reports whether the box chain the deployment composes declares at least
// one mount point (D-VOL-1): a `mount:` map on a composed candy or box carrying any key besides
// the reserved `default`. With no declared point the entry default would expand over nothing.
func originDeclaresMounts(deploy *yaml.Node, idx map[string]*yaml.Node, seen map[string]bool, depth int) bool {
	if depth > 32 {
		return false
	}
	for _, key := range []string{"from", "image"} {
		ref := mappingValue(deploy, key)
		if ref == nil || ref.Kind != yaml.ScalarNode || ref.Value == "" {
			continue
		}
		for _, candidate := range []string{ref.Value, strings.SplitN(ref.Value, ":", 2)[0]} {
			if candidate == "" || seen[candidate] {
				continue
			}
			body, ok := idx[candidate]
			if !ok {
				continue
			}
			seen[candidate] = true
			if entityDeclaresMounts(body, idx, seen, depth+1) {
				return true
			}
		}
	}
	return false
}

// entityDeclaresMounts reports whether one resolved entity (and what it composes) declares a
// mount point. An instance's `from:` deploy carries no declarations of its own beyond its origin.
func entityDeclaresMounts(body *yaml.Node, idx map[string]*yaml.Node, seen map[string]bool, depth int) bool {
	if body == nil || body.Kind != yaml.MappingNode || depth > 32 {
		return false
	}
	if deploy := deployBody(body); deploy != nil {
		return originDeclaresMounts(deploy, idx, seen, depth+1)
	}
	candy := mappingValue(body, "candy")
	if candy == nil || candy.Kind != yaml.MappingNode {
		return false
	}
	if mappingHasDeclaredMount(candy) {
		return true
	}
	if base := mappingValue(candy, "from"); base != nil && base.Kind == yaml.ScalarNode {
		if originDeclaresMounts(&yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{scalar("from"), base}}, idx, seen, depth+1) {
			return true
		}
	}
	for _, listKey := range []string{"candy", "require"} {
		list := mappingValue(candy, listKey)
		if list == nil {
			continue
		}
		refs := []*yaml.Node{list}
		if list.Kind == yaml.SequenceNode {
			refs = list.Content
		}
		for _, ref := range refs {
			if ref == nil || ref.Kind != yaml.ScalarNode || seen[ref.Value] {
				continue
			}
			body, ok := idx[ref.Value]
			if !ok {
				continue
			}
			seen[ref.Value] = true
			if entityDeclaresMounts(body, idx, seen, depth+1) {
				return true
			}
		}
	}
	return false
}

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
