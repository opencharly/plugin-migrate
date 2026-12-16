package migrate

// context.go — the migration runtime context. The declarative engine + op-walker + file-walk
// drivers are engine.go; the CLI grammar that builds a context and runs the engine is command.go
// (runMigrateCLI), the command-mode entrypoint CliMain calls, and the shared engine invocation
// helper is command.go's runMigrate (called by both the CLI and the Run row in run.go).

import "io"

// MigrateContext is the migration runtime context: the project dir, the two per-host
// files, the flags, and the progress writer.
type MigrateContext struct {
	Dir             string    // project directory (holds charly.yml)
	HostDeployPath  string    // per-host deploy overlay (~/.config/charly/charly.yml, spec.DeployConfig); empty in project-only mode
	HostRuntimePath string    // per-host runtime config (~/.config/charly/config.yml, hostenv.RuntimeConfig); empty in project-only mode
	HostUnitsDir    string    // the host's quadlet directory (spec.QuadletDir); empty in project-only mode
	DryRun          bool      // print changes without touching the filesystem
	Out             io.Writer // progress (os.Stderr for `charly migrate`, io.Discard for the remote-cache auto-migration)
}
