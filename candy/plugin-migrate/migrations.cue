// migrations.cue — the declarative migration table: the ORDERED DATA the
// `charly migrate` engine interprets (embedded via //go:embed in engine.go).
// Each entry is validated at process start against #Migration (schema/migration.cue,
// beside this file in the plugin). Both the table DATA and the #Migration schema live
// HERE in candy/plugin-migrate, OUTSIDE the sdk schema, so neither enters the spec
// codegen / vocab concatenation — engine data + a plugin-only validation schema, not
// ingress.
//
// There is no schema version and no version stamp: the table is a plain ordered list,
// steps run in declaration order, and each step MUST be idempotent (a no-op when the
// old shape is absent). Add a future migration by appending ONE entry here. Common
// ops need zero new Go:
//
//   migrations: [
//     {name: "widget-rename",
//      ops: [{op: "rename_key", from: "widget", to: "gadget", scope: "any"}]},
//   ]
//
// A structural reshape the ops can't express sets `apply: "<hook>"` and registers
// one Go hook in goHooks. See /charly-build:migrate.
migrations: [
	{
		name:         "compact-node-form"
		touches_host: true
		apply:        "compactNodeForm"
	},
	{
		name: "strip-candy-libvirt-field"
		// candy-level libvirt: is a candy-body field, never authored on the
		// per-host deploy overlay — no touches_host needed.
		apply: "stripCandyLibvirtField"
	},
	{
		name: "strip-deploy-shell-overlay"
		// the deploy-scope shell: overlay is authorable on a per-host
		// charly.yml deploy entry too (as well as a project charly.yml) —
		// touches_host so the per-host config is swept as well.
		touches_host: true
		apply:        "stripDeployShellOverlay"
	},
	{
		name: "k8s-to-kubernetes"
		// the deploy substrate kind `k8s:` → `kubernetes:` (full naming cleanup) and the
		// inner deploy-knobs block `kubernetes:` → `deploy:` (the outer-node rename
		// collides with the inner block, so the inner block becomes `deploy:`).
		// op 1 renames every `k8s:` discriminator key (deploy nodes + cluster templates);
		// op 2 renames the inner deploy-knobs block, scoped by under_kind: "kubernetes" so
		// it only matches `kubernetes:` keys nested inside a `kubernetes:` entity, never
		// the outer node. Order matters: op 2 needs the `kubernetes` kind to scope under.
		ops: [
			{op: "rename_key", from: "k8s", to: "kubernetes", scope: "any"},
			{op: "rename_key", from: "kubernetes", to: "deploy", scope: "any", under_kind: "kubernetes"},
		]
	},
	{
		name: "remove-candy-localpkg"
		// the candy-body `localpkg:` map (the OS-tracked package install) is REMOVED —
		// replaced by the `packaging:` section (the nFPM cutover). A candy carrying the
		// old field is a hard schema violation, so migrate deletes it. Candy-body field,
		// never authored on the per-host deploy overlay — no touches_host needed.
		ops: [
			{op: "delete_key", key: "localpkg", scope: "any", under_kind: "candy"},
		]
	},
	{
		name: "install-template-to-phases"
		// the legacy top-level `#Format.install_template` / `#Builder.install_template`
		// fields (the (install, container) fallback) are REMOVED — their content
		// migrates into `format.<fmt>.phase.install.container` / the builder equivalent,
		// the phase: block's single source of truth (strict-cleanup cutover, Unit 3b).
		// The nested move can't be expressed as rename_key/move_key ops, so a Go
		// reshaper hook moves it. A project charly.yml carrying
		// the old field is a hard schema violation; the embedded build vocabulary is
		// migrated in-tree — no touches_host (the format/builder vocab is a project
		// charly.yml section, never a per-host deploy-overlay field).
		apply: "installTemplateToPhases"
	},
	{
		name: "reshape-graphics-gl"
		// vm `libvirt.devices.graphics[].gl` changes SHAPE: the bare scalar (`gl: "yes"`,
		// which could only ever reach spice's enable= attribute) becomes
		// #LibvirtGraphicsGL{enable?, render_node?}, so that rendernode= — the attribute
		// that points virtio-gpu at a specific host DRM node — is expressible at all
		// (the GPU-configuration-surface cutover).
		//
		// None of the four ops can do this: they rename keys and rewrite scalar VALUES,
		// but cannot replace a scalar node with a MAPPING node — and the field sits inside
		// a LIST element (graphics is a sequence), which under_kind scoping cannot address
		// on its own. So a Go reshaper hook does it.
		//
		// A vm-kind entity's libvirt: block is a project charly.yml / vm.yml section, never
		// a per-host deploy-overlay field — no touches_host.
		apply: "reshapeGraphicsGL"
	},
	{
		name: "record-field-to-instrument"
		// the deploy-level whole-run recording wrap `record:` field (the G5 bed-level
		// recording) is HARVESTED into the instrument: entry of the new capture model
		// (Cutover A): record_name becomes the instrument id, the remaining recording
		// fields pass through into the record verb input (method: session), and the
		// runner owns the session lifecycle. A record: carrying method: is a plan-step
		// verb sugar, never converted. Deploy-node field, never a per-host deploy-overlay
		// key — no touches_host.
		apply: "recordFieldToInstrument"
	},
	{
		name: "unroll-group-deploy"
		// the targetless deploy kind `group:` (C2-group) is REMOVED from #ResourceKind
		// (spec #105, the Cutover C task 1 contract half) — the member-tree bed shape
		// makes its dual representation forbidden at R10. This step rewrites the
		// authored shape to the post-migrate spelling: the FIRST member becomes the
		// deploy primary (the entity keeps its name and gains the member's substrate
		// discriminator; the member key is consumed), the group scalars
		// (disposable/lifecycle/description/iterate) MOVE onto that primary's kind
		// body (the member's own keys win on collision), the REMAINING members stay
		// deploy-level siblings, and nested groups rewrite recursively (post-order).
		// A degenerate group (no promotable member) is left for the load-time gate to
		// name. None of the four key-transform ops can replace two sibling keys with
		// one promoted pair, so a Go reshaper hook does it. Deploy-node surface, never
		// a per-host deploy-overlay field — no touches_host.
		apply: "unrollGroupDeploy"
	},
	{
		name: "deploy-cpu-spelling"
		// the deploy node's per-deploy VM-shape override CPU field is renamed from the
		// outlier `cpus:` (plural) to `cpu:`, matching #Vm (the template it overrides)
		// and #VmVariant. The field was DEAD until this cutover's plugin-vm reader
		// landed, so nothing authored has live meaning to preserve — the rename is for
		// wire-surface correctness.
		//
		// WHY NOT the declarative `rename_key` op: scoped `under_kind: vm` it would also
		// rewrite the LIVE `security:` block's own `cpus:` (a string CPU quota — a
		// different field with a different type) nested inside the same vm body, because
		// the op-walker's under_kind matches every mapping nested WITHIN the entity, not
		// just the kind body's direct children. A short key word cannot be scoped by
		// under_kind alone; the reshaper targets the exact direct-child position (the
		// reshapeGraphicsGL precedent). Deploy-node field, authorable on the per-host
		// deploy overlay too — touches_host.
		touches_host: true
		apply:        "reshapeDeployCPU"
	},
	{
		name: "rekey-legacy-vm-overlay"
		// the per-host overlay's legacy `vm:<VmDomainIdentity>` deploy keys are a
		// REMOVED convention, and `charly migrate` is the ONE and ONLY place that
		// handles it. For each `^vm:` key: DROP it when a dotted sibling already
		// carries the same domain identity under the new spelling (no information
		// lost), else HARD-ERROR — the lossy key cannot be reversed back to a
		// deploy identity. The step operates on the overlay's top-level `deploy:`
		// mapping only; a project charly.yml carries no such mapping, so the
		// generic project-file sweep is a no-op. touches_host so the per-host
		// overlay is swept.
		touches_host: true
		apply:        "rekeyLegacyVMOverlay"
	},
	{
		name: "pipeline-lobster-syntax"
		// the legacy `kind: pipeline` STAGE grammar becomes the lobster-syntax step
		// grammar: `stages:` → `steps:`, `kind: command` → a `run:` step (dropping
		// the dead `expect_exit:`), every other kind → a `plan: [{<kind>: {…}}]`
		// verb step (carrying every remaining field verbatim, incl. `redo:`),
		// `skip_when: X` → `when: !(X)`, the required `description:` is added, every
		// top-level knob (`repo`/`skills`/`media`/`report`/…) consolidates into
		// `config:` (with `concurrency: {lanes: N}` flattened to `config: {lanes: N}`),
		// each lifted verb body receives a COPY of every entity-level knob that verb
		// reads (agent: skills/llm/repo, probe+media: media, generate+emit: report;
		// ade/gate read none), so the lifted verb stays self-contained on a plan with
		// no pipeline config — a stage-local value always wins over the entity's,
		// `args:` declares `pr` when `$pr` is referenced, and every ref is rewritten
		// (`$pr`→`${pr}`, `$env.N`→`${env.N}`, `@id.out`→`$id.json.out`; `@github`
		// candy refs left byte-identical). The body is reshaped ONLY when it still
		// carries `stages:`, so a second run is a no-op (idempotent). A pipeline
		// entity is never authored on the per-host deploy overlay — no touches_host.
		apply: "reshapePipelineLobster"
	},
	{
		name: "retire-empty-group-node"
		// the BARREN `group:` node — a residual group with NO member to promote —
		// has no post-cutover spelling at all: `unroll-group-deploy` above promotes
		// the first member into the primary kind, so an empty group is left for the
		// load-time gate, and that gate can never clear it (the node carries no kind
		// discriminator, so the document hard-fails and the message tells the reader
		// to run `charly migrate` — the command that just walked past it). A per-host
		// overlay carrying one leftover node is therefore UNLOADABLE, and because the
		// overlay is read for every `kind: vm` command, every VM bed on that host is
		// unbootable (charly#827). This step RETIRES the node: a mapping ENTRY whose
		// value has a mapping-valued `group:` key and no other mapping-valued child is
		// removed from its parent. Narrow on purpose — a group whose first member
		// merely lacks a kind word, and any node with some other unknown key, are left
		// exactly as before, so the hook never guesses and never drops authored content.
		// None of the four key-transform ops can express a predicate-keyed entry
		// deletion (the entry NAME is authored, not derivable), so a Go reshaper hook
		// does it. touches_host: the residual node the field report names lives in the
		// per-host overlay, which is swept only for a host-touching step.
		touches_host: true
		apply:        "retireEmptyGroupNode"
	},
	{
		name: "podman-jobs-to-stage-parallelism"
		// the build-speed INNER parallelism knob was NAMED for the engine it was handed
		// to (`podman build --jobs N`). With ONE image builder there is no second engine
		// left to name — but the knob itself SURVIVES, because it does real work: it
		// bounds the STAGES of a single build, while the OUTER `jobs:` keeps its own name
		// and bounds images per DAG level. So this is a rename, never a fold into `jobs:`
		// and never a deletion. Its schema half landed in `spec`: the CLOSED def no longer
		// declares `podman_jobs`, so an authored config still carrying it fails to load
		// and the diagnostic points the reader at `charly migrate` — which is this step.
		// Two ops, not one: the walker matches a key EXACTLY, so `podman_jobs` never
		// matches `podman_jobs_cap` (the same reason `k8s-to-kubernetes` above needs two).
		// scope: any — both keys are authored INSIDE the `defaults:` block, so a
		// root-scoped op would never see them.
		// NOT touches_host: the per-host overlay (~/.config/charly/charly.yml) is a
		// RuntimeConfig — engine / run_mode / bind_address / storage / secret_backend /
		// vm / vnc — and carries no build defaults at all, so no overlay can hold these
		// keys. Marking the step host-touching would not sweep anything extra; it would
		// only make remote-cache auto-migration SKIP it and leave every cached project
		// document carrying the retired name.
		ops: [
			{op: "rename_key", from: "podman_jobs", to: "stage_parallelism", scope: "any"},
			{op: "rename_key", from: "podman_jobs_cap", to: "stage_parallelism_cap", scope: "any"},
		]
	},
	{
		name: "engine-word-containerd"
		// THE PROJECT ENGINE WORD. spec#266 deleted `nerdctl` from #EngineName — the
		// CLOSED vocabulary is now podman | docker | containerd — and #EngineBinaries
		// maps the WORD containerd to the CLI binary `nerdctl`. The project surface
		// authors `engine:` as a SCALAR #EngineName on #Deploy / #Candy / #Kindcluster,
		// so ONE remap_scalar covers every occurrence at any depth (deploy nodes,
		// candy bodies, cluster templates). A scalar remap can never touch the HOST
		// runtime config's mapping form `engine: {run: …}` — that is the next step.
		//
		// NOT touches_host: this step rewrites PROJECT keys only. Marking it
		// host-touching would make remote-cache auto-migration SKIP it and leave every
		// cached project document carrying the retired word, while sweeping nothing
		// extra on the overlay (a scalar op cannot match a mapping value).
		ops: [
			{op: "remap_scalar", key: "engine", from: "nerdctl", to: "containerd"},
		]
	},
	{
		name: "engine-run-word-containerd"
		// THE HOST ENGINE WORD lives in the per-host RUNTIME CONFIG
		// (~/.config/charly/config.yml, hostenv.RuntimeConfig), NOT in the deploy overlay
		// (~/.config/charly/charly.yml, spec.DeployConfig — it has no engine field), so
		// this step selects that surface with host_config: "runtime_config". Its authored
		// shape is a MAPPING — `engine: {run: nerdctl, rootful: …}` (hostenv.EngineConfig)
		// — so the remap names its parent: only a `run:` that is a direct child of an
		// `engine:` mapping is rewritten, never an unrelated scalar spelling the old word.
		// touches_host so full mode sweeps it and remote-cache auto-migration skips it
		// (host state is never the cache's to mutate).
		touches_host: true
		host_config:  "runtime_config"
		ops: [
			{op: "remap_scalar", parent: "engine", key: "run", from: "nerdctl", to: "containerd"},
		]
	},
	{
		name: "aur-not-a-build-format"
		// AUR IS A BUILDER, NOT A BUILD FORMAT (opencharly/sdk#608). spec dropped `aur` from
		// _buildFormat: a box's `build:` lists OS package formats only, and the aur builder runs
		// for any image whose tag chain selects a candy's `distro.<tag>.aur` declaration, routed
		// by `builder: aur: <box>`. `build: [pac, aur]` was the opt-in whose absence silently
		// dropped every declared aur package; it is now refused by the schema, so it is removed
		// here. remove_list_value is scoped by VALUE, so a run step's `build: all` verb is never
		// touched, and a list left empty (or a bare `build: aur`) loses the key, falling back to
		// the default formats.
		ops: [
			{op: "remove_list_value", key: "build", value: "aur"},
		]
	},
	{
		name: "git-submodules-mode-ff"
		// THE PIN ADVANCE'S MODE `bump` → `ff` (opencharly/opencharly#1347,
		// opencharly/plugin-task#69). The verb now only fast-forwards and the retired word
		// is refused by its schema. The rewrite names its parent: only a `mode:` that is a
		// DIRECT child of a `git-submodules:` mapping is rewritten, never an unrelated scalar
		// that happens to spell the retired word. Tasks are project-level, so there is no
		// touches_host half.
		ops: [
			{op: "remap_scalar", parent: "git-submodules", key: "mode", from: "bump", to: "ff"},
		]
	},
	{
		name: "deploy-volume-path-removed"
		// THE LOCAL PLACEMENT NO LONGER CARRIES A CONTAINER PATH (DESIGN D-VOL-2, the
		// volume-sharing cutover): a volume's path is the LAYER's (`volume: {path,
		// sharing}`, D-VOL-1), and the local `volume:` entry only places a declared
		// volume (`type` + `host`). spec.#DeployVolume dropped `path`, so an authored
		// local path: is a closed-schema load failure and must be dropped here. A
		// document-wide `delete_key path` would strip a CANDY's layer path, the
		// authoritative container path this cutover moves TO, and an op's `parent` reaches
		// one named parent's direct children, not the items of a `volume:` list under four
		// substrate keys — so the exact path is a Go hook's job.
		// touches_host: the local document's deploy entries are where a placement lives
		// (opencharly/opencharly#1390: an operator overlay kept its retired `path:` and stopped
		// loading, because this step never reached it).
		touches_host: true
		apply:        "stripDeployVolumePath"
	},
	{
		name: "publish-endpoints"
		// A BOX'S PORTS ARE ITS ENDPOINTS, PUBLISHED BY NAME (DESIGN D-PUB-1..4, D-CAP-8,
		// D-DOC-4). A candy's `port:` list becomes `provide.endpoint`; a vm's host-bound
		// `ssh.port` / `ssh.port_auto` and a deployment's realized `resolved_port` are
		// dropped (the ssh port is the derived `ssh` publication, and a realized value lives
		// in state). The candy key `port` is also a check verb's and an endpoint's own
		// field, so a document-wide op cannot scope it: a Go hook. touches_host: the local
		// document carries `resolved_port`.
		touches_host: true
		apply:        "reshapePublishEndpoints"
	},
	{
		name: "packaging-variant-shape"
		// A PACKAGING SECTION TAKES DESIGN'S VARIANT SHAPE (opencharly/spec#485, DESIGN
		// D-CANDY-6, D-DEF-4, D-NAME-1). `variants`/`plugins` become `variant`/`plugin`,
		// `formats.<fmt>.depends` moves to `depend.<deb|rpm|pac|apk>`, `default_variant` is
		// dropped and the default variant is keyed by the packaging `name`. The format
		// re-keying (archlinux → pac) and the default re-keying are structural, so a Go
		// hook. Project-only: no per-host document carries a packaging section. This step
		// is what lets a PINNED pre-cutover candy (e.g. layer-charly@v2026.328.0806) load
		// through the remote-cache auto-migration.
		apply: "reshapePackagingVariant"
	},
	{
		name: "defaults-to-local-section"
		// THE BUILD AND OPERATIONS TUNABLES ARE THE MACHINE'S (DESIGN D-DEF-1, D-DOC-2, D-STORE-2,
		// D-STORE-15, D-STORE-16). The repository-wide `defaults:` block is retired; its jobs,
		// stage_parallelism(_cap), context_ignore, cache, buildkit, keep_images and keep_check_runs
		// leave every project document and land in the LOCAL document's `section.build` /
		// `section.operations` under their new names (concurrency, action_concurrency with 0 → auto,
		// action_concurrency_limit, context_ignore, cache with gha → ci, daemon, retention.image,
		// retention.check_run); an authored local value wins. `defaults.readiness` has no home
		// (opencharly/spec#504) and fails this step loudly. touches_host: the write lands in the
		// local document, so a remote-cache run (project-only) only drops another repository's
		// tunables from the cache and never writes this host's. The value moves from one document to
		// another, so it is a project hook (reshape_defaults_homes.go).
		touches_host: true
		apply:        "defaultsToLocalSection"
	},
	{
		name: "defaults-to-default-and-boxes"
		// A BOX'S OWN FIELDS ARE NEVER DEFAULTED (DESIGN D-DEF-2, D-CANDY-10). `defaults.registry`
		// becomes the document's `default.image_registry`; every box field the retired resolver
		// read from `defaults:` is written onto exactly the boxes whose resolved value would
		// otherwise change (build and distro where the box and its base chain carry none, a tag or
		// uid only when it is not the fallback, merge wherever absent, builder per key, user always),
		// and the block is removed. A box in box/x/charly.yml takes its defaults from the root
		// charly.yml, so it is a project hook (reshape_defaults_homes.go). Project-only: the local
		// document's own `defaults:` holds tunables alone, which the step above moved.
		apply: "defaultsToDefaultAndBoxes"
	},
	{
		name: "env-default-to-env-use"
		// A TEMPLATE'S ENV DEFAULT IS AN ENV USE'S `default` (DESIGN D-DEF-1, spec #EnvUse). A pod
		// template's `env_default: {K: V}` becomes `env: {K: {default: V}}`; an authored `env:` entry
		// for the same name wins. The scalar becomes a mapping inside a sibling key, which the
		// declarative ops cannot express: a Go hook. Project-only: templates live in projects.
		apply: "envDefaultToEnvUse"
	},
	{
		name: "default-word-retired"
		// `default` IS NOT A VALUE (DESIGN D-DEF-1: an absent field is its default). A desktop
		// window's `placement: default` loses the key, so the compositor places the window — what
		// the word meant. touches_host: a deploy's placement can live in the local document.
		touches_host: true
		ops: [{op: "remove_list_value", key: "placement", value: "default"}]
	},
	{
		name: "class-hint-retired"
		// A STORAGE CLAIM HAS NO CLASS HINT (DESIGN.cue #Placement.storage / #ClusterStorage): the
		// provisioner is the workload's `placement.storage`, else the cluster's `storage.name`. An
		// authored key is dropped, so a document that carried one still migrates. touches_host: a
		// deploy's storage can live in the local document.
		touches_host: true
		ops: [{op: "delete_key", key: "class_hint", scope: "any"}]
	},
	{
		name: "git-cache-head-branch"
		// GIT'S DEFAULT BRANCH IS A REPOSITORY'S HEAD BRANCH (DESIGN D-DEF-1, D-NAME-3). The local
		// document's git metadata cache renames `cache.git.default_branches` to `head_branch`.
		// touches_host: the cache lives in the local document only.
		touches_host: true
		ops: [{op: "rename_key", from: "default_branches", to: "head_branch"}]
	},
	{
		name: "placement-pull-policy-words"
		// A PLACEMENT'S PULL POLICY IS A CONTRACT WORD (DESIGN D-NAME-2/3, spec `_pullPolicy`):
		// `always | if_missing | never`, each word's `native` row holding Kubernetes' own name. An
		// authored `pull_policy: Always | IfNotPresent | Never` directly under `placement:` becomes
		// the word. Only that parent is rewritten: a kubevirt `source.pull_policy` and a firecracker
		// runner's `image_pull_policy` keep their own word sets, Kubernetes' native names.
		// touches_host: the local document's `default: {placement: …}` carries one too.
		touches_host: true
		ops: [
			{op: "remap_scalar", parent: "placement", key: "pull_policy", from: "Always", to: "always"},
			{op: "remap_scalar", parent: "placement", key: "pull_policy", from: "IfNotPresent", to: "if_missing"},
			{op: "remap_scalar", parent: "placement", key: "pull_policy", from: "Never", to: "never"},
		]
	},
	{
		name: "candy-volume-to-mount"
		// A CANDY DECLARES MOUNT POINTS, NOT VOLUMES (DESIGN D-VOL-1, D-VOL-2, D-SCH-7). A candy's
		// `volume:` list of `{name, path, sharing}` becomes its `mount:` map keyed by the name, each
		// entry its guest `path` (`$HOME/…` written `~/…`); `sharing: shared` becomes the candy's
		// default mount naming a top-level volume of the same name, and any other sharing is
		// dropped. A deployment's own `volume:` list is not a candy's, so only the direct child of
		// a `candy:` body is rewritten: a Go hook. Project-only: the local document declares no
		// candy. This step is what lets a PINNED pre-cutover candy load through the remote-cache
		// auto-migration.
		apply: "reshapeCandyVolumeMount"
	},
	{
		name: "shared-mount-lease"
		// A SHARED STORE KEEPS ITS LEASE AND ITS SCOPE (DESIGN D-VOL-6, §17.8). A candy may carry
		// a lease-less mount point with a default mount naming the store after the bare key, which
		// the `exclusive` default turns into a single-writer store shared by every candy with that
		// key. This step gives such a point `lease: shared` and names the store `<candy>-<key>`. A
		// Go hook: it matches that exact shape (a default name equal to its key, over a point with
		// no lease), and leaves an author's own name or lease alone.
		// Project-only: the local document declares no candy.
		apply: "reshapeSharedMountLease"
	},
	{
		name: "publish-entry-default"
		// A DEPLOYMENT PUBLISHES THE ENTRIES IN ITS RESOLVED `publish:` MAP. The explicit form of
		// "publish every provided endpoint" is the entry default `publish: {default: {}}`
		// (D-DEF-6, D-PUB-1), which charly's linker expands over the declared endpoints. This step
		// writes that default ON EACH pod/vm DEPLOYMENT that has no publish source of its own: no
		// `publish:`, no `port:` pin, and no `default.publish` on the document, its same-document
		// origin box, its base chain, or the candies it composes. It is per deployment, not on the
		// box's `default:`: the condition is the deployment's own resolved map being empty, and a
		// box default would also expand over a sibling that authored explicit entries
		// (over-publishing it). A Go hook: the per-deployment conditional and the composition walk
		// are structural. Project-only: the authored `publish:` is in the project, and the per-host
		// overlay's entries are charly-written state.
		apply: "writePublishEntryDefault"
	},
	{
		name: "mount-entry-default"
		// A DEPLOYMENT MOUNTS THE VOLUMES IN ITS RESOLVED `mount:` MAP. The explicit form of
		// "mount every declared mount point" is the entry default `mount: {default: {}}`
		// (D-DEF-6, D-VOL-2), which charly's linker expands over the mount points the composed
		// candies declare (D-VOL-1). This step writes that default ON EACH pod/vm DEPLOYMENT whose
		// composed box chain declares at least one mount point and whose mount map carries no
		// entry default from any step: its own `mount.default`, the document's `default.mount`,
		// or a same-document origin's `candy.default.mount`. It is per deployment, not on the
		// box's `default:`: a box default would also expand over a sibling that names its own
		// entries. A Go hook: the per-deployment conditional and the composition walk are
		// structural. Project-only: the authored `mount:` is in the project, and the per-host
		// overlay's entries are charly-written state.
		apply: "writeMountEntryDefault"
	},
	{
		name:         "adopt-deployed-volumes"
		touches_host: true
		// A DEPLOYMENT KEEPS THE NAMED VOLUMES ITS DEPLOYED UNIT ALREADY MOUNTS (DESIGN D-VOL-3,
		// D-VOL-2). A volume's realized name is its node's foreign name, so a deployment mounting
		// through `mount:` realizes `charly-<deployment>--<key>` where the unit mounts
		// `charly-<deployment>-<key>`: the first start would mount an empty volume and orphan the
		// data. A mount names its volume, so this step writes `mount.<key>.name` (and the guest
		// `path:` the unit records) into the pod deployment the PER-HOST document holds: the old
		// name exists on this host only, and nothing moves. The key is what follows the unit's own
		// container name, which the engine's volume list cannot give. A Go project hook: it reads
		// the units and the project's deployments before it rewrites the per-host document. A
		// shared volume, a bind source, a unit whose deployment the per-host document does not
		// hold as a pod (an instance's, another project's, one only the project declares) and a
		// key the deployment's `volume:` list names are left alone and printed.
		apply: "adoptDeployedVolumes"
	},
	{
		name:         "deploy-volume-list-to-mount"
		touches_host: true
		// A PER-HOST VOLUME LIST BECOMES THE ENTRY'S MOUNT MAP (DESIGN D-VOL-2), EACH STORE KEPT. A
		// candy in the `mount:` shape writes no label volume, so the resolver refuses every item of
		// the list the placement flags wrote. This step writes each item as `mount.<name>`: a `bind`
		// keeps its `host`, or the directory its unit mounts or its default directory that exists,
		// written against `volumes_path`; an engine volume keeps its name, in the adopted form the
		// next step gives a node, or with its own node for a shared name. An `encrypted` item stays
		// in the list, because an encrypted mount does not take its store from `host`. A Go project hook: it
		// reads the runtime settings and the units, and rewrites the per-host document only.
		apply: "deployVolumeListToMount"
	},
	{
		name:         "place-adopted-volumes"
		touches_host: true
		// AN ADOPTED VOLUME NAME HAS ITS NODE (DESIGN D-VOL-2, D-VOL-3). A name with no written
		// `volume` node takes the default backing, `bind`, so a deployment naming its engine volume
		// would mount an empty directory beside its data. This step writes
		// `<deployment>-<key>: {volume: {description: …, type: volume}}` into the PER-HOST document for every mount
		// of a pod deployment there that names `<deployment>-<key>`, places nothing itself and has no
		// node yet: the form the adoption step writes, in a document it rewrote in this run or before.
		apply: "placeAdoptedVolumes"
	},
	{
		name: "port-relay-to-service"
		// A RELAY IS A SERVICE OF THE CANDY. A candy's `port_relay:` list becomes one `service:` entry
		// per port running `relay-wrapper <port>` from the socat candy. A Go hook: the value moves from
		// one list into entries of another. A candy document field only, so the per-host document holds
		// none.
		apply: "portRelayToService"
	},
	{
		name:         "plugin-key-to-word"
		touches_host: true
		// A `PLUGIN:` ENTRY IS KEYED BY THE PLUGIN'S WORD (DESIGN D-PLUG-4, D-PLUG-1). An entry keyed by
		// its repository's whole name (`plugin-vm: {repo: opencharly/plugin-vm, …}`) is re-keyed to the
		// word its `repo` names (`vm:`), its value and digest untouched. A Go hook: the new key comes
		// from the entry's `repo` field, which `rename_key` cannot read. The local document declares a
		// project-less `plugin:` list too (D-PLUG-5), so the step also rewrites the per-host document.
		apply: "pluginKeyToWord"
	},
	{
		name: "service-list-to-map"
		// A CANDY'S SERVICES ARE ONE MAP KEYED BY NAME (D-SCH-1: the shape is defined once, in
		// CUE; `#Content.service` is `{[#Name]: #Service}`). A document that writes the list form
		// is converted: each entry is keyed by its `name`, a packaged unit and its exec twin become
		// one entry, the fields `#Service` does not carry are dropped, and every `%(ENV_NAME)s`
		// becomes `$NAME` (D-CANDY-3: a service string is init-neutral). Four cases are refused
		// rather than guessed: a `distro:`-filtered entry, whose per-`os` home is `os_override`
		// with the whole `#Content` (§16.1); a home-relative `working_directory`, which is not an
		// #AbsPath; `enable: false` or `auto_start: false`, a service the candy declares but does
		// not enable; and a `%(…)s` specifier that is not an environment token, which has no shell
		// form here. A Go hook: the list→map splice is structural, and no declarative op replaces
		// a sequence node with a mapping. Project-only: `service:` is authored in a candy, never
		// on the per-host overlay.
		apply: "reshapeServiceListToMap"
	},
	{
		name: "packaging-plugin-words"
		// A PACKAGING VARIANT NAMES ITS PLUGINS BY WORD (DESIGN D-CANDY-6, D-PLUG-1, D-PLUG-4).
		// A variant's `plugin:` and `depend:` lists name a plugin by its word (`doctor`,
		// `refs`), and the `plugin-<word>` file is derived from that word, so the list never
		// carries the prefix. This step strips a leading `plugin-` from every scalar entry of
		// those two lists under `packaging: {variant: {<v>: {plugin, depend}}}`. The
		// packaging-level `depend:` — a per-format map of OS package names, not a plugin list —
		// and every other field are left alone, and an entry already in the word form is
		// untouched. A Go hook: every declarative op rewrites one fixed VALUE at a key, and this
		// rewrites every entry of a list by prefix. Project-only: `packaging:` is a candy field,
		// and the per-host document declares no candy. The packaging-variant-shape step produces
		// the `variant`/`plugin` shape this step rewrites.
		apply: "reshapePackagingWords"
	},
	{
		name:         "need-use-nesting-mount"
		touches_host: true
		// THE `need:`/`use:` CAPABILITY ROWS `nesting` AND `mount` (D-HW-7, D-NEST-1, D-VOL-2).
		// `nesting.userns` moves to `isolation.userns`, the same boundary under the isolation
		// row (an existing `isolation:` entry keeps its words); `nesting.container` and
		// `nesting.vm` are dropped, because tree position says what a deployment is nested in
		// (D-NEST-1). A `mount` entry is REFUSED with a message naming the node and its mount
		// points: a deployment mounts through its `mount:` map, whose volume backing the host/path
		// entry does not name. A Go hook: the rows move across parent maps, drop words and refuse
		// one row with a message, which the declarative ops cannot express. Both the project
		// documents and the per-host overlay can carry a deployment's `need:`.
		apply: "reshapeNeedUseRows"
	},
]
