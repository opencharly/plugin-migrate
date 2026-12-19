package migrate

import (
	"fmt"

	"go.yaml.in/yaml/v4"

	"github.com/opencharly/sdk/kit"
)

// reshape_env_default.go — a pod template's env default is an env USE's `default` (DESIGN
// D-DEF-1, spec #EnvUse). The retired `env_default: {K: V}` map becomes `env: {K: {default: V}}`
// in the same body. A name the body's `env:` already carries keeps that entry: the authored use
// wins, and the retired map's value for it is dropped with the map.
//
// The value changes shape (a scalar becomes a {default:} mapping) and merges into a sibling key,
// which the five declarative ops cannot express, so this is a Go hook. `env_default` was a field
// of the pod template alone, so any mapping carrying it is that body.
func envDefaultToEnvUse(doc *yaml.Node) bool {
	changed := false
	for _, m := range allMappings(doc) {
		if envDefaultToEnvUseIn(m) {
			changed = true
		}
	}
	return changed
}

func envDefaultToEnvUseIn(body *yaml.Node) bool {
	defaults := childMapping(body, "env_default")
	if defaults == nil {
		return false
	}
	if len(defaults.Content) == 0 {
		return deleteDirectChildKey(body, "env_default")
	}
	if e := kit.MapValue(body, "env"); e != nil && e.Kind != yaml.MappingNode {
		// The engine's hard-error channel for a hook: never fold into a shape it cannot read.
		panic(fmt.Sprintf("env-default-to-env-use: line %d: `env:` is not a mapping, so `env_default:` cannot fold into it; make `env:` a {NAME: {default: VALUE}} mapping and re-run `charly migrate`", e.Line))
	}
	env := ensureMapping(body, "env")
	for i := 0; i+1 < len(defaults.Content); i += 2 {
		name, value := defaults.Content[i], defaults.Content[i+1]
		if kit.MapValue(env, name.Value) != nil {
			continue
		}
		use := &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{scalar("default"), value}}
		env.Content = append(env.Content, name, use)
	}
	deleteDirectChildKey(body, "env_default")
	return true
}
