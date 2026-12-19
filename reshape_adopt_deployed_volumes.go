package migrate

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/spec/volname"
	"go.yaml.in/yaml/v4"
)

// reshape_adopt_deployed_volumes.go — the D-VOL-3 adoption of the named volumes a host's deployed
// units already mount.
//
// A volume's realized name is its node's foreign name (D-VOL-3), so a deployment that mounts
// through `mount:` realizes `charly-<deployment>--<key>`, while the volume the same deployment
// mounted before the cutover is `charly-<deployment>-<key>`: the first start after the cutover
// would mount a new, empty volume and leave the data under the old name. The data does not move:
// a mount names its volume (`mount.<key>.name`), and the node `<deployment>-<key>` realizes
// exactly the old engine volume. This step writes that `name:` (and the guest `path:` the unit
// records) into the pod deployment the PER-HOST document holds, because the old name exists on
// this host only.
//
// What a unit proves is read from the unit: its `ContainerName=` is the deployment's own prefix,
// so a `Volume=` source `charly-<deployment>-<key>` splits unambiguously into the deployment and
// the mount key, which the engine's volume list cannot (`charly-a-b-models` is a volume `b-models`
// of `a` or `models` of `a-b`). A source with a `/` is a host path and carries the host's driver
// libraries as well as volumes, and it never carries the deployment's prefix, so it is never read
// as a volume here.
//
// Left alone, and printed: the reserved `charly-shared-` namespace (its box is not in the unit's
// name), a unit whose deployment is no pod deployment of the project or of the per-host document
// (an instance's unit among them), and a key the deployment's own `volume:` list names (the
// reshape of that list owns it). A key that already names a volume keeps its name, so a second
// pass changes nothing.

// unitVolume is one named-volume mount a deployed unit records.
type unitVolume struct {
	key   string // the mount key: the volume's name after the deployment's prefix
	node  string // the volume node whose realized name is the engine volume's name
	guest string // the guest path the unit mounts it at
}

// deployedUnit is the named volumes a deployed unit mounts, under its deployment's name.
type deployedUnit struct {
	deployment string
	volumes    []unitVolume
}

// adoptDeployedVolumes is the project hook of the step: it reads the units and the project's
// deployments before any document is written, and rewrites the per-host document only.
func adoptDeployedVolumes(ctx *MigrateContext) (projectReshape, error) {
	noop := func(*yaml.Node) bool { return false }
	if ctx.HostUnitsDir == "" {
		return projectReshape{project: noop, host: noop}, nil
	}
	units, skipped, err := readDeployedUnits(ctx.HostUnitsDir)
	if err != nil {
		return projectReshape{}, err
	}
	project, err := projectPodDeployments(ctx.Dir)
	if err != nil {
		return projectReshape{}, err
	}
	for _, s := range skipped {
		_, _ = fmt.Fprintf(ctx.Out, "adopt-deployed-volumes: %s\n", s)
	}
	host := func(doc *yaml.Node) bool {
		root := docRoot(doc)
		if root == nil || root.Kind != yaml.MappingNode {
			return false
		}
		changed := false
		var unplaced []string
		for _, u := range units {
			if adoptUnitVolumes(root, u, project, ctx, &unplaced) {
				changed = true
			}
		}
		if len(unplaced) > 0 {
			_, _ = fmt.Fprintf(ctx.Out, "adopt-deployed-volumes: left as they are, no pod deployment in the per-host document: %s\n", strings.Join(unplaced, ", "))
		}
		return changed
	}
	return projectReshape{project: noop, host: host}, nil
}

// adoptUnitVolumes writes one unit's volumes into the pod deployment of that name that the
// per-host document holds. A deployment only the project declares has no entry there to extend
// (an overlay node without its image is not a deployment), so it is reported, not created.
func adoptUnitVolumes(root *yaml.Node, u deployedUnit, project map[string]*yaml.Node, ctx *MigrateContext, unplaced *[]string) bool {
	body := mappingValue(root, u.deployment)
	if body == nil || body.Kind != yaml.MappingNode {
		*unplaced = append(*unplaced, u.deployment)
		return false
	}
	deploy := podBody(body)
	if deploy == nil {
		*unplaced = append(*unplaced, u.deployment)
		return false
	}
	named := volumeListNames(project[u.deployment])
	for k := range volumeListNames(deploy) {
		named[k] = true
	}
	changed := false
	for _, v := range u.volumes {
		if named[v.key] {
			_, _ = fmt.Fprintf(ctx.Out, "adopt-deployed-volumes: %s mount %q is named by its volume: list; the reshape of that list owns it\n", u.deployment, v.key)
			continue
		}
		entry := ensureMapping(ensureMapping(deploy, "mount"), v.key)
		if mappingValue(entry, "name") != nil || mappingValue(entry, "host") != nil {
			continue
		}
		if mappingValue(entry, "path") == nil {
			entry.Content = append(entry.Content, scalar("path"), scalar(v.guest))
		}
		entry.Content = append(entry.Content, scalar("name"), scalar(v.node))
		_, _ = fmt.Fprintf(ctx.Out, "adopt-deployed-volumes: %s mount %q keeps the volume %s\n", u.deployment, v.key, volname.VolumeName(v.node))
		changed = true
	}
	return changed
}

