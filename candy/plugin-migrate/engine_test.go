package migrate

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestMigrationTable_CompactNodeForm: the table carries the schema-compaction
// migration — an apply: goHook entry that touches host state — as its FIRST
// (oldest) step, ahead of any later step.
func TestMigrationTable_CompactNodeForm(t *testing.T) {
	if len(migrationTable) == 0 {
		t.Fatal("migration table is empty, expected at least the compact-node-form entry")
	}
	m := migrationTable[0]
	if m.Name != "compact-node-form" || m.Apply != "compactNodeForm" || !m.TouchesHost {
		t.Errorf("unexpected first table entry: %+v", m)
	}
	if _, ok := goHooks[m.Apply]; !ok {
		t.Errorf("hook %q not registered in goHooks", m.Apply)
	}
}

// TestMigrationTable_StripCandyLibvirtField: the table carries the candy-level
// `libvirt:` field removal as a project-only (non-touches_host) apply: goHook
// entry, strictly after compact-node-form.
//
// The table's shape is asserted APPEND-PROOF rather than by a hard-coded entry count:
// the table is append-only (a new cutover IS a new entry, appended last), so a frozen
// total is a change-detector that reports a false failure on every legitimate append —
// it did exactly that when retire-empty-group-node was appended. The invariants that
// actually protect the table are asserted instead: every entry is well-formed (exactly
// one of ops/apply, this engine's own gate), no name repeats, and the oldest entry is
// still present.
func TestMigrationTable_StripCandyLibvirtField(t *testing.T) {
	seen := map[string]bool{}
	for i, e := range migrationTable {
		if e.Name == "" {
			t.Fatalf("table entry %d carries no name: %+v", i, e)
		}
		if seen[e.Name] {
			t.Fatalf("table entry %q appears more than once", e.Name)
		}
		seen[e.Name] = true
		if (len(e.Ops) > 0) == (e.Apply != "") {
			t.Fatalf("table entry %q must carry exactly one of ops/apply: %+v", e.Name, e)
		}
	}
	if !seen["compact-node-form"] {
		t.Fatalf("the oldest table entry (compact-node-form) is missing")
	}
	m := migrationTable[1]
	if m.Name != "strip-candy-libvirt-field" || m.Apply != "stripCandyLibvirtField" || m.TouchesHost {
		t.Errorf("unexpected second table entry: %+v", m)
	}
	if _, ok := goHooks[m.Apply]; !ok {
		t.Errorf("hook %q not registered in goHooks", m.Apply)
	}
}

// TestMigrationTable_StripDeployShellOverlay: the table carries the deploy-scope
// `shell:` overlay field removal as a touches_host apply: goHook entry (the field
// was authorable on the per-host charly.yml too), strictly after
// strip-candy-libvirt-field.
func TestMigrationTable_StripDeployShellOverlay(t *testing.T) {
	m := migrationTable[2]
	if m.Name != "strip-deploy-shell-overlay" || m.Apply != "stripDeployShellOverlay" || !m.TouchesHost {
		t.Errorf("unexpected third table entry: %+v", m)
	}
	if _, ok := goHooks[m.Apply]; !ok {
		t.Errorf("hook %q not registered in goHooks", m.Apply)
	}
}

// TestMigrationTable_K8sToKubernetes: the table carries the deploy-substrate
// kind rename as the 4th entry: op 1 renames every `k8s:` key to `kubernetes:`
// (scope any), then op 2 renames the inner deploy-knobs `kubernetes:` block to
// `deploy:` scoped under_kind "kubernetes" — in that exact order, strictly after
// strip-deploy-shell-overlay.
func TestMigrationTable_K8sToKubernetes(t *testing.T) {
	m := migrationTable[3]
	if m.Name != "k8s-to-kubernetes" || len(m.Ops) != 2 {
		t.Fatalf("unexpected fourth table entry: %+v", m)
	}
	op1, op2 := m.Ops[0], m.Ops[1]
	if op1.Op != "rename_key" || op1.From != "k8s" || op1.To != "kubernetes" || op1.Scope != "any" {
		t.Errorf("op1 should rename k8s→kubernetes scope any: %+v", op1)
	}
	if op2.Op != "rename_key" || op2.From != "kubernetes" || op2.To != "deploy" || op2.UnderKind != "kubernetes" {
		t.Errorf("op2 should rename kubernetes→deploy under_kind kubernetes: %+v", op2)
	}
}

