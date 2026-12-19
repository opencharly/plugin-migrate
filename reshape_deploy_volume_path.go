package migrate

import "go.yaml.in/yaml/v4"

// reshape_deploy_volume_path.go — the volume-sharing cutover's local-placement rewrite.
//
// Under the volume-sharing contract (DESIGN D-VOL-1/D-VOL-2) a volume's CONTAINER PATH is
// declared by its LAYER (`volume: {path, sharing}`) and the local `charly.yml` entry only
// PLACES the declared volume (`volume: {name, type, host}`). `spec.#DeployVolume` therefore
// no longer carries `path`, and an authored local `path:` is a closed-schema load failure.
//
// WHY A HOOK, NOT A DECLARATIVE OP. `delete_key path` at scope `any` would strip a CANDY's
// layer `path:` — the authoritative container path this cutover moves TO — and any other
// unrelated `path:` field (a candy extract, a task). An op's `parent` selector reaches the
// direct children of one named parent mapping; this path is the items of a `volume:` LIST
// under any of four substrate keys, which no op selects. The exact path is this hook's job.
//
// SCOPE, EXACTLY: a deploy-substrate key (`pod:`/`vm:`/`local:`/`kubernetes:`) whose value
// is a MAPPING, and the DIRECT child `volume:` list of that body; each list item loses its
// `path` key. A candy's `volume:` is never under a substrate key, so a layer declaration is
// never touched. Idempotent: after one run no `volume` item carries `path`, so a second
// pass changes nothing.
var deploySubstrateKeys = map[string]bool{
	"pod":        true,
	"vm":         true,
	"local":      true,
	"kubernetes": true,
}

func stripDeployVolumePath(doc *yaml.Node) bool {
	root := doc
	if root.Kind == yaml.DocumentNode && len(root.Content) > 0 {
		root = root.Content[0]
	}
	return stripDeployVolumePathRec(root)
}

func stripDeployVolumePathRec(n *yaml.Node) bool {
	if n == nil {
		return false
	}
	changed := false
	switch n.Kind {
	case yaml.DocumentNode, yaml.SequenceNode:
		for _, c := range n.Content {
			if stripDeployVolumePathRec(c) {
				changed = true
			}
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			key, val := n.Content[i], n.Content[i+1]
			if deploySubstrateKeys[key.Value] && val.Kind == yaml.MappingNode {
				if stripVolumePathInDeploy(val) {
					changed = true
				}
			}
			if stripDeployVolumePathRec(val) {
				changed = true
			}
		}
	}
	return changed
}

// stripVolumePathInDeploy removes the retired `path` key from each item of a deploy body's
// direct `volume:` list. Reuses the op walker's delete so a head comment on the removed key
// is carried onto the following key, as every other deletion in this engine does.
func stripVolumePathInDeploy(body *yaml.Node) bool {
	for i := 0; i+1 < len(body.Content); i += 2 {
		if body.Content[i].Value != "volume" {
			continue
		}
		vol := body.Content[i+1]
		if vol.Kind != yaml.SequenceNode {
			return false
		}
		changed := false
		for _, item := range vol.Content {
			if item.Kind == yaml.MappingNode && applyOpToMapping(item, migrationOp{Op: "delete_key", Key: "path"}) {
				changed = true
			}
		}
		return changed
	}
	return false
}
