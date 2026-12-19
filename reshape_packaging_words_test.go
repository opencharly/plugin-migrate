package migrate

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestReshapePackagingWords: a packaging variant's `plugin:` and `depend:` lists name a
// plugin by its word (DESIGN D-CANDY-6, D-PLUG-1, D-PLUG-4), so a retired `plugin-<word>`
// entry loses the prefix while an entry already in the word form, the packaging-level
// `depend:` (a per-format map of OS packages, not a plugin list) and every other field stay
// byte-identical; a second run is a no-op.
func TestReshapePackagingWords(t *testing.T) {
	dir := writeProject(t, map[string]string{"charly.yml": "" +
		"charly:\n" +
		"    candy:\n" +
		"        description: d\n" +
		"        packaging:\n" +
		"            name: charly\n" +
		"            depend: {deb: [plugin-tools], pac: [plugin-tools]}\n" +
		"            variant:\n" +
		"                charly:\n" +
		"                    plugin: [plugin-doctor, clean]\n" +
		"                    depend: [plugin-refs]\n" +
		"                cloud: {plugin: [plugin-doctor], depend: [oci]}\n" +
		"            formats: {deb: {}}\n"})
	migrateTwice(t, dir, "")
	assertFile(t, filepath.Join(dir, "charly.yml"), ""+
		"charly:\n"+
		"    candy:\n"+
		"        description: d\n"+
		"        packaging:\n"+
		"            name: charly\n"+
		"            depend: {deb: [plugin-tools], pac: [plugin-tools]}\n"+
		"            variant:\n"+
		"                charly:\n"+
		"                    plugin: [doctor, clean]\n"+
		"                    depend: [refs]\n"+
		"                cloud: {plugin: [doctor], depend: [oci]}\n"+
		"            formats: {deb: {}}\n")
}

// TestReshapePackagingWords_CurrentFormUntouched: a section whose lists already name words
// is inert, and the hook reports no change.
func TestReshapePackagingWords_CurrentFormUntouched(t *testing.T) {
	src := `charly:
    candy:
        packaging:
            name: charly
            depend: {deb: [git]}
            variant: {charly: {plugin: [doctor], depend: [refs]}}
            formats: {deb: {}}
`
	if reshapePackagingWords(parseDoc(t, src)) {
		t.Fatal("a section already in the word form was changed")
	}
}

// TestReshapePackagingWords_OnlyTheVariantLists: the hook rewrites the variant lists and
// nothing else — a packaging-level `depend:` entry that happens to start with `plugin-` is
// an OS package name, not a plugin word, and keeps its spelling.
func TestReshapePackagingWords_OnlyTheVariantLists(t *testing.T) {
	doc := parseDoc(t, `charly:
    candy:
        description: d
        packaging:
            name: charly
            depend: {deb: [plugin-tools]}
            variant:
                charly: {plugin: [plugin-doctor], depend: [plugin-refs]}
                cloud: {plugin: [plugin-clean]}
            formats: {deb: {}}
`)
	if !reshapePackagingWords(doc) {
		t.Fatal("the variant lists were not rewritten")
	}
	pkg := packagingOf(t, doc)
	if got := pkg["depend"].(map[string]any)["deb"].([]any); len(got) != 1 || got[0] != "plugin-tools" {
		t.Errorf("packaging depend.deb = %v, want [plugin-tools] untouched", got)
	}
	variant := pkg["variant"].(map[string]any)
	for name, want := range map[string]string{"charly": "doctor", "cloud": "clean"} {
		if got := variant[name].(map[string]any)["plugin"].([]any)[0]; got != want {
			t.Errorf("variant.%s.plugin = %v, want [%s]", name, got, want)
		}
	}
	if got := variant["charly"].(map[string]any)["depend"].([]any)[0]; got != "refs" {
		t.Errorf("variant.charly.depend = %v, want [refs]", got)
	}
	if _, ok := variant["charly"].(map[string]any)["description"]; ok {
		t.Error("the hook invented a description")
	}
}

// TestReshapePackagingWords_RefusesCollision: a strip that would leave two entries of one
// list equal fails the step loudly, naming the packaging and the variant, instead of
// emitting a document whose #NameSet the schema rejects.
func TestReshapePackagingWords_RefusesCollision(t *testing.T) {
	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("the step did not refuse")
		}
		msg, _ := r.(string)
		for _, want := range []string{`packaging "charly"`, `variant "charly"`, `"doctor" twice`} {
			if !strings.Contains(msg, want) {
				t.Fatalf("refused with %q, want it to name %q", r, want)
			}
		}
	}()
	reshapePackagingWords(parseDoc(t, `charly:
    candy:
        packaging:
            name: charly
            variant: {charly: {plugin: [plugin-doctor, doctor]}}
`))
}