// TestMigrationTable_PodmanJobsToStageParallelism: the table carries the build-speed
// inner-knob rename — `podman_jobs`/`podman_jobs_cap` →
// `stage_parallelism`/`stage_parallelism_cap` — as two ORDERED rename_key ops over
// the whole document, and it is NOT touches_host: the per-host overlay is a
// RuntimeConfig and carries no build defaults, so a host-touching flag here would
// only make remote-cache auto-migration skip a PROJECT key.
func TestMigrationTable_PodmanJobsToStageParallelism(t *testing.T) {
	m := findMigration(t, "podman-jobs-to-stage-parallelism")
	if len(m.Ops) != 2 {
		t.Fatalf("unexpected table entry: %+v", m)
	}
	if m.TouchesHost {
		t.Error("the step renames a PROJECT key; touches_host would make remote-cache auto-migration skip it")
	}
	if m.Apply != "" {
		t.Errorf("a pure ops step must carry no apply hook: %+v", m)
	}
	op1, op2 := m.Ops[0], m.Ops[1]
	if op1.Op != "rename_key" || op1.From != "podman_jobs" || op1.To != "stage_parallelism" || op1.Scope != "any" {
		t.Errorf("op1 should rename podman_jobs→stage_parallelism scope any: %+v", op1)
	}
	if op2.Op != "rename_key" || op2.From != "podman_jobs_cap" || op2.To != "stage_parallelism_cap" || op2.Scope != "any" {
		t.Errorf("op2 should rename podman_jobs_cap→stage_parallelism_cap scope any: %+v", op2)
	}
	// Two ops are REQUIRED, not cosmetic: the walker matches a key exactly, so one
	// op can never carry both keys. Prove the shipped PAIR covers both.
	out, changed := applyTransform(t, m, "defaults:\n  podman_jobs: 0\n  podman_jobs_cap: 8\n")
	if !changed || strings.Contains(out, "podman_jobs") {
		t.Fatalf("the shipped entry left a retired key behind: %q", out)
	}
	if !strings.Contains(out, "stage_parallelism: 0") || !strings.Contains(out, "stage_parallelism_cap: 8") {
		t.Errorf("both keys must be renamed with their values: %q", out)
	}
}

// TestPodmanJobsToStageParallelism_KeepsTheOuterKnob: the renamed knob is the INNER
// one (stages of a single build); the outer `jobs:` (images per DAG level) keeps its
// own name. This is the assertion that fails if the step is ever "improved" into a
// fold, and it pins the renamed key's value AND its inline comment.
func TestPodmanJobsToStageParallelism_KeepsTheOuterKnob(t *testing.T) {
	m := findMigration(t, "podman-jobs-to-stage-parallelism")
	in := "defaults:\n  jobs: 4\n  podman_jobs: 0 # 0 = auto\n  podman_jobs_cap: 8\n"
	out, changed := applyTransform(t, m, in)
	if !changed {
		t.Fatal("the rename reported no change on a document carrying the retired keys")
	}
	if !strings.Contains(out, "jobs: 4") {
		t.Errorf("the OUTER jobs: knob must keep its name and value: %q", out)
	}
	if !strings.Contains(out, "stage_parallelism: 0") || !strings.Contains(out, "0 = auto") {
		t.Errorf("the renamed key must keep its value and inline comment: %q", out)
	}
	if strings.Contains(out, "podman_jobs") {
		t.Errorf("a retired key survived: %q", out)
	}
	// Idempotent by contract: the whole table is applied on every run.
	if _, again := applyTransform(t, m, out); again {
		t.Error("second pass changed an already-migrated document")
	}
}

// TestRunMigrations_PodmanJobsReachTheLocalSection: the retired podman_jobs knobs through the
// REAL driver, on disk, across the whole chain: podman-jobs-to-stage-parallelism renames them,
// then defaults-to-local-section moves them out of the project into the local document's
// `section.build` under their final names (0 → auto). The project keeps no `defaults:`, the
// OUTER `jobs:` lands as `concurrency`, and a SECOND full run reports no change (the table's
// idempotency contract, exercised end to end). The local document is a temp file, never the
// operator's.
func TestRunMigrations_PodmanJobsReachTheLocalSection(t *testing.T) {
	dir := t.TempDir()
	body := "" +
		"discover: []\n" +
		"defaults:\n" +
		"  jobs: 4\n" +
		"  podman_jobs: 0 # 0 = auto\n" +
		"  podman_jobs_cap: 8\n"
	root := filepath.Join(dir, "charly.yml")
	if err := os.WriteFile(root, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(t.TempDir(), "config", "charly.yml") // its directory does not exist yet
	var out bytes.Buffer
	changed, err := runMigrations(&MigrateContext{Dir: dir, HostDeployPath: local, Out: &out}, false)
	if err != nil {
		t.Fatalf("runMigrations: %v", err)
	}
	if !changed {
		t.Fatalf("expected the retired keys to move; output: %q", out.String())
	}
	after, _ := os.ReadFile(root)
	if got := string(after); strings.Contains(got, "podman_jobs") || strings.Contains(got, "defaults") || strings.Contains(got, "jobs") {
		t.Errorf("a retired key survived in the project:\n%s", got)
	}
	section, _ := os.ReadFile(local)
	want := "section:\n    build:\n        concurrency: 4\n        action_concurrency: auto\n        action_concurrency_limit: 8\n"
	if string(section) != want {
		t.Errorf("the local document:\n%s\nwant:\n%s", section, want)
	}
	var out2 bytes.Buffer
	again, err := runMigrations(&MigrateContext{Dir: dir, HostDeployPath: local, Out: &out2}, false)
	if err != nil {
		t.Fatalf("second runMigrations: %v", err)
	}
	if again {
		t.Errorf("second run reported changes on an already-migrated project: %q", out2.String())
	}
}

// TestStripCandyLibvirtField_RemovesCandyLevelOnly: the reshaper removes ONLY the
// direct candy-body `libvirt:` field, leaving a same-named `vm:`-kind entity's own
// domain-config `libvirt: {...}` object AND a `libvirt:` check-verb step nested in
// a candy's `plan:` completely untouched (the exact ambiguity a blanket
// under_kind-scoped delete_key op would have gotten wrong — see the hook's header).
func TestStripCandyLibvirtField_RemovesCandyLevelOnly(t *testing.T) {
	m := migration{Name: "t", Apply: "stripCandyLibvirtField"}
	in := "" +
		"qemu-guest-agent:\n" +
		"  candy:\n" +
		"    version: 2026.149.1200\n" +
		"    package: [qemu-guest-agent]\n" +
		"    libvirt: [\"<channel type='unix'/>\"]\n" +
		"    plan:\n" +
		"      - check: the libvirt domain is queryable\n" +
		"        libvirt: info\n" +
		"vm-libvirt:\n" +
		"  vm:\n" +
		"    libvirt:\n" +
		"      devices:\n" +
		"        channels: [{type: unix}]\n"
	out, changed := applyTransform(t, m, in)
	if !changed {
		t.Fatal("expected the candy-level libvirt: field to be removed")
	}
	var doc struct {
		QemuGuestAgent struct {
			Candy struct {
				Package []string         `yaml:"package"`
				Libvirt []string         `yaml:"libvirt"`
				Plan    []map[string]any `yaml:"plan"`
			} `yaml:"candy"`
		} `yaml:"qemu-guest-agent"`
		VmLibvirt struct {
			Vm struct {
				Libvirt map[string]any `yaml:"libvirt"`
			} `yaml:"vm"`
		} `yaml:"vm-libvirt"`
	}
	if err := yaml.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("reparse: %v\n%s", err, out)
	}
	if doc.QemuGuestAgent.Candy.Libvirt != nil {
		t.Errorf("candy-level libvirt: field survived: %v", doc.QemuGuestAgent.Candy.Libvirt)
	}
	if len(doc.QemuGuestAgent.Candy.Package) != 1 || doc.QemuGuestAgent.Candy.Package[0] != "qemu-guest-agent" {
		t.Errorf("unrelated candy field damaged: %v", doc.QemuGuestAgent.Candy.Package)
	}
	if len(doc.QemuGuestAgent.Candy.Plan) != 1 || doc.QemuGuestAgent.Candy.Plan[0]["libvirt"] != "info" {
		t.Errorf("the candy's own plan-step libvirt: check-verb sugar was damaged: %v", doc.QemuGuestAgent.Candy.Plan)
	}
	if doc.VmLibvirt.Vm.Libvirt == nil {
		t.Error("the vm entity's own libvirt: domain config was incorrectly removed")
	}
	if _, changed2 := applyTransform(t, m, out); changed2 {
		t.Error("second pass changed an already-migrated doc")
	}
}

