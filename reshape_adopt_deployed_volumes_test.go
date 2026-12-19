package migrate

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

// adoptFixture lays out a project, a per-host overlay and a quadlet directory under a temp dir.
type adoptFixture struct {
	project, overlay, units string
}

func newAdoptFixture(t *testing.T, projectDoc, overlayDoc string, units map[string]string) adoptFixture {
	t.Helper()
	root := t.TempDir()
	f := adoptFixture{
		project: filepath.Join(root, "project"),
		overlay: filepath.Join(root, "cfg", "charly.yml"),
		units:   filepath.Join(root, "units"),
	}
	for _, d := range []string{f.project, filepath.Dir(f.overlay), f.units} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(f.project, "charly.yml"), projectDoc)
	if overlayDoc != "" {
		write(f.overlay, overlayDoc)
	}
	for name, body := range units {
		write(filepath.Join(f.units, name), body)
	}
	return f
}

func (f adoptFixture) run(t *testing.T, dryRun bool) (string, bool) {
	t.Helper()
	var out bytes.Buffer
	changed, err := runMigrations(&MigrateContext{Dir: f.project, HostDeployPath: f.overlay, HostUnitsDir: f.units, DryRun: dryRun, Out: &out}, false)
	if err != nil {
		t.Fatalf("runMigrations: %v", err)
	}
	return out.String(), changed
}

func (f adoptFixture) overlayMount(t *testing.T, deployment string) map[string]map[string]string {
	t.Helper()
	data, err := os.ReadFile(f.overlay)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	var doc map[string]map[string]map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatalf("the overlay does not parse: %v\n%s", err, data)
	}
	mounts, _ := doc[deployment]["pod"]["mount"].(map[string]any)
	out := map[string]map[string]string{}
	for key, entry := range mounts {
		fields := map[string]string{}
		if m, ok := entry.(map[string]any); ok {
			for fk, fv := range m {
				fields[fk], _ = fv.(string)
			}
		}
		out[key] = fields
	}
	return out
}

const adoptOverlay = "app:\n  pod:\n    image: ghcr.io/opencharly/app\n"

const adoptProject = "discover: []\napp:\n  pod:\n    image: ghcr.io/opencharly/app\n"

const adoptUnit = `[Container]
ContainerName=charly-app
Image=ghcr.io/opencharly/app:2026.340.1000
Volume=charly-app-models:/home/user/.models
Volume=charly-app-data:/data:z
Volume=/usr/lib/libEGL_nvidia.so.0:/usr/lib/libEGL_nvidia.so.0:ro
Volume=charly-shared-appbox-cache:/cache
`

// TestAdoptDeployedVolumes_KeepsTheNamedVolumesAUnitMounts is the primary behaviour: a deployment
// the per-host overlay holds and a unit mounts `charly-app-models` and `charly-app-data` gets, in the
// PER-HOST overlay only, a `mount` entry per volume that names the node whose realized name is the
// engine volume's name, with the guest path the unit records. The driver-library bind and the
// shared volume produce no entry, the project document is untouched, and a second pass changes
// nothing.
func TestAdoptDeployedVolumes_KeepsTheNamedVolumesAUnitMounts(t *testing.T) {
	f := newAdoptFixture(t, adoptProject, adoptOverlay, map[string]string{"charly-app.container": adoptUnit})
	out, changed := f.run(t, false)
	if !changed {
		t.Fatalf("expected the unit's volumes to be adopted; output:\n%s", out)
	}
	got := f.overlayMount(t, "app")
	want := map[string]map[string]string{
		"models": {"path": "/home/user/.models", "name": "app-models"},
		"data":   {"path": "/data", "name": "app-data"},
	}
	if len(got) != len(want) {
		t.Fatalf("overlay mount = %v, want %v", got, want)
	}
	for k, w := range want {
		if got[k]["name"] != w["name"] || got[k]["path"] != w["path"] {
			t.Errorf("mount %q = %v, want %v", k, got[k], w)
		}
	}
	if !strings.Contains(out, "charly-app.container: 1 host-path mounts are left as they are") {
		t.Errorf("the host-path mount is not reported:\n%s", out)
	}
	if !strings.Contains(out, "the shared volume charly-shared-appbox-cache is left as it is") {
		t.Errorf("the shared volume is not reported:\n%s", out)
	}
	if after, _ := os.ReadFile(filepath.Join(f.project, "charly.yml")); strings.Contains(string(after), "app-models") {
		t.Errorf("the project document carries a host's volume name:\n%s", after)
	}
	if again, changedAgain := f.run(t, false); changedAgain {
		t.Errorf("a second pass changed the documents again:\n%s", again)
	}
}

