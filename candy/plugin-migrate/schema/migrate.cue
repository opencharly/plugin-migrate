// plugin-migrate's OWN self-contained CUE schema — the SINGLE SOURCE for this plugin's
// served declaration surface (there is no schema-less plugin: every plugin ships a
// non-empty schema over Describe).
//
// SELF-CONTAINED and PACKAGE-LESS: it references no base def and carries no package
// clause, so it compiles STANDALONE — the property the SDK's serve-side compile needs
// and the property that lets the host splice `base ++ plugin` at the load gate
// (registerPluginUnitSchema); a self-contained schema that will not splice is a LOUD
// load failure.
//
// NO GO CONSUMER: the plugin declares no typed `plugin_input`, so this schema generates
// NO `params` package and has NO `cue exp gengotypes` artifact — it is the SERVED
// documentation/config surface, not a code-generation source.
//
// It DOCUMENTS the `subcommand: migrate` contract and its argument definition
// (#MigrateConfig, the `config` field of DESIGN's #RunInput, §4.2, S10). The
// engine-internal migration TABLE schema (`schema/migration.cue`, `#Migration` /
// `#MigrationOp`) is embedded SEPARATELY by `engine.go` and deliberately NOT served
// here.
//
// #MigrateConfig is the argument definition of subcommand:migrate: every field is one
// MigrateCmd flag. An absent flag takes its declared default, and an empty `dir`
// resolves to the current working directory.
#MigrateConfig: {
	dry_run:      bool | *false // print every change without touching the filesystem
	project_only: bool | *false // skip both per-host files (the remote-cache auto-migration path)
	quiet:        bool | *false // suppress progress output
	dir?:         string        // project directory holding charly.yml (default: the current working directory)
}

#MigratePlugin: {
	// The subcommand word the plugin serves.
	subcommand: "migrate"

	// The run row's argument definition (#RunInput.config).
	config: #MigrateConfig

	// The run row's contract, in one line (the public-docs surface).
	contract: string & !=""
}
