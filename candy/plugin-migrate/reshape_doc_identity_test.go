package migrate

import (
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestDocNodeIdentity: an earlier-form `skill:` node takes its authored identity (D-KIND-6,
// D-KIND-9): `location` from today's derived path, `description` from its file's frontmatter,
// `triggers` → `trigger`, a `type: agent` node's `model`/`tools` → `agent: {model, tool}`, and
// the retired `name`/`type`/`model`/`tools` leave. A `marketplace:` node gains the metadata
// today's generator hard-codes and each family its `bundle`. A second run changes nothing.
func TestDocNodeIdentity(t *testing.T) {
	dir := writeProject(t, map[string]string{
		"charly.yml": "" +
			"guide-skill:\n" +
			"    skill:\n" +
			"        name: guide\n" +
			"        family: internals\n" +
			"        owner: concept\n" +
			"        triggers:\n" +
			"            - \"When A\"\n" +
			"            - \"When B\"\n" +
			"runner-agent:\n" +
			"    skill:\n" +
			"        name: runner\n" +
			"        family: internals\n" +
			"        owner: concept\n" +
			"        type: agent\n" +
			"        model: inherit\n" +
			"concept:\n" +
			"    candy:\n" +
			"        description: Concept candy.\n" +
			"marketplace:\n" +
			"    marketplace:\n" +
			"        description: The corpus.\n" +
			"        family:\n" +
			"            core:\n" +
			"                category: commands\n" +
			"            cache:\n" +
			"                category: commands\n",
		".agents/skills/guide/SKILL.md": "---\nname: guide\ndescription: Guides the work.\n---\n\n# guide\n",
		".agents/agents/runner.md":      "---\nname: runner\ndescription: Runs the work.\n---\n\n# runner\n",
	})
	migrateTwice(t, dir, "")
	got := readFile(t, filepath.Join(dir, "charly.yml"))
	for _, want := range []string{
		"guide-skill:\n    skill:\n",
		"        location: .agents/skills/guide/SKILL.md\n",
		"        description: Guides the work.\n",
		"        trigger:\n            - \"When A\"\n            - \"When B\"\n",
		"runner-agent:\n    skill:\n",
		"        location: .agents/agents/runner.md\n",
		"        description: Runs the work.\n",
		"        agent:\n            model: inherit\n",
		"caption: OpenCharly\n",
		"imprint: opencharly-marketplace\n",
		"keeper: aitrawog\n",
		"codebase: opencharly/marketplace\n",
		"homepage: https://github.com/opencharly/charly\n",
		"license: MIT\n",
		"bundle: charly-core\n",
		"bundle: charly-cache\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("migrated charly.yml lacks %q:\n%s", want, got)
		}
	}
	for _, gone := range []string{"name: guide", "name: runner", "triggers:", "type: agent", "model: inherit\n", "tools:"} {
		if strings.Contains(got, gone) {
			// `model: inherit` survives inside `agent:`, so check it is not a direct child of skill.
			if gone == "model: inherit\n" && strings.Contains(got, "        agent:\n            model: inherit\n") {
				continue
			}
			t.Errorf("migrated charly.yml still carries %q:\n%s", gone, got)
		}
	}
}

// TestDocNodeIdentityKeepsWhatTheNodeCarries: a node that already carries a field keeps it —
// `description`, `location`, `caption`, a family's `bundle` and the marketplace's other metadata
// are never overwritten by the step.
func TestDocNodeIdentityKeepsWhatTheNodeCarries(t *testing.T) {
	dir := writeProject(t, map[string]string{
		"charly.yml": "" +
			"guide-skill:\n" +
			"    skill:\n" +
			"        name: guide\n" +
			"        description: The node's own words.\n" +
			"        location: docs/guide/SKILL.md\n" +
			"        family: internals\n" +
			"marketplace:\n" +
			"    marketplace:\n" +
			"        description: The corpus.\n" +
			"        caption: Mine\n" +
			"        keeper: someone\n" +
			"        family:\n" +
			"            core:\n" +
			"                category: commands\n" +
			"                bundle: my-core\n",
		".agents/skills/guide/SKILL.md": "---\nname: guide\ndescription: The file's words.\n---\n",
	})
	migrateTwice(t, dir, "")
	got := readFile(t, filepath.Join(dir, "charly.yml"))
	for _, want := range []string{
		"        description: The node's own words.\n",
		"        location: docs/guide/SKILL.md\n",
		"caption: Mine\n",
		"keeper: someone\n",
		"bundle: my-core\n",
		"imprint: opencharly-marketplace\n",
		"codebase: opencharly/marketplace\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("migrated charly.yml lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "The file's words.") {
		t.Errorf("the node's own description was replaced:\n%s", got)
	}
}

// TestDocNodeIdentityUsesTheOwnerCandyTree: the derived location is the first of the owning
// candy's `skills:` trees that holds the file, as the earlier generator read it.
func TestDocNodeIdentityUsesTheOwnerCandyTree(t *testing.T) {
	dir := writeProject(t, map[string]string{
		"charly.yml": "" +
			"concept:\n" +
			"    candy:\n" +
			"        description: Concept candy.\n" +
			"        skills: [tools/skills, .agents/skills]\n" +
			"guide-skill:\n" +
			"    skill:\n" +
			"        name: guide\n" +
			"        family: internals\n" +
			"        owner: concept\n",
		"tools/skills/guide/SKILL.md": "---\nname: guide\ndescription: Guides the work.\n---\n",
	})
	migrateTwice(t, dir, "")
	got := readFile(t, filepath.Join(dir, "charly.yml"))
	if !strings.Contains(got, "location: tools/skills/guide/SKILL.md") {
		t.Errorf("location is not the owner candy's tree:\n%s", got)
	}
}

// TestDocNodeIdentityRefusesInlineContent: a skill node carrying an inline `content:` fails the
// step loudly, naming the node, instead of dropping the prose.
func TestDocNodeIdentityRefusesInlineContent(t *testing.T) {
	for _, field := range []string{"content", "references"} {
		t.Run(field, func(t *testing.T) {
			doc := parseDoc(t, ""+
				"guide-skill:\n"+
				"    skill:\n"+
				"        name: guide\n"+
				"        family: internals\n"+
				"        "+field+": inline\n")
			defer func() {
				r := recover()
				if r == nil {
					t.Fatal("the step did not refuse")
				}
				msg, _ := r.(string)
				if !strings.Contains(msg, "doc-node-identity") || !strings.Contains(msg, "guide-skill") || !strings.Contains(msg, "`"+field+":`") {
					t.Fatalf("refused with %q", r)
				}
			}()
			authorDocIdentityDoc(doc, t.TempDir(), nil)
		})
	}
}

// TestDocNodeIdentityRefusesMissingDescription: a skill node with no `description:` and a file
// that cannot give one (absent, without frontmatter, unclosed, unparseable, or without the
// field) fails the step loudly, naming the node and its file.
func TestDocNodeIdentityRefusesMissingDescription(t *testing.T) {
	for _, tc := range []struct {
		name, file, want string
	}{
		{"absent file", "", "no such file"},
		{"no frontmatter", "# guide\n", "no YAML frontmatter"},
		{"unclosed frontmatter", "---\nname: guide\ndescription: x\n", "not closed"},
		{"unparseable frontmatter", "---\ndescription: [\n---\n", "does not parse"},
		{"empty description", "---\nname: guide\n---\n", "carries no `description`"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"charly.yml": "guide-skill:\n    skill:\n        name: guide\n        family: internals\n"}
			if tc.file != "" {
				files[".agents/skills/guide/SKILL.md"] = tc.file
			}
			dir := writeProject(t, files)
			defer func() {
				r := recover()
				if r == nil {
					t.Fatal("the step did not refuse")
				}
				msg, _ := r.(string)
				if !strings.Contains(msg, "guide-skill") || !strings.Contains(msg, tc.want) {
					t.Fatalf("refused with %q", r)
				}
			}()
			authorDocIdentityDoc(parseDoc(t, files["charly.yml"]), dir, nil)
		})
	}
}

