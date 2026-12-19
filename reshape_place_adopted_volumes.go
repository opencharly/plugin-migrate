package migrate

// reshape_place_adopted_volumes.go — the `volume` node of an adopted volume name.
//
// A `name` mount takes its backing from the top-level node of that name, and a name with no written
// node takes the default backing, `bind` (D-VOL-2, D-VOL-3). The volume the adoption step keeps is
// an engine volume, so its name needs a node that says `type: volume`; without it the deployment
// mounts an empty directory beside its data. An adopted name is `<deployment>-<key>`, the engine
// volume's own name, so the per-host document alone says which names need the node.

import (
	"fmt"

	"github.com/opencharly/spec/volname"
	"go.yaml.in/yaml/v4"
)

// placeAdoptedVolumes is the project hook of the step: it writes into the per-host document only.
func placeAdoptedVolumes(ctx *MigrateContext) (projectReshape, error) {
	noop := func(*yaml.Node) bool { return false }
	host := func(doc *yaml.Node) bool {
		root := docRoot(doc)
		if root == nil || root.Kind != yaml.MappingNode {
			return false
		}
		var names []string
		for i := 0; i+1 < len(root.Content); i += 2 {
			if body := root.Content[i+1]; body.Kind == yaml.MappingNode {
				names = append(names, adoptedNames(root.Content[i].Value, body)...)
			}
		}
		changed := false
		for _, name := range names {
			if mappingValue(root, name) != nil {
				continue
			}
			ensureMapping(ensureMapping(root, name), "volume").Content = []*yaml.Node{
				scalar("description"), scalar("The engine volume " + volname.VolumeName(name)),
				scalar("type"), scalar("volume"),
			}
			_, _ = fmt.Fprintf(ctx.Out, "place-adopted-volumes: the node %s keeps the engine volume %s\n", name, volname.VolumeName(name))
			changed = true
		}
		return changed
	}
	return projectReshape{project: noop, host: host}, nil
}

// adoptedNames are the volume names a deployment's `mount:` carries in the adopted form,
// `<deployment>-<key>`, on an entry that places nothing itself.
func adoptedNames(deployment string, body *yaml.Node) []string {
	pod := podBody(body)
	if pod == nil {
		return nil
	}
	mounts := mappingValue(pod, "mount")
	if mounts == nil || mounts.Kind != yaml.MappingNode {
		return nil
	}
	var names []string
	for i := 0; i+1 < len(mounts.Content); i += 2 {
		key, entry := mounts.Content[i].Value, mounts.Content[i+1]
		if entry.Kind != yaml.MappingNode || mappingValue(entry, "type") != nil || mappingValue(entry, "host") != nil {
			continue
		}
		if name := mappingValue(entry, "name"); name != nil && name.Value == deployment+"-"+key {
			names = append(names, name.Value)
		}
	}
	return names
}
