package migrate

// reshape_need_use_nesting_mount.go — the retired `need:`/`use:` capability rows `nesting` and
// `mount` (opencharly/spec#673; DESIGN D-HW-7, D-VOL-2).
//
//   - `nesting.userns` → `isolation.userns`, the same boundary under the current row (D-HW-7: a
//     boundary is a need, never a runtime setting); an existing `isolation:` entry keeps its other
//     words and gains `userns` when it does not already carry it.
//   - `nesting.container` and `nesting.vm` → dropped: tree position says what a deployment is
//     nested in (D-NEST-1), so the old rows repeat what the document already states.
//   - `need.mount` / `use.mount` → REFUSED (panic): a deployment mounts through its `mount:` map
//     (D-VOL-2), whose volume backing the old host/path entry does not name; the message names the
//     node and every mount point the entry lists so the operator moves them by hand.
//
// Idempotent: a document with no `nesting` or `mount` row under `need:`/`use:` is untouched.

import (
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

func reshapeNeedUseNestingMount(doc *yaml.Node) bool {
	root := doc
	if root.Kind == yaml.DocumentNode && len(root.Content) > 0 {
		root = root.Content[0]
	}
	if root == nil || root.Kind != yaml.MappingNode {
		return false
	}
	changed := false
	for i := 0; i+1 < len(root.Content); i += 2 {
		nodeName := root.Content[i].Value
		if reshapeNeedUseInNode(root.Content[i+1], nodeName) {
			changed = true
		}
	}
	return changed
}

// reshapeNeedUseInNode rewrites the retired capability rows in every mapping of a node body,
// including a nested deployment's body, reporting whether anything changed.
func reshapeNeedUseInNode(n *yaml.Node, nodeName string) bool {
	if n == nil {
		return false
	}
	changed := false
	switch n.Kind {
	case yaml.DocumentNode, yaml.SequenceNode:
		for _, c := range n.Content {
			if reshapeNeedUseInNode(c, nodeName) {
				changed = true
			}
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			if (k.Value == "need" || k.Value == "use") && v.Kind == yaml.MappingNode {
				if reshapeNeedUseCaps(v, nodeName, k.Value) {
					changed = true
				}
			}
		}
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			if k.Value == "need" || k.Value == "use" {
				continue
			}
			if reshapeNeedUseInNode(v, nodeName) {
				changed = true
			}
		}
	}
	return changed
}

// reshapeNeedUseCaps rewrites one `need:` or `use:` mapping and reports whether it changed.
func reshapeNeedUseCaps(m *yaml.Node, nodeName, capKind string) bool {
	if mv := mappingField(m, "mount"); mv != nil && len(mv.Content) > 0 {
		panic(fmt.Sprintf("cannot migrate node %q: `%s.mount` is retired (opencharly/spec#673); a deployment mounts through its `mount:` map (D-VOL-2). Mount points to move: %s.", nodeName, capKind, mountPoints(mv)))
	}
	nesting := mappingField(m, "nesting")
	if nesting == nil {
		return false
	}
	userns, hasUserns := mappingFieldPair(nesting, "userns")
	if hasUserns {
		isolation := mappingField(m, "isolation")
		if isolation == nil {
			isolation = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			setMappingField(m, "isolation", isolation)
		}
		if !hasDirectKey(isolation, "userns") {
			setMappingField(isolation, "userns", userns)
		}
	}
	deleteMappingField(m, "nesting")
	return true
}

// mountPoints names each entry of a retired `mount:` capability map by its key and guest path,
// in document order.
func mountPoints(m *yaml.Node) string {
	var parts []string
	for i := 0; i+1 < len(m.Content); i += 2 {
		name := m.Content[i].Value
		if path := scalarField(m.Content[i+1], "path"); path != "" {
			parts = append(parts, fmt.Sprintf("%s (%s)", name, path))
		} else {
			parts = append(parts, name)
		}
	}
	if len(parts) == 0 {
		return "(none named)"
	}
	return strings.Join(parts, ", ")
}

// mappingField returns the mapping value of a direct child key, or nil when absent or not a
// mapping.
func mappingField(m *yaml.Node, key string) *yaml.Node {
	v, ok := mappingFieldPair(m, key)
	if !ok || v.Kind != yaml.MappingNode {
		return nil
	}
	return v
}

// mappingFieldPair returns a direct child's value and whether the key exists.
func mappingFieldPair(m *yaml.Node, key string) (*yaml.Node, bool) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1], true
		}
	}
	return nil, false
}

// deleteMappingField removes a direct child key/value pair from a mapping.
func deleteMappingField(m *yaml.Node, key string) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			return
		}
	}
}
