package migrate

// reshape_doc_identity.go — the documentation nodes author their identity (DESIGN D-KIND-6,
// D-KIND-9, D-VAL-27, D-VAL-29; opencharly/opencharly#2239 leg 7).
//
// An earlier form derived the file of every `skill:` node from its name and a fixed tree
// (`.agents/skills/<name>/SKILL.md`, or `.agents/agents/<name>.md` for a `type: agent` node), named
// the skill in a `name:` field, spelled the trigger list `triggers:`, carried an agent definition's
// model and tools on the node itself, and left a `marketplace:` node without the metadata the
// generator hard-coded (caption, imprint, keeper, codebase, homepage, license) and without each
// family's `bundle`. This step writes the authored identity the current shapes demand (D-KIND-6):
//
//   - a `skill:` node gains `location` (today's derived path) and, when it carries none, the
//     `description` its file's frontmatter holds; `triggers:` becomes `trigger:`; a `type: agent`
//     node's `model:`/`tools:` become `agent: {model, tool}`; `name:`, `type:`, `model:` and
//     `tools:` are removed, because the moniker is the file's frontmatter `name` (D-KIND-6) and the
//     list is `trigger`;
//   - a `marketplace:` node gains the metadata today's generator hard-codes and each family its
//     `bundle` (`charly-<family>`), each field written only when the node does not carry it yet;
//   - an inline `content:` or `references:` on a `skill:` node is REFUSED: the file is the source
//     of record (D-KIND-9), and moving prose into a file is an author's edit.
//
// Reading a skill file's frontmatter needs the project directory, so this is a project hook.

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// marketplaceIdentity is the metadata today's marketplace generator hard-codes for the corpus
// (plugin-marketplace's constants); the current `#Marketplace` authors it on the node (D-KIND-6).
var marketplaceIdentity = []struct{ key, value string }{
	{"caption", "OpenCharly"},
	{"imprint", "opencharly-marketplace"},
	{"keeper", "aitrawog"},
	{"codebase", "opencharly/marketplace"},
	{"homepage", "https://github.com/opencharly/charly"},
	{"license", "MIT"},
}

// authorDocIdentity is the project hook the `doc-node-identity` step names. It reads the project's
// own candy `skills:` trees once, then rewrites each document.
func authorDocIdentity(ctx *MigrateContext) (projectReshape, error) {
	trees := projectSkillTrees(ctx.Dir)
	return projectReshape{project: func(doc *yaml.Node) bool {
		return authorDocIdentityDoc(doc, ctx.Dir, trees)
	}}, nil
}

// authorDocIdentityDoc rewrites the `skill:` and `marketplace:` nodes of one document.
func authorDocIdentityDoc(doc *yaml.Node, root string, trees map[string][]string) bool {
	r := docRoot(doc)
	if r == nil || r.Kind != yaml.MappingNode {
		return false
	}
	changed := false
	for i := 0; i+1 < len(r.Content); i += 2 {
		nodeKey, body := r.Content[i].Value, r.Content[i+1]
		if body.Kind != yaml.MappingNode {
			continue
		}
		if s := mappingValue(body, "skill"); s != nil && s.Kind == yaml.MappingNode {
			if authorSkillIdentity(nodeKey, s, root, trees) {
				changed = true
			}
		}
		if m := mappingValue(body, "marketplace"); m != nil && m.Kind == yaml.MappingNode {
			if authorMarketplaceIdentity(m) {
				changed = true
			}
		}
	}
	return changed
}

