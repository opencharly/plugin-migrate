package migrate

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

// packagingOf decodes a migrated document and returns its charly candy's packaging
// section as plain data.
func packagingOf(t *testing.T, doc *yaml.Node) map[string]any {
	t.Helper()
	out, err := yaml.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]map[string]map[string]any
	if err := yaml.Unmarshal(out, &v); err != nil {
		t.Fatal(err)
	}
	return v["charly"]["candy"]["packaging"].(map[string]any)
}

// TestReshapePackagingVariant_RealPinnedLayer migrates the packaging section that
// layer-charly@v2026.328.0806 carries (the pinned candy that stopped loading on spec
// v0.2026336.1911): every dependency list is carried over unchanged under its charly
// package format, the default variant becomes the packaging name, and no retired key
// survives. A second pass is a no-op.
func TestReshapePackagingVariant_RealPinnedLayer(t *testing.T) {
	data, err := os.ReadFile("testdata/packaging_layer_charly_v2026_328_0806.yml")
	if err != nil {
		t.Fatal(err)
	}
	before := parseDoc(t, string(data))
	old := packagingOf(t, before)
	oldFormats := old["formats"].(map[string]any)

	doc := parseDoc(t, string(data))
	if !reshapePackagingVariant(doc) {
		t.Fatal("the pre-cutover packaging section was not migrated")
	}
	if reshapePackagingVariant(doc) {
		t.Fatal("a second pass changed the document again (not idempotent)")
	}
	pkg := packagingOf(t, doc)
	for _, k := range []string{"variants", "default_variant"} {
		if _, ok := pkg[k]; ok {
			t.Errorf("retired key %q survived", k)
		}
	}
	depend := pkg["depend"].(map[string]any)
	for fmtName, tag := range map[string]string{"archlinux": "pac", "rpm": "rpm", "deb": "deb", "apk": "apk"} {
		want := oldFormats[fmtName].(map[string]any)["depends"]
		if !reflect.DeepEqual(depend[tag], want) {
			t.Errorf("depend.%s = %v, want formats.%s.depends = %v", tag, depend[tag], fmtName, want)
		}
	}
	for fmtName, f := range pkg["formats"].(map[string]any) {
		if fm, ok := f.(map[string]any); ok {
			for _, k := range []string{"depends", "default_variant"} {
				if _, bad := fm[k]; bad {
					t.Errorf("formats.%s.%s survived", fmtName, k)
				}
			}
		}
	}
	variant := pkg["variant"].(map[string]any)
	if _, ok := variant["default"]; ok {
		t.Error("a variant is still named `default` (D-DEF-4)")
	}
	plain, ok := variant["charly"].(map[string]any)
	if !ok {
		t.Fatalf("no variant keyed by the packaging name `charly`: %v", variant)
	}
	oldDefault := old["variants"].(map[string]any)["default"].(map[string]any)
	if !reflect.DeepEqual(plain["plugin"], oldDefault["plugins"]) || plain["plugins"] != nil {
		t.Errorf("charly.plugin = %v, want the old default's plugins %v", plain["plugin"], oldDefault["plugins"])
	}
}

func TestReshapePackagingVariant_NewShapeUntouched(t *testing.T) {
	src := `charly:
    candy:
        packaging:
            name: charly
            depend: {deb: [git]}
            variant: {charly: {description: d, plugin: [plugin-a]}}
            formats: {deb: {}}
`
	if reshapePackagingVariant(parseDoc(t, src)) {
		t.Fatal("a section already in the variant shape was changed")
	}
}

func TestReshapePackagingVariant_Refuses(t *testing.T) {
	cases := map[string]struct{ src, want string }{
		"packages on a format with no charly package format": {`charly:
    candy:
        packaging:
            name: charly
            variants: {default: {description: d, plugins: [plugin-a]}}
            formats: {ipk: {depends: [busybox]}}
`, "formats.ipk.depends cannot be migrated"},
		"formats disagree on the default": {`charly:
    candy:
        packaging:
            name: charly
            variants: {default: {description: d, plugins: [a]}, minimal: {description: m, plugins: [a]}}
            formats: {deb: {default_variant: default}, archlinux: {default_variant: minimal}}
`, "disagree on default_variant"},
		"the name is already a variant": {`charly:
    candy:
        packaging:
            name: charly
            variants: {default: {description: d, plugins: [a]}, charly: {description: c, plugins: [a]}}
            formats: {deb: {depends: [git]}}
`, "already exists"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			defer func() {
				r := recover()
				if r == nil {
					t.Fatal("the step did not refuse")
				}
				if msg, _ := r.(string); !strings.Contains(msg, c.want) {
					t.Fatalf("refused with %q, want it to name %q", r, c.want)
				}
			}()
			reshapePackagingVariant(parseDoc(t, c.src))
		})
	}
}

// TestReshapePackagingVariant_EmptyListAndFlowFormat: an empty depends list on ipk is
// dropped, and a format left without keys stays as an empty mapping so it is still
// built.
func TestReshapePackagingVariant_EmptyListAndFlowFormat(t *testing.T) {
	doc := parseDoc(t, `charly:
    candy:
        packaging:
            name: charly
            variants: {default: {description: d, plugins: [a]}}
            formats: {deb: {depends: [git]}, ipk: {depends: []}}
`)
	if !reshapePackagingVariant(doc) {
		t.Fatal("not migrated")
	}
	pkg := packagingOf(t, doc)
	formats := pkg["formats"].(map[string]any)
	for _, f := range []string{"deb", "ipk"} {
		if m, ok := formats[f].(map[string]any); !ok || len(m) != 0 {
			t.Errorf("formats.%s = %v, want an empty mapping", f, formats[f])
		}
	}
	if got := pkg["depend"].(map[string]any); !reflect.DeepEqual(got, map[string]any{"deb": []any{"git"}}) {
		t.Errorf("depend = %v, want {deb: [git]}", got)
	}
}
