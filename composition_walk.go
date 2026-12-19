package migrate

import (
	"strings"

	"go.yaml.in/yaml/v4"
)

// composition_walk.go — the ONE walk of a deployment's composition chain, shared by the D-DEF-6
// entry-default reshapes. It follows `from:`/`image:` on the deployment, then the origin's base
// chain and `candy:`/`require:` lists. A cross-document/namespace origin and an external
// `@github` candy are not visible here; a repo whose such origin decides a step is a per-repo item
// (the automatic step cannot decide it).

// compositionMatch tests the entities the walk visits: onDeploy a same-document `pod:`/`vm:`
// origin's body, onCandy a candy/box body. Either may be nil.
type compositionMatch struct {
	onDeploy func(deploy *yaml.Node) bool
	onCandy  func(candy *yaml.Node) bool
}

// originMatches reports whether any entity composed by the deployment satisfies the match.
func originMatches(deploy *yaml.Node, idx map[string]*yaml.Node, seen map[string]bool, depth int, m compositionMatch) bool {
	if depth > 32 {
		return false
	}
	for _, key := range []string{"from", "image"} {
		ref := mappingValue(deploy, key)
		if ref == nil || ref.Kind != yaml.ScalarNode || ref.Value == "" {
			continue
		}
		for _, candidate := range []string{ref.Value, strings.SplitN(ref.Value, ":", 2)[0]} {
			if candidate == "" || seen[candidate] {
				continue
			}
			body, ok := idx[candidate]
			if !ok {
				continue
			}
			seen[candidate] = true
			if entityMatches(body, idx, seen, depth+1, m) {
				return true
			}
		}
	}
	return false
}

// entityMatches tests one resolved entity and everything it composes.
func entityMatches(body *yaml.Node, idx map[string]*yaml.Node, seen map[string]bool, depth int, m compositionMatch) bool {
	if body == nil || body.Kind != yaml.MappingNode || depth > 32 {
		return false
	}
	// A same-kind deploy origin: an instance inherits what its origin carries.
	if deploy := deployBody(body); deploy != nil {
		if m.onDeploy != nil && m.onDeploy(deploy) {
			return true
		}
		return originMatches(deploy, idx, seen, depth+1, m)
	}
	candy := mappingValue(body, "candy")
	if candy == nil || candy.Kind != yaml.MappingNode {
		return false
	}
	if m.onCandy != nil && m.onCandy(candy) {
		return true
	}
	if base := mappingValue(candy, "from"); base != nil && base.Kind == yaml.ScalarNode {
		if originMatches(&yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{scalar("from"), base}}, idx, seen, depth+1, m) {
			return true
		}
	}
	for _, listKey := range []string{"candy", "require"} {
		list := mappingValue(candy, listKey)
		if list == nil {
			continue
		}
		refs := []*yaml.Node{list}
		if list.Kind == yaml.SequenceNode {
			refs = list.Content
		}
		for _, ref := range refs {
			if ref == nil || ref.Kind != yaml.ScalarNode || seen[ref.Value] {
				continue
			}
			body, ok := idx[ref.Value]
			if !ok {
				continue
			}
			seen[ref.Value] = true
			if entityMatches(body, idx, seen, depth+1, m) {
				return true
			}
		}
	}
	return false
}