// TestStripDeployShellOverlay_RemovesSequenceValuedOnly: the reshaper removes ONLY
// a direct, SEQUENCE-valued `shell:` key (the retired deploy-scope overlay),
// leaving a candy's own MAPPING-valued `shell:` (#Shell intrinsic init) on a
// DIFFERENT entity completely untouched — the exact ambiguity a blanket
// scope-scoped delete_key op would have gotten wrong (see the hook's header).
func TestStripDeployShellOverlay_RemovesSequenceValuedOnly(t *testing.T) {
	m := migration{Name: "t", Apply: "stripDeployShellOverlay"}
	in := "" +
		"mydeploy:\n" +
		"  pod:\n" +
		"    image: x\n" +
		"    shell:\n" +
		"    - id: direnv\n" +
		"      bash:\n" +
		"        init: direnv hook bash\n" +
		"mycandy:\n" +
		"  candy:\n" +
		"    version: 2026.149.1200\n" +
		"    description: d\n" +
		"    shell:\n" +
		"      init: export FOO=bar\n" +
		"    plan:\n" +
		"    - check: c\n" +
		"      file: /x\n"
	out, changed := applyTransform(t, m, in)
	if !changed {
		t.Fatal("expected the deploy-scope sequence-valued shell: field to be removed")
	}
	var doc struct {
		MyDeploy struct {
			Pod struct {
				Image string           `yaml:"image"`
				Shell []map[string]any `yaml:"shell"`
			} `yaml:"pod"`
		} `yaml:"mydeploy"`
		MyCandy struct {
			Candy struct {
				Shell map[string]any   `yaml:"shell"`
				Plan  []map[string]any `yaml:"plan"`
			} `yaml:"candy"`
		} `yaml:"mycandy"`
	}
	if err := yaml.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("reparse: %v\n%s", err, out)
	}
	if doc.MyDeploy.Pod.Shell != nil {
		t.Errorf("deploy-scope sequence-valued shell: survived: %v", doc.MyDeploy.Pod.Shell)
	}
	if doc.MyDeploy.Pod.Image != "x" {
		t.Errorf("unrelated pod field damaged: %v", doc.MyDeploy.Pod.Image)
	}
	if doc.MyCandy.Candy.Shell == nil {
		t.Error("the candy's own mapping-valued shell: field was incorrectly removed")
	}
	if len(doc.MyCandy.Candy.Plan) != 1 || doc.MyCandy.Candy.Plan[0]["file"] != "/x" {
		t.Errorf("the candy's own plan was damaged: %v", doc.MyCandy.Candy.Plan)
	}
	if _, changed2 := applyTransform(t, m, out); changed2 {
		t.Error("second pass changed an already-migrated doc")
	}
}

