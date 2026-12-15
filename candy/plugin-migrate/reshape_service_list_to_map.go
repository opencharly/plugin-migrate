package migrate

import (
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

// reshape_service_list_to_map.go — a candy's `service:` moves from the retired LIST of
// #CandyService entries (`- name: sshd`, `exec:`, `use_packaged:`, …) to DESIGN's MAP keyed by
// the service's own name (opencharly/spec v0.2026349.1447; opencharly/spec#665 and #690).
//
// What the released schema admits, and what this hook does with each retired field:
//   - `name`                → the map KEY.
//   - `use_packaged`        → dropped: an entry with no `exec` IS the unit the OS package ships.
//   - `enable`, `auto_start` (authored only as `true`) → dropped: declaring a service is enabling it.
//   - `working_directory`   → `working_dir` when it is an absolute path; a home-relative one is
//     REFUSED (panic) — it cannot become an #AbsPath without changing
//     the command it runs.
//   - `restart`             → `no`→`never`, `on-failure`→`on_failure`, `always` unchanged.
//   - `type: oneshot`       → `restart: never`; any other `type` value is dropped (only
//     `oneshot` is authored anywhere; DESIGN's #Service has no `type`).
//   - `stop_timeout`        → a bare int becomes `<n>s` (DESIGN's #Duration).
//   - `exec`, `env`         → `%(ENV_HOME)s` becomes `$HOME` (D-CANDY-3: a candy never names
//     an init system, and `%(…)s` is supervisord's).
//   - `after`               → a `.target` suffix is dropped (DESIGN's #NameSet holds words).
//   - `priority`, `stdout`, `start_sec`, `start_retry`, `exit_code`, `wait_for`, `kind`,
//     `events`, `before`, `wanted_by`, `overrides` → dropped: the release has no such field,
//     and each has a replacement the authored documents take in opencharly/spec#665's content
//     leg (`after` ordering, the `log` method, a ready check, a start script).
//   - `distro`              → REFUSED (panic): the per-`os` form is opencharly/spec#666, which
//     adds `os_override` with the whole #Content; guessing a home for
//     it here would pick a per-OS meaning the schema does not yet carry.
//
// Idempotent: a `service:` already authored as a MAPPING is untouched. Two list entries with the
// same `name` (the packaged unit and its exec twin) merge into one map entry, later fields
// winning — the twin's body is what the map keeps.
func reshapeServiceListToMap(doc *yaml.Node) bool {
	root := doc
	if root.Kind == yaml.DocumentNode && len(root.Content) > 0 {
		root = root.Content[0]
	}
	return reshapeServiceListToMapRec(root)
}

func reshapeServiceListToMapRec(n *yaml.Node) bool {
	if n == nil {
		return false
	}
	changed := false
	switch n.Kind {
	case yaml.DocumentNode, yaml.SequenceNode:
		for _, c := range n.Content {
			if reshapeServiceListToMapRec(c) {
				changed = true
			}
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			key, val := n.Content[i], n.Content[i+1]
			// `service:` is a candy's own field: a MAPPING keyed by name is the current form
			// and is left alone; a SEQUENCE of named entries is the retired form this moves.
			// Every other `service:` (a check verb's input, a deploy's service probe) is a
			// mapping or scalar and never a sequence of `name:` entries.
			if key.Value == "service" && val.Kind == yaml.SequenceNode && isServiceEntryList(val) {
				n.Content[i+1] = serviceListToMap(val)
				changed = true
			}
			if reshapeServiceListToMapRec(val) {
				changed = true
			}
		}
	}
	return changed
}

// isServiceEntryList reports whether every element is a mapping carrying a scalar `name` — the
// shape of the retired #CandyService list, and never the shape of any other `service:` value.
func isServiceEntryList(seq *yaml.Node) bool {
	if len(seq.Content) == 0 {
		return false
	}
	for _, e := range seq.Content {
		if e.Kind != yaml.MappingNode || scalarField(e, "name") == "" {
			return false
		}
	}
	return true
}

// serviceListToMap builds the map, in the list's order (first occurrence of a name fixes the
// position; a later entry of the same name merges into it, its fields winning).
func serviceListToMap(seq *yaml.Node) *yaml.Node {
	out := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	index := map[string]int{} // name → offset in out.Content
	for _, entry := range seq.Content {
		name := scalarField(entry, "name")
		body := serviceEntryBody(name, entry)
		if off, seen := index[name]; seen {
			prev := out.Content[off]
			for j := 0; j+1 < len(body.Content); j += 2 {
				setMappingField(prev, body.Content[j].Value, body.Content[j+1])
			}
			continue
		}
		index[name] = len(out.Content)
		out.Content = append(out.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: name}, body)
	}
	out.HeadComment = seq.HeadComment
	return out
}