// TestDocNodeIdentityDefaultsToTheNodeName: a skill node with no `name:` derives its file from
// the node's own name, the earlier generator's default, and a multi-line frontmatter description
// is written as a literal block.
func TestDocNodeIdentityDefaultsToTheNodeName(t *testing.T) {
	dir := writeProject(t, map[string]string{
		"charly.yml": "" +
			"guide-skill:\n" +
			"    skill:\n" +
			"        family: internals\n",
		".agents/skills/guide-skill/SKILL.md": "---\nname: guide-skill\ndescription: |-\n  First line.\n  Second line.\n---\n",
	})
	migrateTwice(t, dir, "")
	got := readFile(t, filepath.Join(dir, "charly.yml"))
	for _, want := range []string{
		"location: .agents/skills/guide-skill/SKILL.md\n",
		"description: |-\n            First line.\n            Second line.\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("migrated charly.yml lacks %q:\n%s", want, got)
		}
	}
}

// TestDocNodeIdentityMergesTriggerAndBuildsTheAgentFromModel: a node carrying both `trigger:`
// and `triggers:` keeps both lists and loses `triggers:`; a node with `model:`/`tools:` and no
// `type: agent` still takes its `agent:` mapping.
func TestDocNodeIdentityMergesTriggerAndBuildsTheAgentFromModel(t *testing.T) {
	dir := writeProject(t, map[string]string{
		"charly.yml": "" +
			"guide-skill:\n" +
			"    skill:\n" +
			"        family: internals\n" +
			"        description: Guides.\n" +
			"        location: docs/guide/SKILL.md\n" +
			"        trigger: [B]\n" +
			"        triggers: [A]\n" +
			"runner-agent:\n" +
			"    skill:\n" +
			"        family: internals\n" +
			"        description: Runs.\n" +
			"        location: docs/runner.md\n" +
			"        model: inherit\n" +
			"        tools: [Read]\n",
	})
	migrateTwice(t, dir, "")
	got := readFile(t, filepath.Join(dir, "charly.yml"))
	for _, want := range []string{"trigger: [B, A]\n", "agent:\n            model: inherit\n            tool: [Read]\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("migrated charly.yml lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "triggers:") {
		t.Errorf("triggers: survived:\n%s", got)
	}
}

