package migrate

import (
	"path/filepath"
	"testing"
)

// TestDefaultWordRetired: `default` is not a value. `placement: default` loses the key — in the
// project and in the local document — while every other placement (a window's `float`, libvirt's
// numatune `auto`) stays.
func TestDefaultWordRetired(t *testing.T) {
	dir := writeProject(t, map[string]string{"charly.yml": "" +
		"term:\n" +
		"    candy:\n" +
		"        desktop:\n" +
		"            window:\n" +
		"                placement: default\n" +
		"                workspace: \"2\"\n" +
		"float:\n" +
		"    candy:\n" +
		"        desktop:\n" +
		"            window:\n" +
		"                placement: float\n"})
	local := writeOverlay(t, ""+
		"vm:\n"+
		"    vm:\n"+
		"        libvirt:\n"+
		"            numatune:\n"+
		"                memory:\n"+
		"                    placement: auto\n")
	migrateTwice(t, dir, local)
	assertFile(t, filepath.Join(dir, "charly.yml"), ""+
		"term:\n"+
		"    candy:\n"+
		"        desktop:\n"+
		"            window:\n"+
		"                workspace: \"2\"\n"+
		"float:\n"+
		"    candy:\n"+
		"        desktop:\n"+
		"            window:\n"+
		"                placement: float\n")
	assertFile(t, local, ""+
		"vm:\n"+
		"    vm:\n"+
		"        libvirt:\n"+
		"            numatune:\n"+
		"                memory:\n"+
		"                    placement: auto\n")
}

// TestClassHintRetired: a storage claim's class_hint loses the key in the project and the local
// document, while the claim's other fields stay.
func TestClassHintRetired(t *testing.T) {
	dir := writeProject(t, map[string]string{"charly.yml": "" +
		"app:\n" +
		"    kubernetes:\n" +
		"        storage:\n" +
		"            - name: data\n" +
		"              class_hint: fast\n" +
		"              size: 20Gi\n"})
	local := writeOverlay(t, ""+
		"app:\n"+
		"    kubernetes:\n"+
		"        storage:\n"+
		"            - name: logs\n"+
		"              class_hint: cheap\n")
	migrateTwice(t, dir, local)
	assertFile(t, filepath.Join(dir, "charly.yml"), ""+
		"app:\n"+
		"    kubernetes:\n"+
		"        storage:\n"+
		"            - name: data\n"+
		"              size: 20Gi\n")
	assertFile(t, local, ""+
		"app:\n"+
		"    kubernetes:\n"+
		"        storage:\n"+
		"            - name: logs\n")
}

// TestGitCacheHeadBranch: the local document's git cache names git's default branch for what it
// is, `head_branch`, keeping every entry.
func TestGitCacheHeadBranch(t *testing.T) {
	dir := writeProject(t, map[string]string{"charly.yml": "discover: []\n"})
	local := writeOverlay(t, ""+
		"cache:\n"+
		"    git:\n"+
		"        default_branches:\n"+
		"            https://github.com/example/r.git:\n"+
		"                value: main\n"+
		"                resolved: \"2026-12-01T00:00:00Z\"\n")
	migrateTwice(t, dir, local)
	assertFile(t, local, ""+
		"cache:\n"+
		"    git:\n"+
		"        head_branch:\n"+
		"            https://github.com/example/r.git:\n"+
		"                value: main\n"+
		"                resolved: \"2026-12-01T00:00:00Z\"\n")
}
