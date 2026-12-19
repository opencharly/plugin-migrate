package migrate

import (
	"path/filepath"
	"testing"
)

// TestPlacementPullPolicyWords: a pull_policy directly under `placement:` becomes the contract's
// word (Always → always, IfNotPresent → if_missing, Never → never), in the project and in the
// local document, while a kubevirt source's pull_policy, a firecracker runner's image_pull_policy
// and a window's scalar `placement:` keep what they say. A second run changes nothing.
func TestPlacementPullPolicyWords(t *testing.T) {
	dir := writeProject(t, map[string]string{"charly.yml": "" +
		"lab:\n" +
		"    kubernetes:\n" +
		"        default:\n" +
		"            placement:\n" +
		"                namespace: demo\n" +
		"                pull_policy: IfNotPresent\n" +
		"guest:\n" +
		"    vm:\n" +
		"        placement:\n" +
		"            pull_policy: Always\n" +
		"kv:\n" +
		"    kubevirt:\n" +
		"        source:\n" +
		"            kind: container_disk\n" +
		"            pull_policy: Never\n" +
		"fc:\n" +
		"    firecracker:\n" +
		"        fireactions:\n" +
		"            pools:\n" +
		"                - runner:\n" +
		"                    image_pull_policy: IfNotPresent\n" +
		"term:\n" +
		"    candy:\n" +
		"        desktop:\n" +
		"            window:\n" +
		"                placement: float\n"})
	local := writeOverlay(t, ""+
		"default:\n"+
		"    placement:\n"+
		"        pull_policy: Never\n")
	migrateTwice(t, dir, local)
	assertFile(t, filepath.Join(dir, "charly.yml"), ""+
		"lab:\n"+
		"    kubernetes:\n"+
		"        default:\n"+
		"            placement:\n"+
		"                namespace: demo\n"+
		"                pull_policy: if_missing\n"+
		"guest:\n"+
		"    vm:\n"+
		"        placement:\n"+
		"            pull_policy: always\n"+
		"kv:\n"+
		"    kubevirt:\n"+
		"        source:\n"+
		"            kind: container_disk\n"+
		"            pull_policy: Never\n"+
		"fc:\n"+
		"    firecracker:\n"+
		"        fireactions:\n"+
		"            pools:\n"+
		"                - runner:\n"+
		"                    image_pull_policy: IfNotPresent\n"+
		"term:\n"+
		"    candy:\n"+
		"        desktop:\n"+
		"            window:\n"+
		"                placement: float\n")
	assertFile(t, local, ""+
		"default:\n"+
		"    placement:\n"+
		"        pull_policy: never\n")
}