// podBody returns the `pod:` body of an entity, or nil.
func podBody(body *yaml.Node) *yaml.Node {
	if b := mappingValue(body, "pod"); b != nil && b.Kind == yaml.MappingNode {
		return b
	}
	return nil
}

// volumeListNames is the set of names a deployment body's legacy `volume:` list places.
func volumeListNames(deploy *yaml.Node) map[string]bool {
	out := map[string]bool{}
	if deploy == nil || deploy.Kind != yaml.MappingNode {
		return out
	}
	list := mappingValue(deploy, "volume")
	if list == nil || list.Kind != yaml.SequenceNode {
		return out
	}
	for _, item := range list.Content {
		if item.Kind != yaml.MappingNode {
			continue
		}
		if n := mappingValue(item, "name"); n != nil {
			out[n.Value] = true
		}
	}
	return out
}

// projectPodDeployments indexes the pod deployments of the project's documents by name; their
// `volume:` lists decide which keys the reshape of that list still owns.
func projectPodDeployments(dir string) (map[string]*yaml.Node, error) {
	out := map[string]*yaml.Node{}
	for _, path := range kit.OpUnifyCandidateFiles(dir) {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("adopt-deployed-volumes: read %s: %w", path, err)
		}
		var doc yaml.Node
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return nil, fmt.Errorf("adopt-deployed-volumes: parse %s: %w", path, err)
		}
		root := docRoot(&doc)
		if root == nil || root.Kind != yaml.MappingNode {
			continue
		}
		for name, body := range entityBodies(root) {
			if deploy := deployBody(body); deploy != nil && podBody(body) == deploy {
				out[name] = deploy
			}
		}
	}
	return out, nil
}

// readDeployedUnits reads every `charly-*.container` unit of dir: the deployment each names and
// the named volumes it mounts. skipped names what a unit holds that this step leaves alone.
func readDeployedUnits(dir string) (units []deployedUnit, skipped []string, err error) {
	paths, err := filepath.Glob(filepath.Join(dir, "charly-*.container"))
	if err != nil {
		return nil, nil, fmt.Errorf("adopt-deployed-volumes: list the units in %s: %w", dir, err)
	}
	sort.Strings(paths)
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, nil, fmt.Errorf("adopt-deployed-volumes: read %s: %w", path, err)
		}
		u, skip := parseUnit(string(data))
		for _, s := range skip {
			skipped = append(skipped, filepath.Base(path)+": "+s)
		}
		if len(u.volumes) > 0 {
			units = append(units, u)
		}
	}
	return units, skipped, nil
}

// unitMounts reads a unit's `ContainerName=` and the `<source>:<guest>[:<options>]` value of each
// `Volume=` line.
func unitMounts(text string) (container string, vols []string) {
	for line := range strings.SplitSeq(text, "\n") {
		switch {
		case strings.HasPrefix(line, "ContainerName="):
			container = strings.TrimSpace(strings.TrimPrefix(line, "ContainerName="))
		case strings.HasPrefix(line, "Volume="):
			vols = append(vols, strings.TrimSpace(strings.TrimPrefix(line, "Volume=")))
		}
	}
	return container, vols
}

// parseUnit reads a unit's `ContainerName=` and `Volume=` lines.
func parseUnit(text string) (deployedUnit, []string) {
	name, vols := unitMounts(text)
	var u deployedUnit
	var skipped []string
	if !strings.HasPrefix(name, volname.BoxVolumeMarker) {
		return u, nil
	}
	u.deployment = strings.TrimPrefix(name, volname.BoxVolumeMarker)
	prefix := name + "-"
	hostPaths := 0
	for _, v := range vols {
		parts := strings.SplitN(v, ":", 3)
		if len(parts) < 2 {
			continue
		}
		src, guest := parts[0], parts[1]
		switch {
		case strings.HasPrefix(src, "/"):
			hostPaths++
		case volname.IsSharedVolumeName(src):
			skipped = append(skipped, fmt.Sprintf("the shared volume %s is left as it is (its box is not in the unit's name)", src))
		case strings.HasPrefix(src, prefix) && len(src) > len(prefix):
			u.volumes = append(u.volumes, unitVolume{key: strings.TrimPrefix(src, prefix), node: strings.TrimPrefix(src, volname.BoxVolumeMarker), guest: guest})
		}
	}
	if hostPaths > 0 {
		skipped = append(skipped, fmt.Sprintf("%d host-path mounts are left as they are (a bind belongs to the deployment only where its volume: list names it)", hostPaths))
	}
	return u, skipped
}