// serviceEntryBody converts one retired list entry into the body DESIGN's #Service carries.
func serviceEntryBody(name string, entry *yaml.Node) *yaml.Node {
	if hasDirectKey(entry, "distro") {
		panic(fmt.Sprintf("cannot migrate service %q: it carries `distro:`, whose per-`os` home is opencharly/spec#666 (`os_override` with the whole #Content) and does not exist at the release that retired the list. Leave this document un-migrated until #666 lands, and then move the entry under `os_override:` by hand.", name))
	}
	body := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	oneshot := false
	for i := 0; i+1 < len(entry.Content); i += 2 {
		k, v := entry.Content[i], entry.Content[i+1]
		switch k.Value {
		case "name":
			// the map key
		case "exec":
			setMappingField(body, "exec", scalarNode(homeNeutral(v.Value)))
		case "env":
			env := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			for j := 0; j+1 < len(v.Content); j += 2 {
				env.Content = append(env.Content, scalarNode(v.Content[j].Value), scalarNode(homeNeutral(v.Content[j+1].Value)))
			}
			setMappingField(body, "env", env)
		case "restart":
			switch v.Value {
			case "no":
				setMappingField(body, "restart", scalarNode("never"))
			case "on-failure":
				setMappingField(body, "restart", scalarNode("on_failure"))
			default:
				setMappingField(body, "restart", scalarNode(v.Value))
			}
		case "type":
			oneshot = v.Value == "oneshot"
		case "working_directory":
			w := v.Value
			if !strings.HasPrefix(w, "/") {
				panic(fmt.Sprintf("cannot migrate service %q: `working_directory: %s` is home-relative, and `working_dir` is an absolute path — the same command under a different form would run in the wrong directory. Rewrite the entry as `exec: sh -c 'cd %s && exec <command>'` first, then re-run `charly migrate`.", name, w, homeNeutral(w)))
			}
			setMappingField(body, "working_dir", scalarNode(w))
		case "stop_timeout":
			// DESIGN's #Duration needs its unit; the retired field took a bare count of seconds,
			// quoted or not.
			if isDigits(v.Value) {
				setMappingField(body, "stop_timeout", scalarNode(v.Value+"s"))
			} else {
				setMappingField(body, "stop_timeout", scalarNode(v.Value))
			}
		case "after":
			after := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
			for _, a := range v.Content {
				after.Content = append(after.Content, scalarNode(strings.TrimSuffix(a.Value, ".target")))
			}
			setMappingField(body, "after", after)
		case "user":
			// A numeric user — quoted or not — is the box user, which is the default and is not
			// a #Name.
			if isDigits(v.Value) {
				continue
			}
			setMappingField(body, "user", scalarNode(v.Value))
		case "scope":
			setMappingField(body, "scope", scalarNode(v.Value))
		case "use_packaged", "enable", "auto_start", "priority", "stdout", "start_sec",
			"start_retry", "exit_code", "wait_for", "kind", "events", "before", "wanted_by",
			"overrides", "exec_start_pre", "exec_start_post":
			// dropped: the release has no such field (see the file comment).
		default:
			// An unknown field is left for the schema to refuse by name, rather than dropped
			// silently.
			setMappingField(body, k.Value, v)
		}
	}
	if oneshot {
		setMappingField(body, "restart", scalarNode("never"))
	}
	return body
}

// homeNeutral rewrites supervisord's home token to the shell form every init reads (D-CANDY-3).
func homeNeutral(s string) string { return strings.ReplaceAll(s, "%(ENV_HOME)s", "$HOME") }

// setMappingField sets key on a mapping node, replacing an existing value in place.
func setMappingField(m *yaml.Node, key string, val *yaml.Node) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content[i+1] = val
			return
		}
	}
	m.Content = append(m.Content, scalarNode(key), val)
}

// hasDirectKey reports whether a mapping carries a direct child of that name, whatever its value's
// kind (a retired `distro:` is authored as a list).
func hasDirectKey(m *yaml.Node, key string) bool {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return true
		}
	}
	return false
}

// scalarField returns the scalar value of a direct child key, or "".
func scalarField(m *yaml.Node, key string) string {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key && m.Content[i+1].Kind == yaml.ScalarNode {
			return m.Content[i+1].Value
		}
	}
	return ""
}

// isDigits reports whether every rune is an ASCII digit (never empty).
func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func scalarNode(v string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v}
}
