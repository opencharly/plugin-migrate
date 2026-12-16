package migrate

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The D-DEF cutover's tests run the WHOLE table through the real driver on a temp project and a
// temp local document (never the operator's), assert the exact files that come out, and run it a
// second time to prove the step is idempotent.

// writeProject writes files (relative path → content) under a fresh project directory.
func writeProject(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for rel, body := range files {
		path := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// migrateTwice runs the full table (with the local document unless local is "") and requires a
// change, then runs it again and requires none.
func migrateTwice(t *testing.T, dir, local string) {
	t.Helper()
	var out bytes.Buffer
	changed, err := runMigrations(&MigrateContext{Dir: dir, HostDeployPath: local, Out: &out}, local == "")
	if err != nil {
		t.Fatalf("runMigrations: %v\n%s", err, out.String())
	}
	if !changed {
		t.Fatalf("expected a change; output: %q", out.String())
	}
	out.Reset()
	again, err := runMigrations(&MigrateContext{Dir: dir, HostDeployPath: local, Out: &out}, local == "")
	if err != nil {
		t.Fatalf("second runMigrations: %v", err)
	}
	if again {
		t.Errorf("second run changed an already-migrated project: %q", out.String())
	}
}

// migrateFails runs the full table and requires it to fail with every fragment in its message,
// leaving every listed file byte-identical.
func migrateFails(t *testing.T, dir, local string, files []string, fragments ...string) {
	t.Helper()
	before := map[string][]byte{}
	for _, f := range files {
		before[f], _ = os.ReadFile(f)
	}
	_, err := runMigrations(&MigrateContext{Dir: dir, HostDeployPath: local, Out: &bytes.Buffer{}}, local == "")
	if err == nil {
		t.Fatal("expected the migration to fail")
	}
	for _, frag := range fragments {
		if !strings.Contains(err.Error(), frag) {
			t.Errorf("error %q does not name %q", err, frag)
		}
	}
	for _, f := range files {
		if after, _ := os.ReadFile(f); !bytes.Equal(before[f], after) {
			t.Errorf("%s changed although the step failed:\n%s", f, after)
		}
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func assertFile(t *testing.T, path, want string) {
	t.Helper()
	if got := readFile(t, path); got != want {
		t.Errorf("%s:\n%s\nwant:\n%s", filepath.Base(path), got, want)
	}
}

// TestDefaultsToLocalSection: every tunable leaves the project and lands, renamed, in the local
// document's section (0 → auto, gha → ci, the ignore list as a set). An authored local section
// value wins, and the local document's own retired `defaults: {buildkit}` folds into `daemon`.
func TestDefaultsToLocalSection(t *testing.T) {
	dir := writeProject(t, map[string]string{"charly.yml": "" +
		"discover: []\n" +
		"defaults:\n" +
		"    jobs: 4\n" +
		"    stage_parallelism: 0\n" +
		"    stage_parallelism_cap: 6\n" +
		"    context_ignore: [box, .check, box]\n" +
		"    cache: gha\n" +
		"    buildkit:\n" +
		"        max_parallelism: 8\n" +
		"    keep_images: 3\n" +
		"    keep_check_runs: 5\n"})
	local := writeOverlay(t, ""+
		"defaults:\n"+
		"    buildkit:\n"+
		"        max_parallelism: 2\n"+
		"section:\n"+
		"    build:\n"+
		"        concurrency: 2\n")
	migrateTwice(t, dir, local)
	assertFile(t, filepath.Join(dir, "charly.yml"), "discover: []\n")
	assertFile(t, local, ""+
		"section:\n"+
		"    build:\n"+
		"        concurrency: 2\n"+
		"        action_concurrency: auto\n"+
		"        action_concurrency_limit: 6\n"+
		"        context_ignore: [box, .check]\n"+
		"        cache: ci\n"+
		"        daemon:\n"+
		"            max_parallelism: 2\n"+
		"    operations:\n"+
		"        retention:\n"+
		"            image: 3\n"+
		"            check_run: 5\n")
}

// TestDefaultsToLocalSection_ProjectOnly: the remote-cache run (project-only) drops another
// repository's tunables from the cache and never writes a local document.
func TestDefaultsToLocalSection_ProjectOnly(t *testing.T) {
	dir := writeProject(t, map[string]string{"charly.yml": "discover: []\ndefaults:\n    jobs: 4\n    keep_images: 3\n"})
	migrateTwice(t, dir, "")
	assertFile(t, filepath.Join(dir, "charly.yml"), "discover: []\n")
	if !findMigration(t, "defaults-to-local-section").TouchesHost {
		t.Error("defaults-to-local-section must be touches_host: it writes the local document")
	}
}

// TestDefaultsToLocalSection_RetentionZero: a retention of 0 has no #Retention value (a count is
// at least 1), so the step refuses it instead of inventing one.
func TestDefaultsToLocalSection_RetentionZero(t *testing.T) {
	dir := writeProject(t, map[string]string{"charly.yml": "discover: []\ndefaults:\n    keep_images: 0\n"})
	local := filepath.Join(t.TempDir(), "charly.yml")
	migrateFails(t, dir, local, []string{filepath.Join(dir, "charly.yml")}, "defaults.keep_images: 0", "#Retention")
	if _, err := os.Stat(local); !os.IsNotExist(err) {
		t.Errorf("the local document was written although the step failed")
	}
}

// TestDefaultsReadiness_FailsLoudly: `defaults.readiness` has no home (opencharly/spec#504), so
// the migration fails naming it, in the project and in the local document, and writes nothing.
func TestDefaultsReadiness_FailsLoudly(t *testing.T) {
	dir := writeProject(t, map[string]string{"charly.yml": "discover: []\ndefaults:\n    jobs: 4\n    readiness:\n        poll_interval_local: 2s\n"})
	migrateFails(t, dir, "", []string{filepath.Join(dir, "charly.yml")}, "defaults.readiness", "opencharly/spec#504")

	dir = writeProject(t, map[string]string{"charly.yml": "discover: []\n"})
	local := writeOverlay(t, "defaults:\n    readiness:\n        per_attempt: 5s\n")
	migrateFails(t, dir, local, []string{local}, "the local document", "defaults.readiness", "opencharly/spec#504")
}

// TestDefaultsRegistry_ToDefaultImageRegistry: `defaults.registry` becomes the document's
// `default.image_registry`, in the block's place, and an existing `default:` keeps its fields.
func TestDefaultsRegistry_ToDefaultImageRegistry(t *testing.T) {
	dir := writeProject(t, map[string]string{"charly.yml": "" +
		"repo: github.com/example/r\n" +
		"defaults:\n" +
		"    registry: ghcr.io/example\n" +
		"discover: []\n"})
	migrateTwice(t, dir, "")
	assertFile(t, filepath.Join(dir, "charly.yml"), ""+
		"repo: github.com/example/r\n"+
		"default:\n"+
		"    image_registry: ghcr.io/example\n"+
		"discover: []\n")

	dir = writeProject(t, map[string]string{"charly.yml": "" +
		"default:\n" +
		"    update_gate: manual\n" +
		"defaults:\n" +
		"    registry: ghcr.io/example\n"})
	migrateTwice(t, dir, "")
	assertFile(t, filepath.Join(dir, "charly.yml"), "default:\n    update_gate: manual\n    image_registry: ghcr.io/example\n")
}

// TestDefaultsRegistry_Conflict: a `default.image_registry` that names another registry than
// `defaults.registry` would lose one of them, so the step refuses.
func TestDefaultsRegistry_Conflict(t *testing.T) {
	dir := writeProject(t, map[string]string{"charly.yml": "default:\n    image_registry: ghcr.io/a\ndefaults:\n    registry: ghcr.io/b\n"})
	migrateFails(t, dir, "", []string{filepath.Join(dir, "charly.yml")}, "ghcr.io/a", "ghcr.io/b", "disagree")
}

// TestDefaultsEntityNamedDefault: `default` is the document's directive now; an entity of that
// name must be renamed by its author, so the step names it and writes nothing.
func TestDefaultsEntityNamedDefault(t *testing.T) {
	dir := writeProject(t, map[string]string{"charly.yml": "defaults:\n    registry: ghcr.io/a\ndefault:\n    pod:\n        agent_provisioned: true\n"})
	migrateFails(t, dir, "", []string{filepath.Join(dir, "charly.yml")}, "an entity is named `default`", "rename the entity")
}

// TestDefaultsBuild_InlinedWithoutFallback: `build` has no fallback (a box without one fails to
// resolve), so it is never dropped. It lands on a box whose own build and base chain are empty —
// an external base, a `from:` builder — and once on a base box, whose child then inherits it
// instead of repeating it. A box with its own build, a box below one, and a box on an imported
// namespace (whose own repository migrates it) take nothing.
func TestDefaultsBuild_InlinedWithoutFallback(t *testing.T) {
	dir := writeProject(t, map[string]string{
		"charly.yml": "" +
			"import:\n" +
			"    - up: '@github.com/example/up:v1'\n" +
			"defaults:\n" +
			"    build: [rpm]\n" +
			"discover:\n" +
			"    - path: box\n" +
			"      recursive: true\n",
		"box/base/charly.yml":     "base:\n    candy:\n        base: quay.io/fedora/fedora:43\n",
		"box/child/charly.yml":    "child:\n    candy:\n        base: base\n",
		"box/own/charly.yml":      "own:\n    candy:\n        base: quay.io/fedora/fedora:43\n        build: [deb]\n",
		"box/below/charly.yml":    "below:\n    candy:\n        base: own\n",
		"box/up/charly.yml":       "upbox:\n    candy:\n        base: up.thing\n",
		"box/pacstrap/charly.yml": "pacstrap:\n    candy:\n        from: builder:pacstrap\n",
		"candy/layer/charly.yml":  "layer:\n    candy:\n        description: a layer carries neither base nor from\n",
	})
	migrateTwice(t, dir, "")
	assertFile(t, filepath.Join(dir, "box/base/charly.yml"), "base:\n    candy:\n        base: quay.io/fedora/fedora:43\n        build: [rpm]\n")
	assertFile(t, filepath.Join(dir, "box/pacstrap/charly.yml"), "pacstrap:\n    candy:\n        from: builder:pacstrap\n        build: [rpm]\n")
	for _, f := range []string{"box/child/charly.yml", "box/own/charly.yml", "box/below/charly.yml", "box/up/charly.yml", "candy/layer/charly.yml"} {
		if strings.Contains(readFile(t, filepath.Join(dir, f)), "rpm") {
			t.Errorf("%s took the default build although its own value, its chain or its namespace supplies one:\n%s", f, readFile(t, filepath.Join(dir, f)))
		}
	}
	if strings.Contains(readFile(t, filepath.Join(dir, "charly.yml")), "defaults") {
		t.Error("the defaults block survived")
	}
}

// TestDefaultsUser_NeverDropped: an authored user — even "user", the fallback's own value — is
// what keeps `user_policy: auto` from adopting the distro's base user, so `defaults.user` always
// lands on every box without its own user.
func TestDefaultsUser_NeverDropped(t *testing.T) {
	dir := writeProject(t, map[string]string{
		"charly.yml":          "defaults:\n    user: user\n",
		"box/a/charly.yml":    "a:\n    candy:\n        base: quay.io/fedora/fedora:43\n",
		"box/mine/charly.yml": "mine:\n    candy:\n        base: a\n        user: root\n",
	})
	migrateTwice(t, dir, "")
	assertFile(t, filepath.Join(dir, "box/a/charly.yml"), "a:\n    candy:\n        base: quay.io/fedora/fedora:43\n        user: user\n")
	assertFile(t, filepath.Join(dir, "box/mine/charly.yml"), "mine:\n    candy:\n        from: a\n        user: root\n")
}

// TestDefaultsScalars_FallbackDecides: a field with a fallback is dropped when the default equals
// it (tag auto, uid/gid 1000, user_policy auto, both platforms) and written otherwise; `merge` has
// no fallback but none, so it is always written; `base` is dropped (no box can fall back to it); a
// field nothing ever read (`env`) leaves with the block.
func TestDefaultsScalars_FallbackDecides(t *testing.T) {
	dir := writeProject(t, map[string]string{
		"charly.yml": "defaults:\n    tag: auto\n    uid: 1000\n    gid: 1000\n    user_policy: auto\n" +
			"    platform: [linux/amd64, linux/arm64]\n    base: quay.io/fedora/fedora:43\n    env:\n        A: b\n",
		"box/a/charly.yml": "a:\n    candy:\n        base: docker.io/library/alpine:3\n",
	})
	migrateTwice(t, dir, "")
	assertFile(t, filepath.Join(dir, "box/a/charly.yml"), "a:\n    candy:\n        base: docker.io/library/alpine:3\n")
	assertFile(t, filepath.Join(dir, "charly.yml"), "{}\n")

	dir = writeProject(t, map[string]string{
		"charly.yml": "defaults:\n    tag: v1\n    uid: 1001\n    gid: 1002\n    user_policy: create\n" +
			"    platform: [linux/amd64]\n    network: host\n    merge:\n        auto: false\n        max_mb: 128\n",
		"box/a/charly.yml": "a:\n    candy:\n        base: docker.io/library/alpine:3\n        tag: own\n",
	})
	migrateTwice(t, dir, "")
	assertFile(t, filepath.Join(dir, "box/a/charly.yml"), ""+
		"a:\n    candy:\n        base: docker.io/library/alpine:3\n"+
		"        platform: [linux/amd64]\n"+
		"        uid: 1001\n        gid: 1002\n        user_policy: create\n        network: host\n"+
		"        merge:\n            auto: false\n            max_mb: 128\n"+
		"        tag: own\n")
}

// TestDefaultsDistro_Chained: distro resolves like build (own, base chain, default), so it lands on
// the base box only.
func TestDefaultsDistro_Chained(t *testing.T) {
	dir := writeProject(t, map[string]string{
		"charly.yml":       "defaults:\n    distro: [fedora]\n",
		"box/b/charly.yml": "b:\n    candy:\n        base: quay.io/fedora/fedora:43\n",
		"box/c/charly.yml": "c:\n    candy:\n        base: b\n",
	})
	migrateTwice(t, dir, "")
	assertFile(t, filepath.Join(dir, "box/b/charly.yml"), "b:\n    candy:\n        base: quay.io/fedora/fedora:43\n        distro: [fedora]\n")
	assertFile(t, filepath.Join(dir, "box/c/charly.yml"), "c:\n    candy:\n        from: b\n")
}

// TestDefaultsBuilder_PerKey: builder lands per KEY, and only where no other rung supplies it: the
// distro-keyed map (the first box by name carrying the distro and a map), the root-local base's
// map, or the box's own map (which the missing keys join). A default naming the box itself is
// filtered, as the resolver filters it.
func TestDefaultsBuilder_PerKey(t *testing.T) {
	dir := writeProject(t, map[string]string{
		"charly.yml": "defaults:\n    builder:\n        npm: def-builder\n        pixi: def-builder\n        cargo: def-builder\n        aur: def-builder\n",
		"box/os/charly.yml": "os:\n    candy:\n        base: docker.io/x/os:1\n        distro: [os]\n" +
			"        builder:\n            npm: os-builder\n",
		"box/app/charly.yml":         "app:\n    candy:\n        base: os\n        builder:\n            pixi: own-builder\n",
		"box/tool/charly.yml":        "tool:\n    candy:\n        base: app\n",
		"box/def-builder/charly.yml": "def-builder:\n    candy:\n        base: docker.io/x/os:1\n        builder:\n            npm: os-builder\n",
	})
	migrateTwice(t, dir, "")
	// os: its own npm; pixi/cargo/aur from the default.
	assertFile(t, filepath.Join(dir, "box/os/charly.yml"), "os:\n    candy:\n        base: docker.io/x/os:1\n        distro: [os]\n"+
		"        builder:\n            npm: os-builder\n            aur: def-builder\n            cargo: def-builder\n            pixi: def-builder\n")
	// app: npm from the distro-keyed map (os) and its base; pixi its own; nothing to add.
	assertFile(t, filepath.Join(dir, "box/app/charly.yml"), "app:\n    candy:\n        from: os\n        build_with:\n            pixi: own-builder\n")
	// tool: its base (app) gives pixi, the distro-keyed os map (now with the defaults) the rest.
	assertFile(t, filepath.Join(dir, "box/tool/charly.yml"), "tool:\n    candy:\n        from: app\n")
	// def-builder: every default names itself, so the resolver filtered all of them.
	assertFile(t, filepath.Join(dir, "box/def-builder/charly.yml"), "def-builder:\n    candy:\n        base: docker.io/x/os:1\n        builder:\n            npm: os-builder\n")
}

// TestDefaultsBuilder_UnknownDistro: a box whose distro comes from an imported namespace takes the
// default keys when no distro-keyed map disagrees, and fails loudly when one does.
func TestDefaultsBuilder_UnknownDistro(t *testing.T) {
	files := map[string]string{
		"charly.yml":        "import:\n    - up: '@github.com/example/up:v1'\ndefaults:\n    builder:\n        npm: up.builder\n",
		"box/x/charly.yml":  "x:\n    candy:\n        base: up.os\n",
		"box/os/charly.yml": "os:\n    candy:\n        base: docker.io/x/os:1\n        distro: [os]\n        builder:\n            npm: up.builder\n",
	}
	dir := writeProject(t, files)
	migrateTwice(t, dir, "")
	assertFile(t, filepath.Join(dir, "box/x/charly.yml"), "x:\n    candy:\n        from: up.os\n        build_with:\n            npm: up.builder\n")

	files["box/os/charly.yml"] = "os:\n    candy:\n        base: docker.io/x/os:1\n        distro: [os]\n        builder:\n            npm: os.other\n"
	dir = writeProject(t, files)
	migrateFails(t, dir, "", []string{filepath.Join(dir, "box/x/charly.yml"), filepath.Join(dir, "charly.yml")}, `box "x"`, "imported namespace", "npm")
}

// TestDefaultsNestedProject: a nested project (a fixture with its own charly.yml and `defaults:`)
// rules its own boxes; the outer project's defaults never reach them.
func TestDefaultsNestedProject(t *testing.T) {
	dir := writeProject(t, map[string]string{
		"charly.yml":                       "defaults:\n    registry: ghcr.io/outer\n    build: [pac]\n",
		"box/a/charly.yml":                 "a:\n    candy:\n        base: docker.io/x/a:1\n",
		"candy/c/fixture/charly.yml":       "defaults:\n    registry: ghcr.io/inner\n    build: [rpm]\n",
		"candy/c/fixture/box/f/charly.yml": "f:\n    candy:\n        base: quay.io/fedora/fedora:43\n",
	})
	migrateTwice(t, dir, "")
	assertFile(t, filepath.Join(dir, "box/a/charly.yml"), "a:\n    candy:\n        base: docker.io/x/a:1\n        build: [pac]\n")
	assertFile(t, filepath.Join(dir, "candy/c/fixture/box/f/charly.yml"), "f:\n    candy:\n        base: quay.io/fedora/fedora:43\n        build: [rpm]\n")
	assertFile(t, filepath.Join(dir, "candy/c/fixture/charly.yml"), "default:\n    image_registry: ghcr.io/inner\n")
}

// TestDefaultsUnknownKey: a key that is no box field, tunable or registry has no known home, so
// the step refuses to drop it.
func TestDefaultsUnknownKey(t *testing.T) {
	dir := writeProject(t, map[string]string{"charly.yml": "defaults:\n    flavour: vanilla\n"})
	migrateFails(t, dir, "", []string{filepath.Join(dir, "charly.yml")}, "defaults.flavour", "no", "home")
}