// TestDocNodeIdentityUsesTheDeclaredTreeThatHoldsTheFile: when the first declared `skills:` tree
// has no file for the skill, the next tree that holds it is the location.
func TestDocNodeIdentityUsesTheDeclaredTreeThatHoldsTheFile(t *testing.T) {
	dir := writeProject(t, map[string]string{
		"charly.yml": "" +
			"concept:\n" +
			"    candy:\n" +
			"        description: Concept candy.\n" +
			"        skills: [tools/skills, .agents/skills]\n" +
			"guide-skill:\n" +
			"    skill:\n" +
			"        name: guide\n" +
			"        family: internals\n" +
			"        owner: concept\n",
		".agents/skills/guide/SKILL.md": "---\nname: guide\ndescription: Guides the work.\n---\n",
	})
	migrateTwice(t, dir, "")
	got := readFile(t, filepath.Join(dir, "charly.yml"))
	if !strings.Contains(got, "location: .agents/skills/guide/SKILL.md") {
		t.Errorf("location did not fall through to the tree holding the file:\n%s", got)
	}
}

// TestDocNodeIdentitySkipsANonMappingFamilyEntry: a family entry that is not a mapping is left
// for the schema to report instead of failing the step.
func TestDocNodeIdentitySkipsANonMappingFamilyEntry(t *testing.T) {
	doc := parseDoc(t, ""+
		"marketplace:\n"+
		"    marketplace:\n"+
		"        description: The corpus.\n"+
		"        family:\n"+
		"            core: commands\n")
	if !authorDocIdentityDoc(doc, t.TempDir(), nil) {
		t.Fatal("the marketplace metadata was not written")
	}
	if got := renderDoc(t, doc); !strings.Contains(got, "core: commands\n") {
		t.Errorf("the non-mapping family entry changed:\n%s", got)
	}
}

