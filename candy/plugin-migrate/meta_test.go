package migrate

import (
	"context"
	"testing"
)

// wantCalver is the expected derived identity; the injected run overrides it with
// -ldflags '-X github.com/opencharly/plugin-migrate/candy/plugin-migrate.wantCalver=...'.
var wantCalver = "(devel)"

// TestNewServerDerivedCalver is the shipped C11 assertion for the derived plugin identity:
// NewServer emits the builder-injected PluginVersion when present, the compiled-in module
// version when the host records one, else the documented (devel) value. A tree that
// hard-codes the Calver literal fails this assertion.
func TestNewServerDerivedCalver(t *testing.T) {
	c, err := NewServer().Describe(context.Background(), nil)
	if err != nil {
		t.Fatalf("Describe: %v", err)
	}
	t.Logf("Capabilities Calver = %q (want %q)", c.Calver, wantCalver)
	if c.Calver != wantCalver {
		t.Fatalf("Capabilities.Calver = %q, want %q (derived identity; a hard-coded literal fails here)", c.Calver, wantCalver)
	}
}
