package migrate

import (
	"strings"

	"gopkg.in/yaml.v3"
)

// reshape_candy_volume_mount.go — a candy declares mount points, not volumes (DESIGN D-VOL-1,
// D-VOL-2, D-SCH-7).
//
// A candy's `volume:` list of `{name, path, sharing}` becomes its `mount:` map, keyed by the
// name, each entry carrying the guest `path`. Which volume a deployment mounts there is the
// deployment's (D-VOL-2), so `sharing` leaves the mount point:
//
//   - `sharing: shared` (one store every deployment mounts) becomes the candy's own default mount
//     naming a top-level volume of the same name — `default: {mount: {<name>: {name: <name>}}}` —
//     the form DESIGN's volume example writes;
//   - `sharing: exclusive`, or no `sharing`, is dropped: a mount that names no volume realizes an
//     implicit inner one, per deployment.
//
// A path written as `$HOME/…` becomes `~/…`, the guest path's one relative form (D-SCH-7); every
// other path is carried as written.
//
// WHY A HOOK, NOT A DECLARATIVE OP. The rewrite turns a list into a map keyed by a field of each
// item and moves a field into a sibling `default:` — no op expresses either — and `volume:` is also
// a deployment's own key, which stays (stripDeployVolumePath): only the direct child of a `candy:`
// body is rewritten. Idempotent: after one run no candy carries `volume:`.
func reshapeCandyVolumeMount(doc *yaml.Node) bool {
	root := doc
	if root.Kind == yaml.DocumentNode && len(root.Content) > 0 {
		root = root.Content[0]
	}
	return reshapeCandyVolumeMountRec(root, "")
}

// reshapeCandyVolumeMountRec walks the document; owner is the name of the node whose mapping n is,
// so a candy body knows its own node name.
func reshapeCandyVolumeMountRec(n *yaml.Node, owner string) bool {
	if n == nil {
		return false
	}
	changed := false
	switch n.Kind {
	case yaml.DocumentNode, yaml.SequenceNode:
		for _, c := range n.Content {
			if reshapeCandyVolumeMountRec(c, owner) {
				changed = true
			}
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			key, val := n.Content[i], n.Content[i+1]
			if key.Value == "candy" && val.Kind == yaml.MappingNode && candyVolumeToMount(val, owner) {
				changed = true
			}
			if reshapeCandyVolumeMountRec(val, key.Value) {
				changed = true
			}
		}
	}
	return changed
}

// candyVolumeToMount rewrites one candy body's direct `volume:` list in place, at the list's
// position, merging into a `mount:` the body already has without overwriting an entry of it. A
// `sharing: shared` item keeps its meaning: its mount point takes `lease: shared`, and the candy's
// default mount names the store `<candy>-<key>`, scoped to this candy as the box-scoped volume was.
func candyVolumeToMount(body *yaml.Node, candy string) bool {
	vi := childMappingIndex(body, "volume")
	if vi < 0 || body.Content[vi+1].Kind != yaml.SequenceNode {
		return false
	}
	list := body.Content[vi+1]

	mount := mappingValue(body, "mount")
	if mount == nil {
		mount = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	}
	var shared []string
	for _, item := range list.Content {
		if item.Kind != yaml.MappingNode {
			continue
		}
		name := mappingValue(item, "name")
		path := mappingValue(item, "path")
		if name == nil || name.Value == "" || path == nil {
			continue
		}
		if mappingHasKey(mount, name.Value) {
			continue
		}
		point := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Style: yaml.FlowStyle}
		point.Content = append(point.Content,
			scalar("path"), scalar(homeRelative(path.Value)))
		if s := mappingValue(item, "sharing"); s != nil && s.Value == "shared" {
			point.Content = append(point.Content, scalar("lease"), scalar("shared"))
			shared = append(shared, name.Value)
		}
		key := scalar(name.Value)
		key.HeadComment = item.HeadComment
		mount.Content = append(mount.Content, key, point)
	}

	// The `volume:` key becomes `mount:` at its own position, keeping its comments; a `mount:`
	// the body already had is the one merged into, and its old key pair is removed.
	if mi := childMappingIndex(body, "mount"); mi >= 0 {
		body.Content = append(body.Content[:mi], body.Content[mi+2:]...)
		if mi < vi {
			vi -= 2
		}
	}
	body.Content[vi].Value = "mount"
	body.Content[vi+1] = mount

	for _, key := range shared {
		addDefaultMountName(body, key, sharedStoreName(candy, key))
	}
	return true
}

// sharedStoreName is the store a candy's shared mount point names: `<candy>-<key>`, so two candies
// that declare the same key never mount one store by accident. A candy with no node name (a body
// read alone) keeps the key.
func sharedStoreName(candy, key string) string {
	if candy == "" {
		return key
	}
	return candy + "-" + key
}

// addDefaultMountName adds `default: {mount: {<key>: {name: <store>}}}` to a candy body, creating
// the `default:` and its `mount:` as needed and leaving an entry already there untouched.
func addDefaultMountName(body *yaml.Node, key, store string) {
	mounts := ensureMapping(ensureMapping(body, "default"), "mount")
	if mappingHasKey(mounts, key) {
		return
	}
	entry := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Style: yaml.FlowStyle}
	entry.Content = append(entry.Content, scalar("name"), scalar(store))
	mounts.Content = append(mounts.Content, scalar(key), entry)
}

// homeRelative writes a `$HOME` prefix as the guest path's `~/` form; any other path is unchanged.
func homeRelative(p string) string {
	switch {
	case p == "$HOME":
		return "~"
	case strings.HasPrefix(p, "$HOME/"):
		return "~" + strings.TrimPrefix(p, "$HOME")
	}
	return p
}