// authorSkillIdentity rewrites one `skill:` node body to the authored identity.
func authorSkillIdentity(entity string, s *yaml.Node, root string, trees map[string][]string) bool {
	for _, inline := range []string{"content", "references"} {
		if mappingValue(s, inline) != nil {
			panic(fmt.Sprintf("doc-node-identity: skill %q carries an inline `%s:`; the file at its `location` is the source of record (DESIGN D-KIND-9). Move the prose into the file and delete the field, then re-run `charly migrate`", entity, inline))
		}
	}
	changed := false
	name := entity
	if v := mappingValue(s, "name"); v != nil && v.Kind == yaml.ScalarNode && v.Value != "" {
		name = v.Value
	}
	isAgent := false
	if v := mappingValue(s, "type"); v != nil && v.Kind == yaml.ScalarNode && v.Value == "agent" {
		isAgent = true
	}
	owner := ""
	if v := mappingValue(s, "owner"); v != nil && v.Kind == yaml.ScalarNode {
		owner = v.Value
	}
	// The location: what the node carries, or today's derived path (the first tree whose file
	// exists, else the first candidate for the error message).
	if mappingValue(s, "location") == nil {
		location := derivedSkillLocation(root, name, isAgent, owner, trees)
		s.Content = append(s.Content, scalar("location"), scalar(location))
		changed = true
	}
	location := mappingValue(s, "location").Value
	// The description: what the node carries, or its file's frontmatter description.
	if mappingValue(s, "description") == nil {
		description, err := skillFileDescription(root, location)
		if err != nil {
			panic(fmt.Sprintf("doc-node-identity: skill %q has no `description:` and its file at %s cannot give one: %v. Add a `description:` to the file's frontmatter or to the node, then re-run `charly migrate`", entity, location, err))
		}
		s.Content = append(s.Content, scalar("description"), descriptionNode(description))
		changed = true
	}
	// triggers: → trigger: (the singular name, D-NAME-1).
	if v := mappingValue(s, "triggers"); v != nil {
		if mappingValue(s, "trigger") == nil {
			renameMappingKey(s, "triggers", "trigger")
		} else if v.Kind == yaml.SequenceNode {
			merged := mappingValue(s, "trigger")
			if merged.Kind == yaml.SequenceNode {
				merged.Content = append(merged.Content, v.Content...)
			}
		}
		deleteMappingKey(s, "triggers")
		changed = true
	}
	// An agent definition: `type: agent` and `model:`/`tools:` become `agent: {model, tool}`.
	if mappingValue(s, "agent") == nil && (isAgent || mappingValue(s, "model") != nil || mappingValue(s, "tools") != nil) {
		agent := &yaml.Node{Kind: yaml.MappingNode}
		model := "inherit"
		if v := mappingValue(s, "model"); v != nil && v.Kind == yaml.ScalarNode && v.Value != "" {
			model = v.Value
		}
		agent.Content = append(agent.Content, scalar("model"), scalar(model))
		if v := mappingValue(s, "tools"); v != nil {
			agent.Content = append(agent.Content, scalar("tool"), v)
		}
		s.Content = append(s.Content, scalar("agent"), agent)
		changed = true
	}
	// The retired node fields: the moniker is the file's frontmatter `name`, the shape is
	// `agent:`, and the list is `trigger`.
	for _, k := range []string{"name", "type", "model", "tools"} {
		if deleteMappingKey(s, k) {
			changed = true
		}
	}
	return changed
}

// authorMarketplaceIdentity writes the marketplace's authored metadata and each family's
// `bundle`, only where the node does not carry the field yet.
func authorMarketplaceIdentity(m *yaml.Node) bool {
	changed := false
	for _, kv := range marketplaceIdentity {
		if mappingValue(m, kv.key) == nil {
			m.Content = append(m.Content, scalar(kv.key), scalar(kv.value))
			changed = true
		}
	}
	// `family:` is the current key; `families:` is the earlier form plugin-marketplace's own
	// migrate row renames, and its entries take their bundle too.
	for _, famKey := range []string{"family", "families"} {
		families := mappingValue(m, famKey)
		if families == nil || families.Kind != yaml.MappingNode {
			continue
		}
		for i := 0; i+1 < len(families.Content); i += 2 {
			name, f := families.Content[i].Value, families.Content[i+1]
			if f.Kind != yaml.MappingNode || mappingValue(f, "bundle") != nil {
				continue
			}
			f.Content = append(f.Content, scalar("bundle"), scalar("charly-"+name))
			changed = true
		}
	}
	return changed
}

