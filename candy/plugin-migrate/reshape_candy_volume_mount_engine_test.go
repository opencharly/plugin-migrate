package migrate

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRunMigrations_CandyVolumeBecomesMount runs the WHOLE table (not the hook alone) over
// pod-valkey's authored charly.yml as it stands at v2026.338.1010 — the canary the mount
// cutover migrates (opencharly/charly#1518) — and proves the engine leaves a document the
// amended schema accepts: the candy's `volume:` list is its `mount:` map, keyed by the name,
// with the guest path, and a second run changes nothing.
func TestRunMigrations_CandyVolumeBecomesMount(t *testing.T) {
	const authored = `valkey:
    candy:
        description: |
            A Redis-compatible Valkey 9.x key-value server.
        require: []
        env:
            VALKEY_URL: "redis://127.0.0.1:6379"
        port:
            - 6379
        volume:
            - name: valkey-data
              path: "~/.valkey"
        service:
            - name: valkey
              exec: "/usr/bin/valkey-server --bind 0.0.0.0 --port 6379"
              restart: always
        plan:
            - run: mkdir=${HOME}/.valkey
              check: the data directory exists
              file: {path: ~/.valkey}
`
	dir := t.TempDir()
	root := filepath.Join(dir, "charly.yml")
	if err := os.WriteFile(root, []byte(authored), 0o644); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(t.TempDir(), "config", "charly.yml")
	var out bytes.Buffer
	changed, err := runMigrations(&MigrateContext{Dir: dir, HostDeployPath: local, Out: &out}, false)
	if err != nil {
		t.Fatalf("runMigrations: %v", err)
	}
	if !changed {
		t.Fatalf("runMigrations reported no change on a pre-cutover candy; output: %q", out.String())
	}
	after, err := os.ReadFile(root)
	if err != nil {
		t.Fatal(err)
	}
	got := string(after)
	for _, want := range []string{
		"mount:",
		"valkey-data: {path: ~/.valkey}",
		"port-6379: {port: 6379}", // the table's earlier rows still run: `port:` became an endpoint
		"file: {path: ~/.valkey}",
		"${HOME}/.valkey",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("migrated document is missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "volume:") {
		t.Errorf("the candy still carries a volume: list:\n%s", got)
	}
	var out2 bytes.Buffer
	again, err := runMigrations(&MigrateContext{Dir: dir, HostDeployPath: local, Out: &out2}, false)
	if err != nil {
		t.Fatalf("second runMigrations: %v", err)
	}
	if again {
		t.Errorf("second run reported changes on an already-migrated project: %q %s", out2.String(), string(after))
	}
}
