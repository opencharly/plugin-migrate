package migrate

import (
	"fmt"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v4"
)

// reshape_service_list_to_map.go — a candy's `service:` is a MAP keyed by each service's name
// (DESIGN.cue `#Content.service: {[#Name]: #Service}`; D-SCH-1 has the shape defined once, in CUE),
// and a document that writes the list form (`- name: sshd`) is converted to it.
//
// The map carries what DESIGN's `#Service` carries:
//   - `name`                → the map KEY.
//   - `use_packaged`        → dropped: an entry with no `exec` is the unit the OS package ships.
//   - `enable`, `auto_start` → dropped when `true` (declaring a service is enabling it); a
//     `false` value is REFUSED — the map has no field for a declared service the candy does
//     not enable.
//   - `working_directory`   → `working_dir` when it is an absolute path; a home-relative one is
//     REFUSED (panic) — `working_dir` is an #AbsPath, and the same command
//     under another directory is a different service.
//   - `restart`             → `no`→`never`, `on-failure`→`on_failure`, `always` unchanged.
//   - `type: oneshot`       → `restart: never`; any other `type` value is dropped (#Service has
//     no `type`).
//   - `stop_timeout`        → a bare count of seconds gains its unit (DESIGN's #Duration).
//   - `exec`, `env`         → every `%(ENV_NAME)s` becomes `$NAME` (D-CANDY-3: a service string
//     is init-neutral); any other `%(…)s` specifier is REFUSED, as it is supervisord's and has no
//     shell form here.
//   - `after`               → a `.target` suffix is dropped (#NameSet holds words).
//   - `priority`, `stdout`, `start_sec`, `start_retry`, `exit_code`, `wait_for`, `kind`,
//     `events`, `before`, `wanted_by`, `overrides`, `exec_start_pre`, `exec_start_post` →
//     dropped: #Service carries no such field, and each has its own replacement in the
//     document's own shape (`after` ordering, the `log` method, a ready check, a start script).
//   - `distro`              → REFUSED (panic): a per-`os` service is `os_override`'s, whose
//     value is the whole `#Content` (§16.1), and that form is not in the
//     schema; a guess here would pick a per-OS meaning silently.
//
// Idempotent: a `service:` already authored as a MAPPING is untouched. Two list entries with the
// same `name` (the packaged unit and its exec twin) become one map entry, later fields winning.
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
			// and is left alone; a SEQUENCE of named entries is the list form this hook converts.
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
// shape of a service list, and never the shape of any other `service:` value.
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
	index := map[string]int{} // name → the BODY offset in out.Content
	for _, entry := range seq.Content {
		name := scalarField(entry, "name")
		body := serviceEntryBody(name, entry)
		if off, seen := index[name]; seen {
			// off is the BODY offset, so a later entry merges into the map entry itself.
			for j := 0; j+1 < len(body.Content); j += 2 {
				setMappingField(out.Content[off], body.Content[j].Value, body.Content[j+1])
			}
			continue
		}
		out.Content = append(out.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: name}, body)
		index[name] = len(out.Content) - 1
	}
	out.HeadComment = seq.HeadComment
	return out
}

// serviceEntryBody converts one list entry into the body DESIGN's #Service carries.
func serviceEntryBody(name string, entry *yaml.Node) *yaml.Node {
	if hasDirectKey(entry, "distro") {
		panic(fmt.Sprintf("cannot migrate service %q: it carries `distro:`, and a per-`os` service belongs under `os_override:` with the whole `#Content` (§16.1), which the schema does not carry yet. Move this entry under `os_override:` when it does.", name))
	}
	body := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	oneshot := false
	for i := 0; i+1 < len(entry.Content); i += 2 {
		k, v := entry.Content[i], entry.Content[i+1]
		switch k.Value {
		case "name":
			// the map key
		case "exec":
			setMappingField(body, "exec", scalarNode(initNeutral(name, "exec", v.Value)))
		case "env":
			env := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			for j := 0; j+1 < len(v.Content); j += 2 {
				env.Content = append(env.Content, scalarNode(v.Content[j].Value), scalarNode(initNeutral(name, "env "+v.Content[j].Value, v.Content[j+1].Value)))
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
				panic(fmt.Sprintf("cannot migrate service %q: `working_directory: %s` is home-relative, and `working_dir` is an absolute path (#AbsPath); the same command under another directory is a different service. Rewrite the entry as `exec: sh -c 'cd %s && exec <command>'` first, then re-run `charly migrate`.", name, w, initNeutral(name, "working_directory", w)))
			}
			setMappingField(body, "working_dir", scalarNode(initNeutral(name, "working_directory", w)))
		case "stop_timeout":
			// DESIGN's #Duration needs its unit; the list form writes a bare count of seconds,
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
		case "enable", "auto_start":
			// Declaring a service IS enabling it, so the true value carries no information; a
			// false one says something the map cannot, and is refused rather than dropped.
			if v.Value == "false" {
				panic(fmt.Sprintf("cannot migrate service %q: `%s: false` declares a service the candy does not enable, and the map has no field for that. Remove the entry, or enable it, then re-run `charly migrate`.", name, k.Value))
			}
		case "use_packaged", "priority", "stdout", "start_sec",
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

// envToken matches supervisord's environment token, `%(ENV_NAME)s`; anySpecifier matches every
// `%(…)s` specifier a service string might carry.
var (
	envToken     = regexp.MustCompile(`%\(ENV_([A-Za-z_][A-Za-z0-9_]*)\)s`)
	anySpecifier = regexp.MustCompile(`%\([^)]*\)s`)
)

// initNeutral rewrites every environment token to the shell form every init reads, and refuses
// any other `%(…)s` specifier: a service string is init-neutral (D-CANDY-3), and a supervisord
// token this hook cannot express is a service whose command would change silently.
func initNeutral(name, where, s string) string {
	if rest := anySpecifier.FindAllString(s, -1); rest != nil {
		for _, tok := range rest {
			if !envToken.MatchString(tok) {
				panic(fmt.Sprintf("cannot migrate service %q: %s carries the supervisord specifier %s, and a service string is init-neutral (D-CANDY-3). Rewrite it as the shell form the init reads, then re-run `charly migrate`.", name, where, tok))
			}
		}
	}
	return envToken.ReplaceAllString(s, "$$$1")
}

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
// kind (a `distro:` is authored as a list).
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