// TestDocNodeIdentityMarketplaceFamiliesForm: a marketplace node still in the `families:` form
// takes its family bundles too; plugin-marketplace's own migrate row renames the key later.
func TestDocNodeIdentityMarketplaceFamiliesForm(t *testing.T) {
	dir := writeProject(t, map[string]string{
		"charly.yml": "" +
			"marketplace:\n" +
			"    marketplace:\n" +
			"        name: charly-plugins\n" +
			"        description: The corpus.\n" +
			"        families:\n" +
			"            core:\n" +
			"                category: commands\n",
	})
	migrateTwice(t, dir, "")
	got := readFile(t, filepath.Join(dir, "charly.yml"))
	for _, want := range []string{"bundle: charly-core\n", "keeper: aitrawog\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("migrated charly.yml lacks %q:\n%s", want, got)
		}
	}
}

// TestDocNodeIdentityStep: the table carries the `doc-node-identity` step as its registered
// project hook.
func TestDocNodeIdentityStep(t *testing.T) {
	m := findMigration(t, "doc-node-identity")
	if m.Apply != "authorDocIdentity" || m.TouchesHost {
		t.Errorf("unexpected doc-node-identity entry: %+v", m)
	}
	if _, ok := projectHooks[m.Apply]; !ok {
		t.Errorf("hook %q not registered in projectHooks", m.Apply)
	}
}

// TestDocNodeIdentityLeavesOtherDocumentsAlone: a document with no `skill:`/`marketplace:` node,
// or one that is not a mapping at all, is untouched.
func TestDocNodeIdentityLeavesOtherDocumentsAlone(t *testing.T) {
	if authorDocIdentityDoc(parseDoc(t, "repo: github.com/opencharly/x\nimport: [a]\n"), t.TempDir(), nil) {
		t.Error("rewrote a document with no documentation node")
	}
	if authorDocIdentityDoc(&yaml.Node{Kind: yaml.ScalarNode, Value: "x"}, t.TempDir(), nil) {
		t.Error("rewrote a scalar document")
	}
}

// TestDocNodeIdentityCarriesTheCommentAndReadsTheCandyTrees: removing a retired key carries its
// head comment onto the next key, and a candy without a non-empty `skills:` list contributes no
// tree.
func TestDocNodeIdentityCarriesTheCommentAndReadsTheCandyTrees(t *testing.T) {
	dir := writeProject(t, map[string]string{
		"charly.yml": "" +
			"repo: github.com/opencharly/x\n" +
			"concept:\n" +
			"    candy:\n" +
			"        description: Concept candy.\n" +
			"        skills: [\"\", {x: y}]\n" +
			"other:\n" +
			"    candy:\n" +
			"        description: Other candy.\n" +
			"guide-skill:\n" +
			"    skill:\n" +
			"        # the skill's moniker\n" +
			"        name: guide\n" +
			"        description: Guides.\n" +
			"        location: .agents/skills/guide/SKILL.md\n" +
			"        family: internals\n" +
			"        owner: concept\n",
	})
	migrateTwice(t, dir, "")
	got := readFile(t, filepath.Join(dir, "charly.yml"))
	if !strings.Contains(got, "# the skill's moniker") || strings.Contains(got, "name: guide") {
		t.Errorf("the comment did not survive the removed key:\n%s", got)
	}
	if trees := projectSkillTrees(dir); len(trees) != 0 {
		t.Errorf("an empty skills list contributed a tree: %v", trees)
	}
}
