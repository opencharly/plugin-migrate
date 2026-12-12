package migrate

// reshape_deploy_volume_list.go — a per-host `volume:` list becomes the entry's `mount:` map
// (DESIGN D-VOL-2), each store kept where it is.
//
// The list is the placement `charly config --volume/--bind/--encrypt` wrote for an image label's
// volumes. A candy in the `mount:` shape writes no label volume, so the resolver refuses every item
// of the list as a volume the box does not declare. This step writes each item as the entry's
// `mount.<name>`, naming the store the item places today, and deletes the list:
//
//   - `bind` with `host`: `{type: bind, host}`, the `host` as written.
//   - `bind` without `host`: the directory the deployment's unit mounts for that name, else the
//     per-deployment default directory, else the box's shared one, whichever exists. It is written
//     against the setting it comes from (`volumes_path`, or `$XDG_DATA_HOME/charly/volumes` when
//     unset), so it stays a D-STORE-13 path. An item whose store exists nowhere is dropped and
//     printed.
//   - `encrypted`: left in the list and printed. An `encrypted` mount does not take its store from
//     `host` (opencharly/plugin-deploy-pod#196), so moving the item would mount a new, empty store;
//     the list keeps it, and `charly config` goes on refusing it by name.
//   - `volume`, or no `type`: the engine volume the unit mounts for that name, else
//     `charly-<deployment>-<name>`, as `{name: <volume without the charly- prefix>}`; the
//     `place-adopted-volumes` step writes the `volume` node of an adopted `<deployment>-<name>`,
//     and this step writes the node of any other engine name.
//
// A `mount.<name>` the entry already carries is an author's and is left alone; its item is dropped
// and printed. The list is deleted once no item is left in it, and a second run changes nothing.

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/opencharly/spec/hostenv"
	"github.com/opencharly/spec/volname"
	"gopkg.in/yaml.v3"
)

// storeRoots is the setting a `bind` item's default directory derives from, as written (raw) and
// expanded (abs) for the existence test.
type storeRoots struct {
	volumesRaw, volumesAbs string
}

// deployVolumeListToMount is the project hook of the step: it reads the runtime settings and the
// units, and rewrites the per-host document only.
func deployVolumeListToMount(ctx *MigrateContext) (projectReshape, error) {
	noop := func(*yaml.Node) bool { return false }
	roots, err := readStoreRoots(ctx.HostRuntimePath)
	if err != nil {
		return projectReshape{}, err
	}
	sources, err := unitSources(ctx.HostUnitsDir)
	if err != nil {
		return projectReshape{}, err
	}
	host := func(doc *yaml.Node) bool {
		root := docRoot(doc)
		if root == nil || root.Kind != yaml.MappingNode {
			return false
		}
		changed := false
		for i := 0; i+1 < len(root.Content); i += 2 {
			deployment := root.Content[i].Value
			pod := podBody(root.Content[i+1])
			if pod == nil {
				continue
			}
			list := mappingValue(pod, "volume")
			if list == nil || list.Kind != yaml.SequenceNode {
				continue
			}
			storage := strings.ReplaceAll(deployment, "/", "-")
			box := ""
			if img := mappingValue(pod, "image"); img != nil && !strings.ContainsAny(img.Value, "/:") {
				box = img.Value
			}
			var kept []*yaml.Node
			for _, item := range list.Content {
				name := scalarOf(item, "name")
				if name == "" {
					continue
				}
				if scalarOf(item, "type") == "encrypted" {
					_, _ = fmt.Fprintf(ctx.Out, "deploy-volume-list-to-mount: %s: the encrypted volume %s stays in the volume: list (an encrypted mount does not take its store from host yet, opencharly/plugin-deploy-pod#196)\n", deployment, name)
					kept = append(kept, item)
					continue
				}
				if mounts := mappingValue(pod, "mount"); mounts != nil && mappingValue(mounts, name) != nil {
					_, _ = fmt.Fprintf(ctx.Out, "deploy-volume-list-to-mount: %s: mount.%s is already written; its volume: item is dropped\n", deployment, name)
					continue
				}
				entry, node, where := listItemMount(item, name, storage, box, roots, sources[storage])
				if entry == nil {
					_, _ = fmt.Fprintf(ctx.Out, "deploy-volume-list-to-mount: %s: volume %s has no store on this host; its item is dropped\n", deployment, name)
					continue
				}
				ensureMapping(ensureMapping(pod, "mount"), name).Content = entry
				if node != "" && mappingValue(root, node) == nil && node != deployment+"-"+name {
					ensureMapping(ensureMapping(root, node), "volume").Content = []*yaml.Node{
						scalar("description"), scalar("The engine volume " + volname.VolumeName(node)),
						scalar("type"), scalar("volume"),
					}
				}
				_, _ = fmt.Fprintf(ctx.Out, "deploy-volume-list-to-mount: %s: mount.%s keeps %s\n", deployment, name, where)
			}
			if len(kept) == len(list.Content) {
				continue
			}
			if len(kept) == 0 {
				deleteDirectChildKey(pod, "volume")
			} else {
				list.Content = kept
			}
			changed = true
		}
		return changed
	}
	return projectReshape{project: noop, host: host}, nil
}

