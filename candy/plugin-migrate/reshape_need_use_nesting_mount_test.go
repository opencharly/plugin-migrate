package migrate

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestReshapeNeedUseNestingMount covers the hook: nesting.userns moves to isolation.userns, the
// container and vm words are dropped, an existing isolation map merges, use: is rewritten too,
// and a mount entry is refused naming the node and its mount points.
func TestReshapeNeedUseNestingMount(t *testing.T) {
	run := func(t *testing.T, in string) (string, bool) {
		t.Helper()
		var doc yaml.Node
		if err := yaml.Unmarshal([]byte(in), &doc); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		changed := reshapeNeedUseNestingMount(&doc)
		out, err := yaml.Marshal(&doc)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		return string(out), changed
	}

	t.Run("nesting.userns becomes isolation.userns and the container/vm words drop", func(t *testing.T) {
		out, changed := run(t, `
app:
    description: app
    need:
        nesting:
            userns: {}
            container: {}
            vm: {}
`)
		if !changed {
			t.Fatal("the nesting rows were not reshaped")
		}
		for _, want := range []string{"isolation:", "userns: {}"} {
			if !strings.Contains(out, want) {
				t.Errorf("missing %q in:\n%s", want, out)
			}
		}
		for _, gone := range []string{"nesting", "container", "vm"} {
			if strings.Contains(out, gone) {
				t.Errorf("%q survived:\n%s", gone, out)
			}
		}
	})

	t.Run("an existing isolation map keeps its words and gains userns", func(t *testing.T) {
		out, changed := run(t, `
vm-app:
    description: vm app
    need:
        isolation: {microvm: {}}
        nesting: {userns: {}}
`)
		if !changed {
			t.Fatal("the nesting row was not reshaped")
		}
		for _, want := range []string{"microvm: {}", "userns: {}"} {
			if !strings.Contains(out, want) {
				t.Errorf("missing %q in:\n%s", want, out)
			}
		}
		if strings.Contains(out, "nesting") {
			t.Errorf("nesting survived:\n%s", out)
		}
	})

	t.Run("an isolation map that already has userns keeps one entry", func(t *testing.T) {
		out, _ := run(t, `
app:
    need:
        isolation: {userns: {}}
        nesting: {userns: {}}
`)
		if strings.Count(out, "userns") != 1 || strings.Contains(out, "nesting") {
			t.Errorf("expected one userns and no nesting:\n%s", out)
		}
	})

	t.Run("use.nesting.userns becomes use.isolation.userns", func(t *testing.T) {
		out, changed := run(t, `
app:
    use:
        nesting:
            userns: {}
            container: {}
`)
		if !changed || !strings.Contains(out, "isolation:") || strings.Contains(out, "nesting") || strings.Contains(out, "container") {
			t.Errorf("use.nesting was not reshaped (changed=%v):\n%s", changed, out)
		}
	})

	t.Run("a document with no retired row is untouched", func(t *testing.T) {
		out, changed := run(t, `
app:
    description: app
    need:
        isolation: {userns: {}}
`)
		if changed || !strings.Contains(out, "isolation: {userns: {}}") {
			t.Errorf("unrelated document changed (changed=%v):\n%s", changed, out)
		}
	})

	t.Run("need.mount is refused naming the node and its mount points", func(t *testing.T) {
		var doc yaml.Node
		if err := yaml.Unmarshal([]byte(`
data-pod:
    pod:
        from: data-box
        need:
            mount:
                data: {host: /srv/data, path: /mnt/data}
                cache: {host: /srv/cache, path: /var/cache/app, writable: true}
`), &doc); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		r := func() (rec any) {
			defer func() { rec = recover() }()
			reshapeNeedUseNestingMount(&doc)
			return nil
		}()
		msg, ok := r.(string)
		if !ok {
			t.Fatalf("expected a refusal panic, got %v", r)
		}
		for _, want := range []string{"data-pod", "need.mount", "data (/mnt/data)", "cache (/var/cache/app)"} {
			if !strings.Contains(msg, want) {
				t.Errorf("refusal message missing %q: %s", want, msg)
			}
		}
	})

	t.Run("use.mount is refused too", func(t *testing.T) {
		var doc yaml.Node
		if err := yaml.Unmarshal([]byte(`
app:
    use:
        mount:
            data: {host: /srv/data, path: /mnt/data}
`), &doc); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		func() {
			defer func() {
				if r := recover(); r == nil {
					t.Error("use.mount was not refused")
				} else if !strings.Contains(fmt.Sprint(r), "use.mount") || !strings.Contains(fmt.Sprint(r), "data (/mnt/data)") {
					t.Errorf("refusal message unexpected: %v", r)
				}
			}()
			reshapeNeedUseNestingMount(&doc)
		}()
	})
}

// TestRunMigrations_NeedUseNestingBecomesIsolation runs the whole table over a document whose
// candy needs user namespaces through the retired `need.nesting` row: the row becomes
// `need.isolation: {userns: {}}`, a second run changes nothing.
func TestRunMigrations_NeedUseNestingBecomesIsolation(t *testing.T) {
	const authored = `demo:
    description: demo
    need:
        nesting:
            userns: {}
            container: {}
            vm: {}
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
		t.Fatalf("runMigrations reported no change on a document with need.nesting; output: %q", out.String())
	}
	after, err := os.ReadFile(root)
	if err != nil {
		t.Fatal(err)
	}
	got := string(after)
	if !strings.Contains(got, "isolation:") || !strings.Contains(got, "userns: {}") {
		t.Errorf("need.nesting.userns did not become need.isolation.userns:\n%s", got)
	}
	if strings.Contains(got, "nesting:") || strings.Contains(got, "container:") || strings.Contains(got, "vm:") {
		t.Errorf("the retired nesting rows survived:\n%s", got)
	}
	var out2 bytes.Buffer
	again, err := runMigrations(&MigrateContext{Dir: dir, HostDeployPath: local, Out: &out2}, false)
	if err != nil {
		t.Fatalf("second runMigrations: %v", err)
	}
	if again {
		t.Errorf("second run reported changes on an already-migrated project: %q %s", out2.String(), got)
	}
}
