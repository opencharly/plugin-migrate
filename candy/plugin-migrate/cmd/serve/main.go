// Command serve is the OUT-OF-PROCESS entrypoint for the migrate plugin: dual-mode
// sdk.Main (serve OR CLI). charly fork/execs this binary in CLI mode for subcommand:migrate
// dispatch when the plugin is NOT compiled-in (→ CliMain); the serve half backs the
// out-of-process placement and serves the subcommand role's terminal Run row. The SAME
// NewServer()/CliMain compile INTO charly in-process when listed in compiled_plugins (the
// canonical placement — migrate must resolve independent of any config) — placement is
// invisible above the registry.
package main

import (
	migrate "github.com/opencharly/plugin-migrate/candy/plugin-migrate"
	"github.com/opencharly/sdk"
)

func main() { sdk.Main(migrate.NewServer(), migrate.CliMain) }
