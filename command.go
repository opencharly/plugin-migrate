package migrate

import (
	"fmt"
	"io"
	"os"

	"github.com/alecthomas/kong"

	"github.com/opencharly/sdk"
	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/spec/hostenv"
	"github.com/opencharly/spec/spec"
)

// command.go — the `charly migrate` CLI grammar this plugin owns. runMigrateCLI is the
// command-mode entrypoint (CliMain): the compiled-in host dispatch and the fork/exec
// cmd/serve lane both call it, covering the operator path AND the refs.go remote-cache
// auto-migration. The Run row and the CLI share runMigrate: one engine invocation path.
// It is a single idempotent, shape-driven reshape pass over an opencharly config: there
// is no schema version and no version stamp — every migration step runs in declaration
// order (a no-op when the old shape is absent), and any leftover `version:` key is
// stripped.

// MigrateCmd is the `charly migrate` flag set.
type MigrateCmd struct {
	DryRun      bool   `name:"dry-run" help:"Print every change migrate would make without touching the filesystem"`
	ProjectOnly bool   `name:"project-only" help:"Migrate only the project dir, skipping both per-host files (the remote-cache auto-migration path)"`
	Quiet       bool   `name:"quiet" help:"Suppress progress output (the auto-migration path)"`
	Dir         string `name:"dir" help:"Project directory holding charly.yml (default: the current working directory)"`
}

// MigrateConfig is the Go twin of #MigrateConfig: the argument definition of
// subcommand:migrate, held in DESIGN's #RunInput.config.
type MigrateConfig struct {
	DryRun      bool   `json:"dry_run"`
	ProjectOnly bool   `json:"project_only"`
	Quiet       bool   `json:"quiet"`
	Dir         string `json:"dir"`
}

// runMigrateCLI parses args, builds the MigrateConfig, and runs the engine. Returns the
// engine error so the caller (Invoke or CliMain) can propagate a non-zero exit.
func runMigrateCLI(args []string) error {
	var cmd MigrateCmd
	done, err := sdk.ParseInProcCLI("migrate", &cmd, args,
		kong.Description("Idempotently reshape an opencharly config to the current format (single shape-driven chain — no sub-verbs, no schema version)"))
	if err != nil || done {
		return err
	}

	return runMigrate(MigrateConfig(cmd), os.Stderr)
}

// runMigrate is the ONE engine invocation path shared by the CLI and the Run row. output
// receives progress and the dry-run trailer (the Run row maps it to stderr terminal
// chunks; the CLI writes os.Stderr).
func runMigrate(cfg MigrateConfig, output io.Writer) error {
	dir := cfg.Dir
	var err error
	if dir == "" {
		if dir, err = os.Getwd(); err != nil {
			return err
		}
	}
	out := output
	if cfg.Quiet {
		out = io.Discard
	}
	// project-only skips every per-host file entirely (never resolves their paths); full
	// mode resolves BOTH so an operator `charly migrate` brings the deploy overlay AND the
	// runtime config up to head. The two are different shapes — a step's host_config
	// decides which one its transform runs against.
	hostDeployPath := ""
	hostRuntimePath := ""
	hostUnitsDir := ""
	if !cfg.ProjectOnly {
		if hostDeployPath, err = kit.DefaultDeployConfigPath(); err != nil {
			return err
		}
		if hostRuntimePath, err = hostenv.RuntimeConfigPath(); err != nil {
			return err
		}
		if hostUnitsDir, err = spec.QuadletDir(); err != nil {
			return err
		}
	}
	ctx := &MigrateContext{Dir: dir, HostDeployPath: hostDeployPath, HostRuntimePath: hostRuntimePath, HostUnitsDir: hostUnitsDir, DryRun: cfg.DryRun, Out: out}
	if _, err := runMigrations(ctx, cfg.ProjectOnly); err != nil {
		return err
	}
	if cfg.DryRun {
		if _, err := fmt.Fprintln(output, "(dry-run — no files were modified)"); err != nil {
			return err
		}
	}
	return nil
}
