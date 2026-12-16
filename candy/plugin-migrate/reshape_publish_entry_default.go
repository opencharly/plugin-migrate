package migrate

import "go.yaml.in/yaml/v4"

// reshape_publish_entry_default.go — the D-DEF-6 entry-default reshape (DESIGN D-DEF-6, D-PUB-1).
//
// A deployment publishes the entries in its resolved `publish:` map. The explicit form of
// "publish every provided endpoint" is the entry default `publish: {default: {}}`, which
// charly's linker expands over the declared endpoints before a plugin sees the node
// (D-DEF-6). This hook writes that default on each pod/vm deployment that has no publish
// source of its own:
//
//   - it has no `publish:` of its own — an authored map is the author's intent, and an empty
//     resolved map publishes nothing;
//   - it has no `port:` pin — the `publish-endpoints` step rewrites a `port:` pin into
//     `publish` entries earlier in the table; a leftover pin is an explicit intent, never
//     publish-all;
//   - neither its document's `default:` nor its same-document origin (the box, its base
//     chain, and the candies it composes) supplies `default.publish` — any such step makes
//     the deployment's resolved map non-empty, so the entry default is already supplied.
//
// The default is written ON THE DEPLOYMENT, not on the box's `default:`. The condition is
// the DEPLOYMENT's own resolved publish map being empty; a box default applies to every
// deployment of the box, and the D-DEF-6 expansion would add the declared endpoints to a
// sibling that authored explicit entries (over-publishing it). A box default remains the
// right authoring choice for a box whose deployments all publish everything; the migration
// preserves each deployment's resolved map instead.
//
// Only the `pod` and `vm` kinds are visited: they are the sdk `deploykit.DeploymentPublish`
// consumers, and a vm TEMPLATE (`source:`, no from/image) is not a deployment. Project-only:
// the authored `publish:` is in the project, and the per-host overlay's entries are
// charly-written state.
func writePublishEntryDefault(doc *yaml.Node) bool {
	root := docRoot(doc)
	if root == nil || root.Kind != yaml.MappingNode {
		return false
	}
	// A document-level `default: {publish: …}` is already a step of the chain: it makes every
	// deployment's resolved map non-empty, so the entry default is already supplied.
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
		if originMatches(deploy, idx, map[string]bool{name: true}, 0, publishSupplied) {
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

// publishSupplied matches an entity whose body already supplies a publish map of its own: an
// authored deployment origin, or a box's or composed candy's `default.publish`.
var publishSupplied = compositionMatch{
	onDeploy: func(deploy *yaml.Node) bool { return mappingHasKey(deploy, "publish") },
	onCandy: func(candy *yaml.Node) bool {
		d := mappingValue(candy, "default")
		return d != nil && d.Kind == yaml.MappingNode && mappingValue(d, "publish") != nil
	},
}
