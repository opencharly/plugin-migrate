package migrate

import (
	"path/filepath"
	"testing"
)

// TestEnvDefaultToEnvUse: a pod template's `env_default: {K: V}` becomes `env: {K: {default: V}}`,
// an authored `env:` entry for the same name wins, and a second run changes nothing.
func TestEnvDefaultToEnvUse(t *testing.T) {
	dir := writeProject(t, map[string]string{"charly.yml": "" +
		"web:\n" +
		"    pod:\n" +
		"        box: web\n" +
		"        env:\n" +
		"            MODE:\n" +
		"                default: prod\n" +
		"        env_default:\n" +
		"            MODE: dev\n" +
		"            PORT: \"8080\"\n"})
	migrateTwice(t, dir, "")
	assertFile(t, filepath.Join(dir, "charly.yml"), ""+
		"web:\n"+
		"    pod:\n"+
		"        box: web\n"+
		"        env:\n"+
		"            MODE:\n"+
		"                default: prod\n"+
		"            PORT:\n"+
		"                default: \"8080\"\n")
}