// listItemMount is the `mount.<name>` entry for one list item, the engine volume node it names
// (empty for a directory), and the store it keeps, for the progress line. A nil entry means the
// item's store exists nowhere.
func listItemMount(item *yaml.Node, name, storage, box string, roots storeRoots, unit []string) (entry []*yaml.Node, node, where string) {
	bind := func(h string) []*yaml.Node {
		return []*yaml.Node{scalar("type"), scalar("bind"), scalar("host"), scalar(h)}
	}
	switch scalarOf(item, "type") {
	case "bind":
		if host := scalarOf(item, "host"); host != "" {
			return bind(host), "", host
		}
		candidates := []string{filepath.Join(storage, name)}
		if box != "" {
			candidates = append(candidates, filepath.Join("shared", box, name))
		}
		for _, src := range unit {
			for _, c := range candidates {
				if src == filepath.Join(roots.volumesAbs, c) {
					return bind(filepath.Join(roots.volumesRaw, c)), "", src
				}
			}
		}
		for _, c := range candidates {
			if _, err := os.Stat(filepath.Join(roots.volumesAbs, c)); err == nil {
				return bind(filepath.Join(roots.volumesRaw, c)), "", filepath.Join(roots.volumesAbs, c)
			}
		}
		return nil, "", ""
	default:
		volume := volname.VolumeName(storage + "-" + name)
		for _, src := range unit {
			if src == volume || (volname.IsSharedVolumeName(src) && strings.HasSuffix(src, "-"+name)) {
				volume = src
				break
			}
		}
		node = strings.TrimPrefix(volume, volname.BoxVolumeMarker)
		return []*yaml.Node{scalar("name"), scalar(node)}, node, "the engine volume " + volume
	}
}

// readStoreRoots reads `volumes_path` from the runtime settings, with the environment override
// `charly` applies, keeping it as written for the document.
func readStoreRoots(path string) (storeRoots, error) {
	var cfg struct {
		VolumesPath string `yaml:"volumes_path"`
	}
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			return storeRoots{}, fmt.Errorf("deploy-volume-list-to-mount: read %s: %w", path, err)
		}
		if err == nil {
			if err := yaml.Unmarshal(data, &cfg); err != nil {
				return storeRoots{}, fmt.Errorf("deploy-volume-list-to-mount: parse %s: %w", path, err)
			}
		}
	}
	env := os.Getenv("CHARLY_VOLUMES_PATH")
	raw := env
	if raw == "" {
		raw = cfg.VolumesPath
	}
	if raw == "" {
		raw = "$XDG_DATA_HOME/charly/volumes"
	}
	return storeRoots{volumesRaw: raw, volumesAbs: hostenv.ResolveVolumesPath(env, cfg.VolumesPath)}, nil
}

// unitSources maps each deployed unit's storage name (its container name without `charly-`) to
// the sources of its `Volume=` lines.
func unitSources(dir string) (map[string][]string, error) {
	out := map[string][]string{}
	if dir == "" {
		return out, nil
	}
	paths, err := filepath.Glob(filepath.Join(dir, "charly-*.container"))
	if err != nil {
		return nil, fmt.Errorf("deploy-volume-list-to-mount: list the units in %s: %w", dir, err)
	}
	sort.Strings(paths)
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("deploy-volume-list-to-mount: read %s: %w", path, err)
		}
		container, vols := unitMounts(string(data))
		if !strings.HasPrefix(container, volname.BoxVolumeMarker) {
			continue
		}
		storage := strings.TrimPrefix(container, volname.BoxVolumeMarker)
		for _, v := range vols {
			if src, _, ok := strings.Cut(v, ":"); ok {
				out[storage] = append(out[storage], src)
			}
		}
	}
	return out, nil
}

// scalarOf is the value of a mapping's scalar child, or "".
func scalarOf(m *yaml.Node, key string) string {
	if v := mappingValue(m, key); v != nil && v.Kind == yaml.ScalarNode {
		return v.Value
	}
	return ""
}
