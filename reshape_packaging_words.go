package migrate

import (
	"fmt"
	"strings"

	"go.yaml.in/yaml/v4"
)

// reshape_packaging_words.go — a packaging variant names its plugins by their WORD
// (DESIGN D-CANDY-6, D-PLUG-1, D-PLUG-4).
//
// A variant's `plugin:` and `depend:` lists name plugins by word (`doctor`, `refs`). The
// packaging derives each plugin's `plugin-<word>` file from that word (D-PLUG-1), so the
// list never carries the file's prefix:
//
//	packaging:
//	    variant:
//	        charly: {plugin: [plugin-doctor, clean], depend: [plugin-refs]}
//
// becomes
//
//	packaging:
//	    variant:
//	        charly: {plugin: [doctor, clean], depend: [refs]}
//
// WHY A HOOK. Every declarative op works on one fixed VALUE at a key; this rewrites every
// entry of a list by removing a prefix, which no op expresses.
//
// SCOPE. Only a scalar entry of a variant's `plugin:` or `depend:` list under a
// `packaging:` mapping is rewritten. The packaging-level `depend:` is a per-format map of
// OS package names (D-CANDY-6), not a plugin list, so it is left alone, and so is every
// other field of the section. A variant list entry that does not start with `plugin-` is
// already a word and is untouched, which makes the step idempotent.
//
// A strip that would leave two entries of one list equal is REFUSED (panic, the engine's
// hard-error channel): `#NameSet` is a unique list, and a silently duplicated entry would
// be a document the schema rejects — never a value dropped to avoid the collision.
func reshapePackagingWords(doc *yaml.Node) bool {
	root := doc
	if root.Kind == yaml.DocumentNode && len(root.Content) > 0 {
		root = root.Content[0]
	}
	return reshapePackagingWordsRec(root)
}

func reshapePackagingWordsRec(n *yaml.Node) bool {
	if n == nil {
		return false
	}
	changed := false
	switch n.Kind {
	case yaml.DocumentNode, yaml.SequenceNode:
		for _, c := range n.Content {
			if reshapePackagingWordsRec(c) {
				changed = true
			}
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			key, val := n.Content[i], n.Content[i+1]
			if key.Value == "packaging" && val.Kind == yaml.MappingNode {
				if reshapePackagingVariantWords(val) {
					changed = true
				}
				continue
			}
			if reshapePackagingWordsRec(val) {
				changed = true
			}
		}
	}
	return changed
}

// packagingPluginLists are the `#PackagingVariant` fields whose entries name a plugin by word.
var packagingPluginLists = []string{"plugin", "depend"}

// reshapePackagingVariantWords strips the `plugin-` prefix from every scalar entry of each
// packaging variant's plugin lists.
func reshapePackagingVariantWords(pkg *yaml.Node) bool {
	variants := childMapping(pkg, "variant")
	if variants == nil {
		return false
	}
	pkgName := ""
	if v := mappingValue(pkg, "name"); v != nil && v.Kind == yaml.ScalarNode {
		pkgName = v.Value
	}
	changed := false
	for i := 0; i+1 < len(variants.Content); i += 2 {
		variantName, variant := variants.Content[i], variants.Content[i+1]
		if variant.Kind != yaml.MappingNode {
			continue
		}
		for _, field := range packagingPluginLists {
			list := mappingValue(variant, field)
			if list == nil || list.Kind != yaml.SequenceNode {
				continue
			}
			if stripPluginPrefix(list, pkgName, variantName.Value, field) {
				changed = true
			}
		}
	}
	return changed
}

// stripPluginPrefix rewrites every scalar entry of one variant list to its plugin word, and
// refuses when the rewrite would give two entries of the list the same value. A list already
// in the word form is left alone, so a current document is inert even if it authored a
// duplicate the schema rejects.
func stripPluginPrefix(list *yaml.Node, pkgName, variantName, field string) bool {
	type entry struct {
		node  *yaml.Node
		final string
	}
	entries := make([]entry, 0, len(list.Content))
	changed := false
	for _, item := range list.Content {
		if item.Kind != yaml.ScalarNode {
			continue
		}
		final := item.Value
		if word, ok := strings.CutPrefix(item.Value, "plugin-"); ok && word != "" {
			final = word
			changed = true
		}
		entries = append(entries, entry{node: item, final: final})
	}
	if !changed {
		return false
	}
	seen := map[string]bool{}
	for _, e := range entries {
		if seen[e.final] {
			panic(fmt.Sprintf("packaging %q: variant %q: `%s:` would hold %q twice after removing the `plugin-` prefix; keep one entry and re-run `charly migrate`", pkgName, variantName, field, e.final))
		}
		seen[e.final] = true
	}
	for _, e := range entries {
		e.node.Value = e.final
	}
	return true
}
