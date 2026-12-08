package migrate

import (
	"strings"

	"gopkg.in/yaml.v3"
)

// reshape_publish_entry_default.go — the D-DEF-6 entry-default reshape (DESIGN D-DEF-6,
// D-PUB-1; opencharly/plugin-deploy-pod#136).
//
// The retired sdk interim published EVERY endpoint a deployment's box provided when the
// deployment authored no `publish:` (and no --publish). DESIGN's explicit form for that
// behavior is the entry default `publish: {default: {}}`, which charly's linker expands over
// the declared endpoints before a plugin sees the node (D-DEF-6). This hook writes that
// default on every pod/vm deployment that relied on the interim:
//
//   - it has no `publish:` of its own — an authored map is the author's intent, and the
//     interim never fired for it;
//   - it has no `port:` pin — the retired spelling `publish-endpoints` rewrites into
//     `publish` entries earlier in the table; a leftover pin is an explicit intent, never
//     publish-all;
//   - neither its document's `default:` nor its same-document origin (the box, its base
//     chain, and the candies it composes) supplies `default.publish` — any such step made
//     the deployment's resolved map non-empty, so the interim never fired.
//
// The default is written ON THE DEPLOYMENT, not on the box's `default:`. The retired rule's
// precondition was the DEPLOYMENT's own resolved publish map being empty; a box default
// applies to every deployment of the box, and the D-DEF-6 expansion would add the declared
// endpoints to a sibling that authored explicit entries (over-publishing it). A box default
// remains the right authoring choice for a box whose deployments all publish everything; the
// migration preserves each deployment's pre-cutover behavior instead.
//
// Only the `pod` and `vm` kinds are visited: they are the sdk `deploykit.DeploymentPublish`
// consumers the interim lived in, and a vm TEMPLATE (`source:`, no from/image) is not a
// deployment. Project-only: the authored `publish:` is in the project, and the per-host
// overlay's entries are charly-written state.
func writePublishEntryDefault(doc *yaml.Node) bool {
	root := docRoot(doc)
	if root == nil || root.Kind != yaml.MappingNode {
		return false
	}
	// A document-level `default: {publish: …}` is already a step of the chain: it made every
	// deployment's resolved map non-empty, so none of them relied on the interim.
	if d := mappingValue(root, "default"); d != nil && d.Kind == yaml.MappingNode && mappingValue(d, "publish") != nil {
		return false
	}
	idx := entityBodies(root)
	changed := false
	for i := 0; i+1 < len(root.Content); i += 2 {
		name, body := root.Content[i].Value, root.Content[i+1]
		if body == nil || body.Kind != yaml.MappingNode {
			continue
		}
		deploy := deployBody(body)
		if deploy == nil {
			continue
		}
		if mappingHasKey(deploy, "publish") || mappingHasKey(deploy, "port") {
			continue
		}
		if originSuppliesPublish(deploy, idx, map[string]bool{name: true}, 0) {
			continue
		}
		// `publish: {default: {}}` — the entry default with no fields of its own; the
		// declared endpoints supply the rest at realization (D-DEF-6).
		ensureMapping(ensureMapping(deploy, "publish"), "default")
		changed = true
	}
	return changed
}

// docRoot unwraps a document node to its top-level mapping.
func docRoot(doc *yaml.Node) *yaml.Node {
	if doc != nil && doc.Kind == yaml.DocumentNode && len(doc.Content) > 0 {
		return doc.Content[0]
	}
	return doc
}

// entityBodies indexes the document's top-level entities by name (mapping bodies only).
func entityBodies(root *yaml.Node) map[string]*yaml.Node {
	idx := map[string]*yaml.Node{}
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i+1] != nil && root.Content[i+1].Kind == yaml.MappingNode {
			idx[root.Content[i].Value] = root.Content[i+1]
		}
	}
	return idx
}

// deployBody returns the `pod:`/`vm:` body a top-level entity writes, or nil when the entity
// is not a deployment (a candy/box, or a vm TEMPLATE carrying `source:` instead of from/image).
func deployBody(body *yaml.Node) *yaml.Node {
	for _, kind := range []string{"pod", "vm"} {
		b := mappingValue(body, kind)
		if b == nil || b.Kind != yaml.MappingNode {
			continue
		}
		if mappingHasKey(b, "from") || mappingHasKey(b, "image") {
			return b
		}
		return nil // the `kind` is a template (source:), not a deployment
	}
	return nil
}

// originSuppliesPublish reports whether any step of the deployment's composition chain carries
// a `publish` map: an authored deployment origin, a box's `default.publish`, or a composed
// candy's `default.publish`. It follows `from:`/`image:` on the deployment and the origin's
// base chain and `candy:`/`require:` lists. A cross-document/namespace origin and an external
// `@github` candy are not visible here; a repo whose such origin supplies a publish is a
// per-repo item (the automatic step cannot decide it).
func originSuppliesPublish(deploy *yaml.Node, idx map[string]*yaml.Node, seen map[string]bool, depth int) bool {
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
			if entitySuppliesPublish(body, idx, seen, depth+1) {
				return true
			}
		}
	}
	return false
}

// entitySuppliesPublish reports whether one resolved entity carries a publish map of its own.
func entitySuppliesPublish(body *yaml.Node, idx map[string]*yaml.Node, seen map[string]bool, depth int) bool {
	if body == nil || body.Kind != yaml.MappingNode || depth > 32 {
		return false
	}
	// A same-kind deploy origin: its own `publish:` is inherited by the instance.
	if deploy := deployBody(body); deploy != nil {
		if mappingHasKey(deploy, "publish") {
			return true
		}
		return originSuppliesPublish(deploy, idx, seen, depth+1)
	}
	// A candy/box body: `default.publish`, the base chain, and the composed candies.
	candy := mappingValue(body, "candy")
	if candy == nil || candy.Kind != yaml.MappingNode {
		return false
	}
	if d := mappingValue(candy, "default"); d != nil && d.Kind == yaml.MappingNode && mappingValue(d, "publish") != nil {
		return true
	}
	if base := mappingValue(candy, "from"); base != nil && base.Kind == yaml.ScalarNode {
		if originSuppliesPublish(&yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{scalar("from"), base}}, idx, seen, depth+1) {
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
			if entitySuppliesPublish(body, idx, seen, depth+1) {
				return true
			}
		}
	}
	return false
}