// TestAdoptDeployedVolumes_LeavesWhatItDoesNotOwn: an entry that already names a volume, a key the
// deployment's own `volume:` list names, a unit whose deployment is in no document (an instance's
// unit among them) and a dry run all leave the overlay exactly as it was.
func TestAdoptDeployedVolumes_LeavesWhatItDoesNotOwn(t *testing.T) {
	project := adoptProject + "projonly:\n  pod:\n    image: ghcr.io/opencharly/projonly\nlisted:\n  pod:\n    image: ghcr.io/opencharly/listed\n    volume:\n      - name: data\n        type: bind\n"
	overlay := "app:\n  pod:\n    image: ghcr.io/opencharly/app\n    mount:\n      models:\n        name: custom-models\nlisted:\n  pod:\n    image: ghcr.io/opencharly/listed\n"
	units := map[string]string{
		"charly-app.container":        adoptUnit,
		"charly-listed.container":     "[Container]\nContainerName=charly-listed\nVolume=charly-listed-data:/data\n",
		"charly-app-gpu1.container":   "[Container]\nContainerName=charly-app-gpu1\nVolume=charly-app-gpu1-models:/m\n",
		"charly-unwritten.container":  "[Container]\nContainerName=charly-unwritten\nVolume=charly-unwritten-x:/x\n",
		"charly-projonly.container":   "[Container]\nContainerName=charly-projonly\nVolume=charly-projonly-x:/x\n",
		"not-a-charly-unit.container": "[Container]\nContainerName=other\nVolume=other-x:/x\n",
	}
	f := newAdoptFixture(t, project, overlay, units)

	out, _ := f.run(t, false)
	data, _ := os.ReadFile(f.overlay)
	got := string(data)
	if strings.Contains(got, "listed-data") || strings.Contains(got, "gpu1") || strings.Contains(got, "unwritten") || strings.Contains(got, "projonly") {
		t.Errorf("the overlay gained an entry the step does not own:\n%s", got)
	}
	if strings.Contains(got, "custom-models") == false || strings.Contains(got, "app-models") {
		t.Errorf("an entry that names a volume was overwritten:\n%s", got)
	}
	for _, line := range []string{
		"listed mount \"data\" is named by its volume: list",
		"no pod deployment in the per-host document: app-gpu1, projonly, unwritten",
	} {
		if !strings.Contains(out, line) {
			t.Errorf("the output does not say %q:\n%s", line, out)
		}
	}

	dry := newAdoptFixture(t, adoptProject, adoptOverlay, map[string]string{"charly-app.container": adoptUnit})
	dry.run(t, true)
	if data, _ := os.ReadFile(dry.overlay); string(data) != adoptOverlay {
		t.Errorf("--dry-run changed the overlay:\n%s", data)
	}
}

// TestAdoptDeployedVolumes_ProjectOnlyReadsNoUnit: the remote-cache auto-migration runs
// project-only, never reads the host's units and never touches a per-host file.
func TestAdoptDeployedVolumes_ProjectOnlyReadsNoUnit(t *testing.T) {
	f := newAdoptFixture(t, adoptProject, "", map[string]string{"charly-app.container": adoptUnit})
	var out bytes.Buffer
	if _, err := runMigrations(&MigrateContext{Dir: f.project, HostUnitsDir: f.units, Out: &out}, true); err != nil {
		t.Fatalf("runMigrations: %v", err)
	}
	if _, err := os.Stat(f.overlay); !os.IsNotExist(err) {
		t.Errorf("a project-only run wrote the per-host overlay (stat err = %v)", err)
	}
}

// TestAdoptDeployedVolumes_ExtendsAnOverlayDeployment: a deployment the per-host overlay already
// holds as a pod keeps its other fields, and a mount entry that has a path but no name gains the
// name without losing the path.
func TestAdoptDeployedVolumes_ExtendsAnOverlayDeployment(t *testing.T) {
	overlay := "app:\n  pod:\n    image: ghcr.io/opencharly/app\n    mount:\n      models:\n        path: /explicit\n"
	f := newAdoptFixture(t, adoptProject, overlay, map[string]string{"charly-app.container": adoptUnit})
	f.run(t, false)
	got := f.overlayMount(t, "app")
	if got["models"]["name"] != "app-models" || got["models"]["path"] != "/explicit" {
		t.Errorf("mount models = %v, want name app-models and the path /explicit kept", got["models"])
	}
	if data, _ := os.ReadFile(f.overlay); !strings.Contains(string(data), "image: ghcr.io/opencharly/app") {
		t.Errorf("the overlay lost the deployment's image:\n%s", data)
	}
}
