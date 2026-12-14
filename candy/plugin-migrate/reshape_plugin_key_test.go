package migrate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPluginKeyToWord: a project's `plugin:` entries keyed by their repository's whole name, or by
// any other name, are re-keyed to the word their `repo` names (D-PLUG-4), a digest kept; a candy's
// own `plugin:` provider block is left alone; the local document's `plugin:` is re-keyed too
// (D-PLUG-5); and a second run changes nothing.
func TestPluginKeyToWord(t *testing.T) {
	dir := writeProject(t, map[string]string{"charly.yml": "" +
		"plugin:\n" +
		"    plugin-vm: {repo: opencharly/plugin-vm, release: v2026.276.1100}\n" +
		"    machine: {repo: opencharly/plugin-kernel-param, release: v2026.276.1100, digest: \"sha256:aa\"}\n" +
		"    check: {repo: opencharly/plugin-check, release: v2026.276.1100}\n" +
		"plugin-x:\n" +
		"    candy:\n" +
		"        description: A plugin candy.\n" +
		"        plugin:\n" +
		"            providers: [verb:x]\n"})
	local := filepath.Join(t.TempDir(), "charly.yml")
	if err := os.WriteFile(local, []byte(""+
		"plugin:\n"+
		"    plugin-doctor: {repo: opencharly/plugin-doctor, release: v2026.276.1100}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	migrateTwice(t, dir, local)
	assertFile(t, filepath.Join(dir, "charly.yml"), ""+
		"plugin:\n"+
		"    vm: {repo: opencharly/plugin-vm, release: v2026.276.1100}\n"+
		"    kernel-param: {repo: opencharly/plugin-kernel-param, release: v2026.276.1100, digest: \"sha256:aa\"}\n"+
		"    check: {repo: opencharly/plugin-check, release: v2026.276.1100}\n"+
		"plugin-x:\n"+
		"    candy:\n"+
		"        description: A plugin candy.\n"+
		"        plugin:\n"+
		"            providers: [verb:x]\n")
	assertFile(t, local, ""+
		"plugin:\n"+
		"    doctor: {repo: opencharly/plugin-doctor, release: v2026.276.1100}\n")
}

// TestPluginKeyToWordRefusesTwoEntriesForOneKey: two entries that would share one key fail the step
// loudly through the engine's hard-error channel, naming the entry, instead of dropping one.
func TestPluginKeyToWordRefusesTwoEntriesForOneKey(t *testing.T) {
	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("the step did not refuse")
		}
		if msg, _ := r.(string); !strings.Contains(msg, "plugin-key-to-word") || !strings.Contains(msg, "already has an entry keyed `vm`") {
			t.Fatalf("refused with %q", r)
		}
	}()
	pluginKeyToWord(parseDoc(t, ""+
		"plugin:\n"+
		"    vm: {repo: opencharly/plugin-vm, release: v2026.276.1100}\n"+
		"    plugin-vm: {repo: opencharly/plugin-vm, release: v2026.200.0900}\n"))
}

// TestCurrentDirectivesAreNeverReshaped: a current document's `plugin:` keyed by kind words (`vm:`,
// `pod:`, D-PLUG-4) is a directive, not a node, so `charly migrate` leaves it, and the rest of the
// document, exactly as it is instead of reading it as an entity with two kind keys.
func TestCurrentDirectivesAreNeverReshaped(t *testing.T) {
	doc := "" +
		"plugin:\n" +
		"    vm: {repo: opencharly/plugin-vm, release: v2026.276.1100}\n" +
		"    pod: {repo: opencharly/plugin-pod, release: v2026.276.1100}\n"
	dir := writeProject(t, map[string]string{"charly.yml": doc})
	var out strings.Builder
	changed, err := runMigrations(&MigrateContext{Dir: dir, Out: &out}, true)
	if err != nil {
		t.Fatalf("runMigrations: %v\n%s", err, out.String())
	}
	if changed {
		t.Fatalf("a current document was rewritten:\n%s", out.String())
	}
	assertFile(t, filepath.Join(dir, "charly.yml"), doc)
}

// TestOldDirectivesStayDirectives: every directive an old config may carry stays a directive for
// compact-node-form whatever the current schema reserves, so an old document carrying them at its
// root is never reshaped as an entity.
func TestOldDirectivesStayDirectives(t *testing.T) {
	for _, w := range []string{
		"version", "repo", "import", "discover", "defaults", "provides", "providers",
		"compiled_plugins", "context_ignore_baseline", "install_hints", "ovmf_paths",
		"device_descriptions", "device_patterns", "gpu_vendors", "pci_class_labels",
		"distro_package_managers", "distro_family_map", "ovmf_distro_aliases",
	} {
		if !reshapeDocDirectives[w] {
			t.Errorf("%q is not a directive for compact-node-form", w)
		}
	}
	doc := "" +
		"providers:\n" +
		"    verb: [command]\n" +
		"    kind: [pod]\n" +
		"ovmf_paths:\n" +
		"    fedora:\n" +
		"        secure: [{code: /a, vars: /b}]\n" +
		"        nonsecure: [{code: /c, vars: /d}]\n"
	dir := writeProject(t, map[string]string{"charly.yml": doc})
	var out strings.Builder
	if _, err := runMigrations(&MigrateContext{Dir: dir, Out: &out}, true); err != nil {
		t.Fatalf("runMigrations: %v\n%s", err, out.String())
	}
	assertFile(t, filepath.Join(dir, "charly.yml"), doc)
}
