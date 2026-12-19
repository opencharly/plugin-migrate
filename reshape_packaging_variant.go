package migrate

import (
	"fmt"
	"sort"

	"go.yaml.in/yaml/v4"
)

// reshape_packaging_variant.go — the `#Packaging` VARIANT SHAPE cutover
// (opencharly/spec#485, DESIGN D-CANDY-6, D-DEF-4, D-NAME-1).
//
// spec v0.2026336.1911 replaced the packaging section's
//
//	variants: {<v>: {description, plugins}}
//	formats:  {<nFPM fmt>: {depends, default_variant, …}}
//
// with
//
//	depend:  {<deb|rpm|pac|apk>: [...]}         # what core itself needs, per package format
//	variant: {<v>: {description, plugin, depend}}
//	formats: {<nFPM fmt>: {…}}                   # format-only metadata, no dependency
//
// and the plain package is the variant keyed by the packaging `name`, never a
// per-format `default_variant` or a variant named `default`. The closed schema refuses
// every retired key, so a candy authored (or PINNED, through the remote-cache
// auto-migration) before the cutover stops loading until this step runs.
//
// WHY A HOOK. The declarative ops cannot move `formats.<fmt>.depends` under
// `depend.<tag>` while re-keying the nFPM format name to the charly package format
// (archlinux → pac), nor rename the default variant to the packaging name.
//
// THE RULES, per `packaging:` mapping that still carries a retired key:
//   - `formats.<fmt>.depends` moves to `depend.<tag>`, tag = the charly package format
//     of that nFPM format (deb/rpm/apk keep their name, archlinux → pac). An EMPTY list
//     on a format with no charly package format (ipk, msix) is dropped; a NON-empty one
//     cannot be expressed, so the step refuses (panics, the engine's hard-error channel).
//   - `formats.<fmt>.default_variant` is dropped. Every format's default (its
//     `default_variant`, else `default`) must be the SAME variant, because the new shape
//     has one family for every format; if they disagree the step refuses.
//   - That default variant is re-keyed to the packaging `name` (it IS the plain
//     package), unless it already is; a different variant already holding that key is
//     a collision the step refuses.
//   - `variants` → `variant`; each variant's `plugins` → `plugin`.
//   - A format mapping left empty stays as `{}`, so the format is still built.
//
// Idempotent: a section with none of the retired keys is left untouched.
func reshapePackagingVariant(doc *yaml.Node) bool {
	root := doc
	if root.Kind == yaml.DocumentNode && len(root.Content) > 0 {
		root = root.Content[0]
	}
	return reshapePackagingVariantRec(root)
}

func reshapePackagingVariantRec(n *yaml.Node) bool {
	if n == nil {
		return false
	}
	changed := false
	switch n.Kind {
	case yaml.DocumentNode, yaml.SequenceNode:
		for _, c := range n.Content {
			if reshapePackagingVariantRec(c) {
				changed = true
			}
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			key, val := n.Content[i], n.Content[i+1]
			if key.Value == "packaging" && val.Kind == yaml.MappingNode {
				if reshapePackagingSection(val) {
					changed = true
				}
				continue
			}
			if reshapePackagingVariantRec(val) {
				changed = true
			}
		}
	}
	return changed
}

// packagingFormatTag maps an nFPM format name to its charly package format (the
// `depend` key). ipk and msix have none.
var packagingFormatTag = map[string]string{"deb": "deb", "rpm": "rpm", "archlinux": "pac", "apk": "apk"}

func reshapePackagingSection(pkg *yaml.Node) bool {
	formats := childMapping(pkg, "formats")
	variants := childMapping(pkg, "variants")
	retired := variants != nil
	if formats != nil {
		for i := 0; i+1 < len(formats.Content); i += 2 {
			if f := formats.Content[i+1]; f.Kind == yaml.MappingNode && (mappingValue(f, "depends") != nil || mappingValue(f, "default_variant") != nil) {
				retired = true
			}
		}
	}
	if !retired {
		return false
	}
	name := ""
	if v := mappingValue(pkg, "name"); v != nil && v.Kind == yaml.ScalarNode {
		name = v.Value
	}

	// 1. formats.<fmt>.{depends, default_variant} → depend.<tag>, and one default.
	depend := map[string]*yaml.Node{}
	defaults := map[string]bool{}
	if formats != nil {
		for i := 0; i+1 < len(formats.Content); i += 2 {
			fmtName, f := formats.Content[i].Value, formats.Content[i+1]
			if f.Kind != yaml.MappingNode {
				continue
			}
			def := "default"
			if dv := mappingValue(f, "default_variant"); dv != nil && dv.Kind == yaml.ScalarNode {
				def = dv.Value
			}
			defaults[def] = true
			if deps := mappingValue(f, "depends"); deps != nil {
				tag, ok := packagingFormatTag[fmtName]
				switch {
				case ok:
					depend[tag] = deps
				case deps.Kind == yaml.SequenceNode && len(deps.Content) == 0:
					// an empty list on ipk/msix: nothing to carry.
				default:
					panic(fmt.Sprintf("packaging %q: formats.%s.depends cannot be migrated — %s has no charly package format, so `depend` cannot carry its packages; remove them or move them to a supported format, then re-run `charly migrate`", name, fmtName, fmtName))
				}
			}
			deleteDirectChildKey(f, "depends")
			deleteDirectChildKey(f, "default_variant")
			if len(f.Content) == 0 {
				f.Style = yaml.FlowStyle
			}
		}
	}
	if len(defaults) > 1 {
		panic(fmt.Sprintf("packaging %q: the formats disagree on default_variant (%v) — the variant shape has one family for every format, so pick one plain package and re-run `charly migrate`", name, sortedSet(defaults)))
	}

	// 2. variants → variant; plugins → plugin; the default variant becomes the name key.
	if variants != nil {
		for i := 0; i+1 < len(variants.Content); i += 2 {
			renameDirectChildKey(variants.Content[i+1], "plugins", "plugin")
		}
		def := "default"
		for d := range defaults {
			def = d
		}
		if name != "" && def != name && childMappingIndex(variants, def) >= 0 {
			if childMappingIndex(variants, name) >= 0 {
				panic(fmt.Sprintf("packaging %q: the default variant %q cannot take the packaging name, because a variant %q already exists — rename one and re-run `charly migrate`", name, def, name))
			}
			variants.Content[childMappingIndex(variants, def)].Value = name
		}
		renameDirectChildKey(pkg, "variants", "variant")
	}

	// 3. depend, inserted just before `variant` (or appended), in format order.
	if len(depend) > 0 {
		dm := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		for _, tag := range []string{"pac", "rpm", "deb", "apk"} {
			if seq, ok := depend[tag]; ok {
				dm.Content = append(dm.Content, scalar(tag), seq)
			}
		}
		at := childMappingIndex(pkg, "variant")
		if at < 0 {
			at = len(pkg.Content)
		}
		pkg.Content = append(pkg.Content[:at], append([]*yaml.Node{scalar("depend"), dm}, pkg.Content[at:]...)...)
	}
	return true
}

// sortedSet returns a set's keys in order, for a stable message.
func sortedSet(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
