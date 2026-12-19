package migrate

import (
	"context"
	"strings"
	"testing"

	"cuelang.org/go/cue/cuecontext"

	pb "github.com/opencharly/spec/proto"
	sdkschema "github.com/opencharly/spec/schema"
	"github.com/opencharly/spec/schemaconcat"
)

// TestNewServerServesNonEmptySchema pins the uniform plugin contract: NewServer's
// Describe reply MUST carry this plugin's own non-empty CUE schema (schema_cue).
// It FAILS without the change — before it, NewServer passed a nil schema FS and
// served an EMPTY schema ("there is no schema-less plugin").
func TestNewServerServesNonEmptySchema(t *testing.T) {
	caps, err := NewServer().Describe(context.Background(), &pb.Empty{})
	if err != nil {
		t.Fatalf("Describe: %v", err)
	}
	if strings.TrimSpace(caps.GetSchemaCue()) == "" {
		t.Fatal("Describe served an EMPTY schema_cue; every plugin MUST ship a non-empty CUE schema")
	}
	if !strings.Contains(caps.GetSchemaCue(), "#MigratePlugin") {
		t.Fatalf("served schema does not carry #MigratePlugin:\n%s", caps.GetSchemaCue())
	}
	// The server's describe row is also the plugin's MANIFEST: the one capability the
	// plugin serves, by the class and word DESIGN's role table gives a CLI word.
	var found bool
	for _, c := range caps.GetProvided() {
		if c.GetClass() != "subcommand" {
			t.Fatalf("Describe advertised %s:%s, want only DESIGN's subcommand role: %+v", c.GetClass(), c.GetWord(), caps.GetProvided())
		}
		if c.GetWord() == "migrate" && c.GetInputDef() == "#MigrateConfig" {
			found = true
		}
	}
	if !found {
		t.Fatalf("Describe did not advertise subcommand:migrate with #MigrateConfig: %+v", caps.GetProvided())
	}
	if !strings.Contains(caps.GetSchemaCue(), "#MigrateConfig") {
		t.Fatalf("served schema does not carry #MigrateConfig:\n%s", caps.GetSchemaCue())
	}
}

// TestServedSchemaSplicesOntoHostBase exercises the SDK/host load gate this change
// exists to satisfy: it reproduces charly's `compileBasePlusServed` splice
// (`registerPluginUnitSchema` → the `base ++ plugin` compile) by concatenating the
// plugin's OWN served schema_cue onto the real spec base schema and compiling the
// union. A schema that is empty, will not compile, or will not splice onto the base
// is rejected here exactly as at the host load gate. It is stronger than Describe
// alone (standalone compile only) and than `cue eval` on the schema file (which never
// touches the base).
func TestServedSchemaSplicesOntoHostBase(t *testing.T) {
	caps, err := NewServer().Describe(context.Background(), &pb.Empty{})
	if err != nil {
		t.Fatalf("Describe: %v", err)
	}
	served := caps.GetSchemaCue()
	if strings.TrimSpace(served) == "" {
		t.Fatal("empty schema_cue: cannot splice onto the host base")
	}
	baseBody, _, err := schemaconcat.ConcatSchema(sdkschema.FS, ".", nil)
	if err != nil {
		t.Fatalf("spec base schema: %v", err)
	}
	v := cuecontext.New().CompileString(baseBody + "\n" + served)
	if err := v.Err(); err != nil {
		t.Fatalf("served schema does not splice onto the base (base ++ plugin): %v", err)
	}
}
