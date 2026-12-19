package migrate

import "go.yaml.in/yaml/v4"

// reshape_shared_mount_lease.go — a key-named store takes `lease: shared` and a per-candy name
// (DESIGN D-VOL-6, §17.8).
//
// A candy may carry a mount point with no `lease` and a default mount that names the store after the
// bare mount key (`default: {mount: {models: {name: models}}}`). Under the schema's `exclusive`
// default that point takes one writer, and the key-only name is shared by every candy that declares
// the same key. This step gives such a mount point `lease: shared` and names the store
// `<candy>-<key>`, so only the boxes composing that candy share it.
//
// It touches only that exact shape: a default mount whose `name` equals its key, over a mount point
// of the same candy that writes no lease. A name an author chose, or a point with a lease, is left
// alone. Idempotent: the rewritten name differs from its key, so a second run matches nothing.
func reshapeSharedMountLease(doc *yaml.Node) bool {
	root := doc
	if root.Kind == yaml.DocumentNode && len(root.Content) > 0 {
		root = root.Content[0]
	}
	return sharedMountLeaseRec(root)
}

func sharedMountLeaseRec(n *yaml.Node) bool {
	if n == nil || n.Kind != yaml.MappingNode {
		return false
	}
	changed := false
	for i := 0; i+1 < len(n.Content); i += 2 {
		name, val := n.Content[i], n.Content[i+1]
		if val.Kind != yaml.MappingNode {
			continue
		}
		if body := mappingValue(val, "candy"); body != nil && body.Kind == yaml.MappingNode && restoreSharedMounts(body, name.Value) {
			changed = true
		}
		if sharedMountLeaseRec(val) {
			changed = true
		}
	}
	return changed
}

// restoreSharedMounts applies the step to one candy body named candy.
func restoreSharedMounts(body *yaml.Node, candy string) bool {
	points := mappingValue(body, "mount")
	def := mappingValue(body, "default")
	if points == nil || def == nil {
		return false
	}
	entries := mappingValue(def, "mount")
	if entries == nil || entries.Kind != yaml.MappingNode {
		return false
	}
	changed := false
	for i := 0; i+1 < len(entries.Content); i += 2 {
		key, entry := entries.Content[i].Value, entries.Content[i+1]
		name := mappingValue(entry, "name")
		point := mappingValue(points, key)
		if name == nil || name.Value != key || point == nil || point.Kind != yaml.MappingNode || mappingHasKey(point, "lease") {
			continue
		}
		point.Content = append(point.Content, scalar("lease"), scalar("shared"))
		name.Value = sharedStoreName(candy, key)
		changed = true
	}
	return changed
}