// writeRoot writes a minimal, already-current (version-free) project charly.yml.
func writeRoot(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	body := "discover: []\n"
	if err := os.WriteFile(filepath.Join(dir, "charly.yml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// findMigration returns the table entry with the given name. The table is append-only,
// so tests locate an entry by NAME rather than by a hard-coded index or "last entry"
// (a positional assertion is a change-detector that fails on every legitimate append).
func findMigration(t *testing.T, name string) migration {
	t.Helper()
	for _, m := range migrationTable {
		if m.Name == name {
			return m
		}
	}
	t.Fatalf("migration table has no entry named %q", name)
	return migration{}
}

// TestRunMigrations_AlreadyCurrentNoOp: a document with no old shapes and no
// version keys is untouched — nothing to migrate.
func TestRunMigrations_AlreadyCurrentNoOp(t *testing.T) {
	dir := writeRoot(t)
	before, _ := os.ReadFile(filepath.Join(dir, "charly.yml"))
	var out bytes.Buffer
	changed, err := runMigrations(&MigrateContext{Dir: dir, Out: &out}, false)
	if err != nil {
		t.Fatalf("runMigrations: %v", err)
	}
	if changed {
		t.Error("already-current config reported changed=true")
	}
	if !strings.Contains(out.String(), "nothing to migrate") {
		t.Errorf("want 'nothing to migrate', got %q", out.String())
	}
	after, _ := os.ReadFile(filepath.Join(dir, "charly.yml"))
	if !bytes.Equal(before, after) {
		t.Error("already-current config was modified")
	}
}

// TestRunMigrations_StripsVersionStamp: a document carrying a top-level `version:`
// and a per-entity (candy) `version:` has BOTH stripped by the universal
// strip-version-stamp step, while unrelated fields survive.
func TestRunMigrations_StripsVersionStamp(t *testing.T) {
	dir := t.TempDir()
	body := "" +
		"version: 2026.248.1030\n" +
		"discover: []\n" +
		"mycandy:\n" +
		"  candy:\n" +
		"    version: 2026.186.0100\n" +
		"    description: d\n"
	root := filepath.Join(dir, "charly.yml")
	if err := os.WriteFile(root, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	changed, err := runMigrations(&MigrateContext{Dir: dir, Out: &out}, false)
	if err != nil {
		t.Fatalf("runMigrations: %v", err)
	}
	if !changed {
		t.Fatalf("expected the version stamps to be stripped; output: %q", out.String())
	}
	after, _ := os.ReadFile(root)
	if strings.Contains(string(after), "version:") {
		t.Errorf("a version: key survived:\n%s", after)
	}
	if !strings.Contains(string(after), "description: d") || !strings.Contains(string(after), "discover: []") {
		t.Errorf("unrelated fields damaged:\n%s", after)
	}
	if !strings.Contains(out.String(), "applied strip-version-stamp") {
		t.Errorf("want 'applied strip-version-stamp', got %q", out.String())
	}
}

// TestRunMigrations_LeavesNonManifestVersionAlone: plugin-migrate#16 — the candidate
// sweep covers EVERY root-level *.yml/*.yaml sibling, so the top-level-stamp strip must
// be gated on the charly MANIFEST name. A non-manifest YAML whose `version:` belongs to
// a DIFFERENT tool (.golangci.yml's `version: "2"` is golangci-lint's config version)
// must survive untouched — the top-level `version:` is a charly schema stamp ONLY in a
// charly.yml.
func TestRunMigrations_LeavesNonManifestVersionAlone(t *testing.T) {
	dir := t.TempDir()
	// A root-level non-manifest YAML sibling carrying a foreign `version:`.
	golangci := "version: \"2\"\n\nrun:\n  timeout: 10m\nlinters:\n  enable:\n    - gofmt\n"
	foreign := filepath.Join(dir, ".golangci.yml")
	if err := os.WriteFile(foreign, []byte(golangci), 0o644); err != nil {
		t.Fatal(err)
	}
	// A real charly manifest in the same dir, so the sweep actually runs the step.
	root := filepath.Join(dir, "charly.yml")
	if err := os.WriteFile(root, []byte("version: 2026.248.1030\ndiscover: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if _, err := runMigrations(&MigrateContext{Dir: dir, Out: &out}, false); err != nil {
		t.Fatalf("runMigrations: %v", err)
	}
	after, _ := os.ReadFile(foreign)
	if !bytes.Equal(after, []byte(golangci)) {
		t.Errorf("non-manifest .golangci.yml was modified (plugin-migrate#16):\n%s", after)
	}
	// And the real manifest's stamp WAS stripped (the step still does its job).
	rootAfter, _ := os.ReadFile(root)
	if strings.Contains(string(rootAfter), "version:") {
		t.Errorf("charly.yml stamp survived:\n%s", rootAfter)
	}
}

// TestRunMigrations_Idempotent: running the engine twice is a no-op — the second
// run changes nothing and reports "nothing to migrate". This is the proof that
// `charly migrate` is idempotent.
func TestRunMigrations_Idempotent(t *testing.T) {
	dir := t.TempDir()
	body := "" +
		"version: 2026.186.2323\n" +
		"mycandy:\n" +
		"  candy:\n" +
		"    version: 2026.186.0100\n" +
		"    description: d\n"
	root := filepath.Join(dir, "charly.yml")
	if err := os.WriteFile(root, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if _, err := runMigrations(&MigrateContext{Dir: dir, Out: &out}, false); err != nil {
		t.Fatalf("first run: %v", err)
	}
	afterFirst, _ := os.ReadFile(root)

	out.Reset()
	changed, err := runMigrations(&MigrateContext{Dir: dir, Out: &out}, false)
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	if changed {
		t.Errorf("second run must be a no-op, output: %q", out.String())
	}
	if !strings.Contains(out.String(), "nothing to migrate") {
		t.Errorf("second run: want 'nothing to migrate', got %q", out.String())
	}
	afterSecond, _ := os.ReadFile(root)
	if !bytes.Equal(afterFirst, afterSecond) {
		t.Error("second run modified the already-migrated config")
	}
}

// TestStripEntityVersionKey_RemovesEntityBodyOnly: the walk removes a direct
// `version:` child of candy/box/deploy entity bodies, leaving a same-named key
// nested deeper inside an entity untouched.
func TestStripEntityVersionKey_RemovesEntityBodyOnly(t *testing.T) {
	in := "" +
		"mycandy:\n" +
		"  candy:\n" +
		"    version: 2026.186.0100\n" +
		"    description: d\n" +
		"mybox:\n" +
		"  box:\n" +
		"    version: 2026.186.0100\n" +
		"mydeploy:\n" +
		"  deploy:\n" +
		"    version: 2026.186.0100\n" +
		"    nested:\n" +
		"      version: keep-me\n"
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(in), &doc); err != nil {
		t.Fatal(err)
	}
	if !stripEntityVersionKey(&doc) {
		t.Fatal("expected entity version keys to be stripped")
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		t.Fatal(err)
	}
	_ = enc.Close()
	got := buf.String()
	if strings.Contains(got, "version: 2026.186.0100") {
		t.Errorf("an entity-body version: survived:\n%s", got)
	}
	if !strings.Contains(got, "version: keep-me") {
		t.Errorf("a nested version: key was incorrectly removed:\n%s", got)
	}
	if stripEntityVersionKey(&doc) {
		t.Error("second pass changed an already-stripped doc")
	}
}

// TestRunMigrations_NoConfig: an empty dir is a friendly no-op (not an error).
func TestRunMigrations_NoConfig(t *testing.T) {
	changed, err := runMigrations(&MigrateContext{Dir: t.TempDir(), Out: &bytes.Buffer{}}, false)
	if err != nil || changed {
		t.Fatalf("empty dir: changed=%v err=%v", changed, err)
	}
}

// applyTransform runs a migration's transform over a YAML doc string.
func applyTransform(t *testing.T, m migration, in string) (out string, changed bool) {
	t.Helper()
	transform, err := buildDocTransform(m)
	if err != nil {
		t.Fatalf("buildTransform: %v", err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(in), &doc); err != nil {
		t.Fatalf("yaml: %v", err)
	}
	changed = transform(&doc)
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		t.Fatalf("encode: %v", err)
	}
	_ = enc.Close()
	return buf.String(), changed
}

// TestOpWalker_RenameKey: rename preserves the value + inline comment, and is a
// no-op on a second pass (the key is already renamed).
func TestOpWalker_RenameKey(t *testing.T) {
	m := migration{Name: "t", Ops: []migrationOp{{Op: "rename_key", From: "widget", To: "gadget", Scope: "any"}}}
	out, changed := applyTransform(t, m, "top:\n  widget: 5 # keep me\n")
	if !changed || !strings.Contains(out, "gadget: 5") || strings.Contains(out, "widget:") {
		t.Errorf("rename failed: %q", out)
	}
	if !strings.Contains(out, "keep me") {
		t.Errorf("inline comment lost: %q", out)
	}
	if _, changed2 := applyTransform(t, m, out); changed2 {
		t.Error("second pass changed an already-migrated doc")
	}
}

// TestOpWalker_DeleteKey: delete removes the pair and carries the deleted key's
// head comment onto the following key.
func TestOpWalker_DeleteKey(t *testing.T) {
	m := migration{Name: "t", Ops: []migrationOp{{Op: "delete_key", Key: "gone", Scope: "root"}}}
	out, changed := applyTransform(t, m, "gone: 1\nkept: 2\n")
	if !changed || strings.Contains(out, "gone:") || !strings.Contains(out, "kept: 2") {
		t.Errorf("delete failed: %q", out)
	}
}

// TestOpWalker_RenameKeyUnderKind: rename_key scoped by under_kind where the
// renamed key IS the kind renames the nested same-named field (the deploy-knobs
// block) but never the kind DISCRIMINATOR of the entity establishing the scope.
func TestOpWalker_RenameKeyUnderKind(t *testing.T) {
	m := migration{Name: "t", Ops: []migrationOp{{Op: "rename_key", From: "kubernetes", To: "deploy", Scope: "any", UnderKind: "kubernetes"}}}
	// A cluster template carries only the discriminator — nothing to rename.
	// A deploy node carries the discriminator PLUS the inner deploy-knobs block.
	in := "production:\n" +
		"  kubernetes:\n" +
		"    box: \"\"\n" +
		"openclaw:\n" +
		"  kubernetes:\n" +
		"    image: openclaw\n" +
		"    kubernetes:\n" +
		"      namespace: apps\n"
	out, changed := applyTransform(t, m, in)
	if !changed {
		t.Fatal("rename reported no change")
	}
	if strings.Count(out, "deploy:") != 1 {
		t.Fatalf("want exactly the inner block renamed to deploy:, got:\n%s", out)
	}
	if strings.Count(out, "kubernetes:") != 2 {
		t.Fatalf("want both kind discriminators preserved, got:\n%s", out)
	}
	// Idempotent: a second pass changes nothing.
	if _, changed2 := applyTransform(t, m, out); changed2 {
		t.Error("second pass changed an already-migrated doc")
	}
}

// TestOpWalker_RemapScalarUnderKind: remap flips only the scalar inside the
// under_kind-scoped subtree, leaving an identical key elsewhere untouched.
func TestOpWalker_RemapScalarUnderKind(t *testing.T) {
	m := migration{Name: "t", Ops: []migrationOp{{Op: "remap_scalar", Key: "target", From: "host", To: "local", UnderKind: "fleet"}}}
	out, changed := applyTransform(t, m, "d1:\n  fleet:\n    target: host\nother:\n  target: host\n")
	if !changed {
		t.Fatal("remap reported no change")
	}
	if strings.Count(out, "target: local") != 1 || strings.Count(out, "target: host") != 1 {
		t.Errorf("under_kind scope wrong — want exactly one flipped: %q", out)
	}
}

// TestOpWalker_MoveKey: move relocates a pair between two child mappings.
func TestOpWalker_MoveKey(t *testing.T) {
	m := migration{Name: "t", Ops: []migrationOp{{Op: "move_key", Key: "k", FromParent: "a", ToParent: "b"}}}
	out, changed := applyTransform(t, m, "root:\n  a:\n    k: v\n  b:\n    x: y\n")
	if !changed {
		t.Fatal("move reported no change")
	}
	var got map[string]map[string]map[string]string
	if err := yaml.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("reparse: %v", err)
	}
	if _, stillInA := got["root"]["a"]["k"]; stillInA {
		t.Error("k still under a")
	}
	if got["root"]["b"]["k"] != "v" {
		t.Errorf("k not moved to b: %v", got["root"]["b"])
	}
}

// TestBuildTransform_UnknownHook: an `apply:` step naming an unregistered Go hook
// is a hard error (the escape-hatch fail-fast).
func TestBuildTransform_UnknownHook(t *testing.T) {
	if _, err := buildDocTransform(migration{Name: "t", Apply: "nope"}); err == nil {
		t.Fatal("unknown hook accepted; want error")
	}
}

// TestBuildTransform_RegisteredHook: an `apply:` step dispatches to its registered
// goHooks entry.
func TestBuildTransform_RegisteredHook(t *testing.T) {
	const name = "__test_hook_marker"
	called := false
	goHooks[name] = func(*yaml.Node) bool { called = true; return true }
	defer delete(goHooks, name)
	transform, err := buildDocTransform(migration{Name: "t", Apply: name})
	if err != nil {
		t.Fatalf("buildTransform: %v", err)
	}
	var doc yaml.Node
	_ = yaml.Unmarshal([]byte("a: 1\n"), &doc)
	if !transform(&doc) || !called {
		t.Error("registered hook not dispatched")
	}
}

// TestRunMigrations_StripsOverlayVersionStamp: in full mode the per-host overlay's
// top-level `version:` stamp is stripped too, and the run is idempotent.
func TestRunMigrations_StripsOverlayVersionStamp(t *testing.T) {
	dir := writeRoot(t)
	overlay := filepath.Join(t.TempDir(), "charly.yml")
	body := "version: 2026.186.2323\ngithubrunner:\n    pod:\n        image: githubrunner\n"
	if err := os.WriteFile(overlay, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	changed, err := runMigrations(&MigrateContext{Dir: dir, HostDeployPath: overlay, Out: &out}, false)
	if err != nil {
		t.Fatalf("runMigrations: %v", err)
	}
	if !changed {
		t.Fatalf("overlay version stamp must be stripped; output: %q", out.String())
	}
	after, err := os.ReadFile(overlay)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(after), "version:") {
		t.Errorf("overlay version: survived:\n%s", after)
	}
	if !strings.Contains(string(after), "githubrunner:") {
		t.Errorf("overlay content damaged:\n%s", after)
	}
	// Second run: full no-op.
	out.Reset()
	changed, err = runMigrations(&MigrateContext{Dir: dir, HostDeployPath: overlay, Out: &out}, false)
	if err != nil {
		t.Fatal(err)
	}
	if changed {
		t.Errorf("second run must be a no-op, output: %q", out.String())
	}
}

// TestRunMigrations_StripsCandyManifestTopLevelStamp pins the fix for the remote-cache
// migration gap: the top-level `version:` stamp ALSO rides every CANDY manifest
// (candy/<name>/charly.yml) — not just the root charly.yml — and the migration must
// strip it, or an imported candy manifest fails the #NodeDoc gate ("node \"version\":
// #NodeDoc.version: conflicting values …"). Before the fix the root stamp was stripped
// but the candy manifest's top-level stamp survived.
func TestRunMigrations_StripsCandyManifestTopLevelStamp(t *testing.T) {
	dir := t.TempDir()
	candyDir := filepath.Join(dir, "candy", "mycandy")
	if err := os.MkdirAll(candyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "charly.yml"), []byte("discover:\n    - path: candy\n      recursive: true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(candyDir, "charly.yml")
	body := "version: 2026.240.1943\nmycandy:\n  candy:\n    description: d\n"
	if err := os.WriteFile(manifest, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	changed, err := runMigrations(&MigrateContext{Dir: dir, Out: &out}, false)
	if err != nil {
		t.Fatalf("runMigrations: %v", err)
	}
	if !changed {
		t.Fatalf("expected the candy manifest's top-level stamp to be stripped; output: %q", out.String())
	}
	after, _ := os.ReadFile(manifest)
	if strings.Contains(string(after), "version:") {
		t.Errorf("a candy top-level version: key survived:\n%s", after)
	}
	if !strings.Contains(string(after), "description: d") {
		t.Errorf("unrelated fields damaged:\n%s", after)
	}
}

// ---------------------------------------------------------------------------
// migration rollback backups — ONE gitignored location (never adjacent, never
// appearing in `git status` in ANY repo without a per-repo .gitignore)
// ---------------------------------------------------------------------------

// TestWriteMigrationBackup_WritesToGitignoredDir: the shared helper keys a
// rollback copy under <root>/.charly/backups/<relpath>.<ts>, idempotently
// installs the inner `.charly/.gitignore` containing `*`, and returns the path it
// wrote (so rollback is discoverable). No adjacent `.bak` is left beside the file.
func TestWriteMigrationBackup_WritesToGitignoredDir(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "candy", "widget", "charly.yml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	data := []byte("version: 2026.248.1030\ndescription: d\n")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}

	backup, err := writeMigrationBackup(root, path, data)
	if err != nil {
		t.Fatalf("writeMigrationBackup: %v", err)
	}
	wantPrefix := filepath.Join(root, migrationStateDir, "backups", "candy", "widget", "charly.yml") + "."
	if !strings.HasPrefix(backup, wantPrefix) {
		t.Errorf("backup %q is not under %q", backup, wantPrefix)
	}
	got, err := os.ReadFile(backup)
	if err != nil {
		t.Fatalf("reading backup: %v", err)
	}
	if !bytes.Equal(got, data) {
		t.Errorf("backup content mismatch:\n got %q\nwant %q", got, data)
	}

	gi, err := os.ReadFile(filepath.Join(root, migrationStateDir, ".gitignore"))
	if err != nil {
		t.Fatalf("reading .charly/.gitignore: %v", err)
	}
	if string(gi) != migrationGitignore {
		t.Errorf(".charly/.gitignore = %q, want %q", gi, migrationGitignore)
	}

	// No adjacent `.bak` beside the protected file.
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".bak") {
			t.Errorf("adjacent backup left beside the file: %s", e.Name())
		}
	}
}

// TestWriteMigrationBackup_IdempotentGitignore: a second call reuses the existing
// `.charly/.gitignore` verbatim and still keys a fresh (distinct) backup.
func TestWriteMigrationBackup_IdempotentGitignore(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "charly.yml")
	if err := os.WriteFile(path, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	first, err := writeMigrationBackup(root, path, []byte("x\n"))
	if err != nil {
		t.Fatalf("first: %v", err)
	}
	second, err := writeMigrationBackup(root, path, []byte("y\n"))
	if err != nil {
		t.Fatalf("second: %v", err)
	}
	if first == second {
		t.Errorf("two backups collided at the same path: %q", first)
	}
	gi, _ := os.ReadFile(filepath.Join(root, migrationStateDir, ".gitignore"))
	if string(gi) != migrationGitignore {
		t.Errorf(".gitignore = %q, want %q", gi, migrationGitignore)
	}
}

// TestWriteMigrationBackup_OutsideRootStaysInside: a path NOT under root (the
// per-host overlay at ~/.config/charly/charly.yml) is re-keyed under a synthetic
// `external/` prefix so it can never escape the backup tree via `..`.
func TestWriteMigrationBackup_OutsideRootStaysInside(t *testing.T) {
	root := t.TempDir()
	external := filepath.Join(t.TempDir(), "config", "charly.yml")
	if err := os.MkdirAll(filepath.Dir(external), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(external, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	backup, err := writeMigrationBackup(root, external, []byte("x\n"))
	if err != nil {
		t.Fatalf("writeMigrationBackup: %v", err)
	}
	backupRoot := filepath.Join(root, migrationStateDir, "backups")
	rel, err := filepath.Rel(backupRoot, backup)
	if err != nil {
		t.Fatalf("rel: %v", err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		t.Errorf("external backup escaped the backup root: %q", backup)
	}
	if !strings.HasPrefix(rel, "external"+string(filepath.Separator)) {
		t.Errorf("external backup not re-keyed under external/: %q", backup)
	}
}

// TestRunMigrations_BackupGitignored is the end-to-end proof: migrate a fixture
// with a `version:` key and assert (a) the file is rewritten, (b) NO adjacent
// `<file>.bak.<ts>` exists, (c) a backup exists under <root>/.charly/backups/,
// (d) <root>/.charly/.gitignore contains `*`, (e) after `git init` + `git add -A`
// `git status --porcelain` shows NOTHING under the `.charly/` tree, and the backup
// path is printed for rollback discoverability.
func TestRunMigrations_BackupGitignored(t *testing.T) {
	dir := t.TempDir()
	body := "" +
		"version: 2026.248.1030\n" +
		"discover: []\n" +
		"mycandy:\n" +
		"  candy:\n" +
		"    version: 2026.186.0100\n" +
		"    description: d\n"
	root := filepath.Join(dir, "charly.yml")
	if err := os.WriteFile(root, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	changed, err := runMigrations(&MigrateContext{Dir: dir, Out: &out}, false)
	if err != nil {
		t.Fatalf("runMigrations: %v", err)
	}

	// (a) the migrated file is rewritten (both the top-level and the entity stamp
	// are gone) while unrelated content survives.
	if !changed {
		t.Fatalf("expected a rewrite; output: %q", out.String())
	}
	after, err := os.ReadFile(root)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(after), "version:") {
		t.Errorf("a version: key survived:\n%s", after)
	}
	if !strings.Contains(string(after), "description: d") || !strings.Contains(string(after), "discover: []") {
		t.Errorf("unrelated fields damaged:\n%s", after)
	}

	// (b) NO `<file>.bak.<ts>` adjacent to any migrated file.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".bak") {
			t.Errorf("adjacent rollback artifact in the project root: %s", e.Name())
		}
	}

	// (c) at least one backup landed under <root>/.charly/backups/, carrying the
	// original content (discoverable rollback).
	backups := globBackups(t, filepath.Join(dir, migrationStateDir, "backups"))
	if len(backups) == 0 {
		t.Fatal("no backup written under .charly/backups/")
	}
	foundRoot, foundOriginal := false, false
	for _, b := range backups {
		rel, _ := filepath.Rel(filepath.Join(dir, migrationStateDir, "backups"), b)
		if strings.HasPrefix(rel, "charly.yml") {
			foundRoot = true
			got, _ := os.ReadFile(b)
			if strings.Contains(string(got), "version: 2026.248.1030") {
				foundOriginal = true
			}
		}
	}
	if !foundRoot {
		t.Errorf("no backup for the root charly.yml under .charly/backups/; got %v", backups)
	}
	if !foundOriginal {
		t.Errorf("no root backup carries the pre-migration content (version: 2026.248.1030); got %v", backups)
	}

	// (e-discoverability) the backup path is printed.
	if !strings.Contains(out.String(), "backup: ") {
		t.Errorf("backup path not printed for rollback discoverability; output: %q", out.String())
	}

	// (d) <root>/.charly/.gitignore contains `*`.
	giPath := filepath.Join(dir, migrationStateDir, ".gitignore")
	gi, err := os.ReadFile(giPath)
	if err != nil {
		t.Fatalf("reading %s: %v", giPath, err)
	}
	if !strings.Contains(string(gi), "*") {
		t.Errorf(".charly/.gitignore does not contain `*`: %q", gi)
	}

	// (e) after `git init` + `git add -A`, `git status --porcelain` shows NOTHING
	// for the `.charly/` tree — the backups are ignored with NO per-repo .gitignore.
	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git not available: %v", err)
	}
	git(t, dir, "init", "-q")
	git(t, dir, "add", "-A")
	porcelain := git(t, dir, "status", "--porcelain")
	for _, line := range strings.Split(strings.TrimRight(porcelain, "\n"), "\n") {
		if strings.Contains(line, migrationStateDir) {
			t.Errorf("git status shows the .charly/ tree: %q\nfull porcelain:\n%s", line, porcelain)
		}
	}
}

// TestRunMigrations_OverlayBackupGitignored: a full-mode migrate (which also
// rewrites the per-host overlay, a file that lives OUTSIDE the project root)
// writes the overlay's rollback copy under <root>/.charly/backups/external/, not
// adjacent to the overlay — still inside the one gitignored tree.
func TestRunMigrations_OverlayBackupGitignored(t *testing.T) {
	dir := writeRoot(t)
	overlayDir := t.TempDir()
	overlay := filepath.Join(overlayDir, "charly.yml")
	if err := os.WriteFile(overlay, []byte("version: 2026.248.1030\ngithubrunner:\n    pod:\n        image: x\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	changed, err := runMigrations(&MigrateContext{Dir: dir, HostDeployPath: overlay, Out: &out}, false)
	if err != nil {
		t.Fatalf("runMigrations: %v", err)
	}
	if !changed {
		t.Fatalf("expected the overlay stamp to be stripped; output: %q", out.String())
	}

	// No adjacent `<overlay>.bak.<ts>` in the overlay's own directory.
	entries, err := os.ReadDir(overlayDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".bak") {
			t.Errorf("adjacent rollback artifact beside the overlay: %s", e.Name())
		}
	}

	backups := globBackups(t, filepath.Join(dir, migrationStateDir, "backups"))
	found := false
	for _, b := range backups {
		rel, _ := filepath.Rel(filepath.Join(dir, migrationStateDir, "backups"), b)
		if strings.HasPrefix(rel, "external"+string(filepath.Separator)) {
			found = true
		}
	}
	if !found {
		t.Errorf("overlay backup not written under .charly/backups/external/; got %v", backups)
	}
}

// globBackups returns every regular file under root (recursively), sorted.
func globBackups(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			out = append(out, p)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking %s: %v", root, err)
	}
	sort.Strings(out)
	return out
}

// git runs a git command in dir and returns its stdout, failing on error.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t",
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %s: %v\nstderr: %s", strings.Join(args, " "), err, stderr.String())
	}
	return stdout.String()
}

// buildDocTransform is buildTransform's per-document transform for a step that needs no project
// context (a declarative step or a goHooks entry), so a test drives one document directly.
func buildDocTransform(m migration) (func(*yaml.Node) bool, error) {
	r, err := buildTransform(m, &MigrateContext{})
	return r.project, err
}
