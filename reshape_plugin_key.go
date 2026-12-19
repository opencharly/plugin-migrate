package migrate

import (
	"fmt"
	"path"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/opencharly/sdk/kit"
)

// reshape_plugin_key.go — a `plugin:` entry is keyed by the plugin's word, the repository's name
// after `plugin-` (DESIGN D-PLUG-4, D-PLUG-1). A document's `plugin:` directive — a project's, or
// the local document's (D-PLUG-5) — keyed an entry by the repository's whole name
// (`plugin-vm: {repo: opencharly/plugin-vm, …}`); this step re-keys each entry to the word its
// `repo` names (`vm:`). The value is untouched, a digest included.
//
// The key is derived from the entry's own `repo`, never from the old key, so an entry keyed by
// any other name lands on its repository's word too. The rename depends on another field of the
// entry, which the declarative `rename_key` op cannot express, so this is a Go hook. Only the
// document root's `plugin:` is a declaration; a candy's own `plugin:` provider block is not one,
// and is left alone.
func pluginKeyToWord(doc *yaml.Node) bool {
	root := docRoot(doc)
	if root == nil || root.Kind != yaml.MappingNode {
		return false
	}
	plugins := kit.MapValue(root, "plugin")
	if plugins == nil || plugins.Kind != yaml.MappingNode {
		return false
	}
	changed := false
	for i := 0; i+1 < len(plugins.Content); i += 2 {
		key, entry := plugins.Content[i], plugins.Content[i+1]
		word, ok := pluginWord(entry)
		if !ok || key.Value == word {
			continue
		}
		if kit.MapValue(plugins, word) != nil {
			// The engine's hard-error channel for a hook: two entries would share one key.
			panic(fmt.Sprintf("plugin-key-to-word: line %d: `plugin: %s` names the plugin `%s`, and `plugin:` already has an entry keyed `%s`; keep one of the two and re-run `charly migrate`", key.Line, key.Value, word, word))
		}
		key.Value = word
		changed = true
	}
	return changed
}

// pluginWord is the word of the plugin an entry's `repo` names: its repository's name after
// `plugin-`. An entry with no `repo`, or a repository not named `plugin-<word>`, has no word to
// take and is left for the schema to report.
func pluginWord(entry *yaml.Node) (string, bool) {
	if entry == nil || entry.Kind != yaml.MappingNode {
		return "", false
	}
	repo := kit.MapValue(entry, "repo")
	if repo == nil || repo.Kind != yaml.ScalarNode {
		return "", false
	}
	word, ok := strings.CutPrefix(path.Base(repo.Value), "plugin-")
	if !ok || word == "" {
		return "", false
	}
	return word, true
}
