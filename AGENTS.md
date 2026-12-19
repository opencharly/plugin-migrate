# AGENTS.md — plugin-migrate

Standalone plugin repo owning the config-schema migration engine
(`subcommand:migrate`). The plugin is a Go module at the repository root (module
path `github.com/opencharly/plugin-migrate`), and its candy is the root
`charly.yml`'s `plugin-migrate:` entry (DESIGN §4.1); the same file declares the
`check-migrate-local` R10 witness bed.

Canonical files:

- `charly.yml` — the root manifest: the `plugin-migrate:` candy (`module:`,
  `provide:`, `step:`) + the `check-migrate-local` disposable R10 bed.
- The Go source at the root: `plugin.go`, `run.go`, `command.go`,
  `engine.go` (op-walker + file drivers), `context.go`, `reshape_*.go`,
  `migrations.cue` (the migration data), `schema/migrate.cue`,
  `schema/migration.cue`, `cmd/serve/main.go`, and `layout_test.go` (pins the
  root layout).
- `.github/workflows/tag-on-merge.yml` — the CalVer tag at every merge commit.
- `README.md` — user overview only; never agent guidance.

## Load these skills first (R0)

- `/charly-internals:plugin` — the plugin authoring reference: the plugin
  candy's `module:` and `provide:`, the `subcommand` role, the per-plugin
  CUE-schema contract.
- `/charly-build:migrate` — the `charly migrate` reference, the plugin's
  user-facing surface. Load before changing a transform or the CLI.
- `/charly-internals:go` — SDD, the schema → generated-code pipeline, and
  `charly task cue-gen`.
- `/charly-internals:git-workflow` — before any git/PR action.

## Build / validate / test

- `go build ./...` at the repo root — compile the plugin module.
- `go test ./...` at the repo root — the plugin's Go tests (the
  declarative transform ops, `engine_test.go`, the schema-serve seam, the terminal
  `Run` row in `run_test.go`, the root layout in `layout_test.go`).
- `gopls check -severity=hint $(go list -f '{{.Dir}}/*.go' ./...)` in
  the repo root — the analyzer pass (`unusedparams`, `nilness`, …);
  `go build` and `go test` run no analyzer, so a diagnostic is invisible to this
  gate without it, and `unusedparams` reports at hint severity, which `gopls
  check` prints only with `-severity=hint`.
- `charly box validate` at the repo root — the structural check (the plugin
  candy, its `provide:`, CUE schema).
- The merge gate is the **org-wide** `charly/pr-validator` (required check
  `validate / validate`, defined in `opencharly/.github`); this repo has **no**
  per-repo candy gate.
- The live R10 witness is `charly check run check-migrate-local` (declared in
  the root `charly.yml`).

## Modify this repo

- Keep the plugin at the repository root: one plugin candy and one Go module
  (DESIGN §4.1); `layout_test.go` fails when a nested candy returns.
- Edit the `plugin-migrate:` candy entity, the Go source, the `migrations.cue`
  data, and the `schema/*.cue` **together** — the SDK `#Migration` shape is the
  single source for the migration data.
- Every new transform ships its `reshape_*_test.go` unit.

## Landing

Load `/charly-internals:git-workflow` before any git/PR action; it owns the
landing mechanics. The authoritative rulebook is the umbrella `AGENTS.md` in
`opencharly/opencharly` and `charly/AGENTS.md` in the charly repo.