// derivedSkillLocation answers today's derived path of a skill's file: the first of the owning
// candy's `skills:` trees (default `.agents/skills`) that holds `<tree>/<name>/SKILL.md`, or
// `.agents/agents/<name>.md` for an agent definition.
func derivedSkillLocation(root, name string, isAgent bool, owner string, trees map[string][]string) string {
	if isAgent {
		return path.Join(".agents/agents", name+".md")
	}
	candidates := []string{path.Join(".agents/skills", name, "SKILL.md")}
	if declared := trees[owner]; len(declared) > 0 {
		candidates = candidates[:0]
		for _, tree := range declared {
			candidates = append(candidates, path.Join(tree, name, "SKILL.md"))
		}
	}
	for _, c := range candidates {
		if info, err := os.Stat(filepath.Join(root, filepath.FromSlash(c))); err == nil && !info.IsDir() {
			return c
		}
	}
	return candidates[0]
}

// projectSkillTrees reads the `skills:` trees each candy of the project declares, by its node name.
func projectSkillTrees(dir string) map[string][]string {
	trees := map[string][]string{}
	for _, d := range readProjectDocuments(dir) {
		root := d.root
		for i := 0; i+1 < len(root.Content); i += 2 {
			body := root.Content[i+1]
			if body.Kind != yaml.MappingNode {
				continue
			}
			candy := mappingValue(body, "candy")
			if candy == nil || candy.Kind != yaml.MappingNode {
				continue
			}
			list := mappingValue(candy, "skills")
			if list == nil || list.Kind != yaml.SequenceNode {
				continue
			}
			var declared []string
			for _, item := range list.Content {
				if item.Kind == yaml.ScalarNode && item.Value != "" {
					declared = append(declared, item.Value)
				}
			}
			if len(declared) > 0 {
				trees[root.Content[i].Value] = declared
			}
		}
	}
	return trees
}

// skillFileDescription reads the `description` of a skill file's YAML frontmatter.
func skillFileDescription(root, location string) (string, error) {
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(location)))
	if err != nil {
		return "", err
	}
	text, ok := strings.CutPrefix(string(data), "---\n")
	if !ok {
		return "", fmt.Errorf("the file has no YAML frontmatter")
	}
	block, _, ok := strings.Cut(text, "\n---")
	if !ok {
		return "", fmt.Errorf("the file's frontmatter is not closed")
	}
	var fm struct {
		Description string `yaml:"description"`
	}
	if err := yaml.Unmarshal([]byte(block), &fm); err != nil {
		return "", fmt.Errorf("the file's frontmatter does not parse: %w", err)
	}
	if fm.Description == "" {
		return "", fmt.Errorf("the file's frontmatter carries no `description`")
	}
	return fm.Description, nil
}

// descriptionNode renders a frontmatter description as a YAML scalar: a literal block when it
// spans lines, a plain scalar otherwise.
func descriptionNode(description string) *yaml.Node {
	n := scalar(description)
	if strings.Contains(description, "\n") {
		n.Style = yaml.LiteralStyle
	}
	return n
}

// renameMappingKey renames a direct child key of m in place.
func renameMappingKey(m *yaml.Node, from, to string) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == from {
			m.Content[i].Value = to
			return
		}
	}
}

// deleteMappingKey removes a direct child key of m, carrying its head comment onto the next key.
func deleteMappingKey(m *yaml.Node, key string) bool {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			if i+2 < len(m.Content) && m.Content[i].HeadComment != "" && m.Content[i+2].HeadComment == "" {
				m.Content[i+2].HeadComment = m.Content[i].HeadComment
			}
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			return true
		}
	}
	return false
}
