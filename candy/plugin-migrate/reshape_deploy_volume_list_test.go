package migrate

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// listOverlay is a per-host document whose deployments carry the `volume:` lists the placement
// flags wrote: every arm of the step, plus an author's own mount and an encrypted item.
const listOverlay = `web:
  pod:
    image: web
    volume:
      - {name: data, type: bind, host: /srv/web-data}
      - {name: cache, type: bind}
      - {name: models, type: bind}
      - {name: db, type: volume}
      - {name: hf}
      - {name: gone, type: bind}
      - {name: keys, type: encrypted}
      - {name: logs, type: bind, host: /srv/other}
    mount:
      logs: {type: bind, host: /srv/logs}
`

// listUnit is the deployed unit of `web`: a shared bind directory and a shared engine volume.
const listUnit = `[Container]
ContainerName=charly-web
Volume=charly-shared-web-hf:/home/user/.cache/huggingface
Volume=VP/shared/web/models:/models
Volume=/usr/lib/libEGL.so:/usr/lib/libEGL.so:ro
`

// TestDeployVolumeListToMount_KeepsEachStore: every list item that is not encrypted becomes the
// entry's mount, naming the store it places today; the encrypted item stays in the list; an
// author's mount wins; a store that exists nowhere is dropped; a second run changes nothing.
func TestDeployVolumeListToMount_KeepsEachStore(t *testing.T) {
	vp := filepath.Join(t.TempDir(), "volumes")
	if err := os.MkdirAll(filepath.Join(vp, "web", "cache"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CHARLY_VOLUMES_PATH", vp)
	f := newAdoptFixture(t, adoptProject, listOverlay, map[string]string{
		"charly-web.container": strings.ReplaceAll(listUnit, "VP", vp),
	})
	out, changed := f.run(t, false)
	if !changed {
		t.Fatalf("expected the list to move; output:\n%s", out)
	}
	mounts := f.overlayMount(t, "web")
	want := map[string]map[string]string{
		"data":   {"type": "bind", "host": "/srv/web-data"},
		"cache":  {"type": "bind", "host": filepath.Join(vp, "web", "cache")},
		"models": {"type": "bind", "host": filepath.Join(vp, "shared", "web", "models")},
		"db":     {"name": "web-db"},
		"hf":     {"name": "shared-web-hf"},
		"logs":   {"type": "bind", "host": "/srv/logs"},
	}
	for key, fields := range want {
		for field, value := range fields {
			if got := mounts[key][field]; got != value {
				t.Errorf("mount.%s.%s = %q, want %q; output:\n%s", key, field, got, value, out)
			}
		}
	}
	if _, ok := mounts["gone"]; ok {
		t.Errorf("mount.gone written for a store that exists nowhere")
	}
	if _, ok := mounts["keys"]; ok {
		t.Errorf("the encrypted item is in mount:; it must stay in the list")
	}
	doc := overlayDoc(t, f)
	if got := nodeType(doc, "shared-web-hf"); got != "volume" {
		t.Errorf("the shared engine volume's node type = %v, want volume", got)
	}
	if got := nodeType(doc, "web-db"); got != "volume" {
		t.Errorf("the adopted name's node type = %v, want volume (place-adopted-volumes)", got)
	}
	pod, _ := doc["web"]["pod"].(map[string]any)
	list, _ := pod["volume"].([]any)
	if len(list) != 1 {
		t.Fatalf("volume: list = %v, want only the encrypted item", list)
	}
	if item, _ := list[0].(map[string]any); item["name"] != "keys" {
		t.Errorf("the item left in the list = %v, want keys", item)
	}
	for _, line := range []string{"mount.logs is already written", "volume gone has no store", "the encrypted volume keys stays"} {
		if !strings.Contains(out, line) {
			t.Errorf("output lacks %q:\n%s", line, out)
		}
	}
	if out, changed := f.run(t, false); changed {
		t.Errorf("a second run changed the documents:\n%s", out)
	}
}

// TestDeployVolumeListToMount_WritesTheSettingToken: a default directory found on disk is written
// against the setting it comes from, so the document keeps a D-STORE-13 path: here the
// `volumes_path` the runtime settings name, as written there.
func TestDeployVolumeListToMount_WritesTheSettingToken(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CHARLY_VOLUMES_PATH", "")
	if err := os.MkdirAll(filepath.Join(home, "vols", "web", "cache"), 0o755); err != nil {
		t.Fatal(err)
	}
	f := newAdoptFixture(t, adoptProject, "web:\n  pod:\n    image: web\n    volume:\n      - {name: cache, type: bind}\n", nil)
	settings := filepath.Join(filepath.Dir(f.overlay), "config.yml")
	if err := os.WriteFile(settings, []byte("volumes_path: ~/vols\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := runHostMigrations(t, f, settings)
	if err != nil {
		t.Fatalf("runMigrations: %v", err)
	}
	if got := f.overlayMount(t, "web")["cache"]["host"]; got != "~/vols/web/cache" {
		t.Errorf("mount.cache.host = %q, want ~/vols/web/cache; output:\n%s", got, out)
	}
}

// runHostMigrations runs the table over the fixture with a runtime settings file.
func runHostMigrations(t *testing.T, f adoptFixture, settings string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	_, err := runMigrations(&MigrateContext{Dir: f.project, HostDeployPath: f.overlay, HostRuntimePath: settings, HostUnitsDir: f.units, Out: &out}, false)
	return out.String(), err
}
