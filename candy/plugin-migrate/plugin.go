// Package migrate is the COMPILED-IN charly plugin owning the config-schema migration
// engine (M15). It advertises subcommand:migrate — the `charly migrate` operator command
// AND the in-proc engine charly's remote-cache auto-migration (refs.go) invokes. The
// shape-driven declarative migration table + the generic op-walker + the file-walk drivers
// (engine.go) live HERE now, out of charly's core; the #Migration table schema
// (schema/migration.cue) lives HERE too — a plugin-only validation schema per the
// kernel/plugin boundary law — as does the migration DATA (migrations.cue). There is no
// schema version and no version stamp: the table is an ordered list and every step is
// idempotent.
//
// A plugin serves the ONE Charly service (spec/proto): NewServer returns the server half
// (its describe row carries subcommand:migrate and this plugin's self-contained CUE schema),
// Run serves the subcommand role's terminal method, and CliMain is the command-mode
// entrypoint. cmd/serve hands both to sdk.Main. The plugin JOINS compiled_plugins so
// subcommand:migrate resolves at init() independent of any config — migrate must run when
// the config is exactly what cannot load.
package migrate

import (
	"context"
	"embed"
	"fmt"
	"os"

	"github.com/opencharly/sdk"
	pb "github.com/opencharly/spec/proto"
)

// modulePath is this plugin's own Go module; the compiled-in placement resolves its
// release identity from the host binary's build info through it.
const modulePath = "github.com/opencharly/plugin-migrate/candy/plugin-migrate"

//go:embed schema/migrate.cue
var schemaFS embed.FS

// NewServer returns the plugin's Charly service: the shared describe half advertising
// subcommand:migrate plus this plugin's self-contained CUE schema (schema/migrate.cue).
// The engine-internal migration TABLE schema (schema/migration.cue) is embedded
// separately by engine.go and is NOT the Describe schema — it pins the SDK-owned
// #CanonCalVer.
func NewServer() pb.CharlyServer {
	return &server{Meta: sdk.NewMeta(
		[]sdk.ProvidedCapability{{Class: "subcommand", Word: "migrate", InputDef: "#MigrateConfig"}},
		schemaFS,
		sdk.FromModule(modulePath))}
}

// server embeds the shared describe half; the migrate command itself runs through Run
// (the subcommand role's terminal stream) and CliMain (the command-mode lane).
type server struct{ *sdk.Meta }

// Shutdown answers the control row: the engine keeps no background work, so there is
// nothing to drain.
func (*server) Shutdown(context.Context, *pb.Empty) (*pb.Empty, error) {
	return &pb.Empty{}, nil
}

// CliMain is the plugin's CLI entrypoint (subcommand:migrate's command-mode lane — `charly migrate …`).
func CliMain(args []string) int {
	if err := runMigrateCLI(args); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}
