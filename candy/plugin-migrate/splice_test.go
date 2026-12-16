package migrate

import (
	"reflect"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

const spliceSource = `# header

repo: example.com/x

# the first node
first:
    candy:
        description: >-
            A folded description that the author
            wrapped by hand.
        volume:
            - name: data
              path: ~/.data
        plan:
            - check: it runs
              command: |
                  set -eu

                  true

# the second node
second:
    candy: {description: flow}
`

// edit parses the source, applies f to its root mapping and splices.
func edit(t *testing.T, src string, f func(root *yaml.Node)) string {
	t.Helper()
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(src), &doc); err != nil {
		t.Fatal(err)
	}
	f(doc.Content[0])
	out, err := spliceDocs([]byte(src), []*yaml.Node{&doc})
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func at(n *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

func TestSpliceKeepsUntouchedBytes(t *testing.T) {
	if got := edit(t, spliceSource, func(*yaml.Node) {}); got != spliceSource {
		t.Fatalf("an unchanged tree rewrote the file:\n%s", got)
	}
}

func TestSpliceRewritesOnlyTheChange(t *testing.T) {
	for name, c := range map[string]struct {
		f        func(root *yaml.Node)
		old, new string
	}{
		"replaced entry": {
			func(r *yaml.Node) {
				body := at(at(r, "first"), "candy")
				body.Content[2] = scalar("mount")
				body.Content[3] = &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{scalar("data"), scalar("{}")}}
			},
			"        volume:\n            - name: data\n              path: ~/.data\n",
			"        mount:\n            data: '{}'\n",
		},
		"renamed key": {
			func(r *yaml.Node) { at(at(r, "first"), "candy").Content[2].Value = "mount" },
			"        volume:\n", "        mount:\n",
		},
		"nested scalar in a sequence item": {
			func(r *yaml.Node) { at(at(at(r, "first"), "candy"), "volume").Content[0].Content[3].Value = "~/.other" },
			"path: ~/.data", "path: ~/.other",
		},
		"item's first key": {
			func(r *yaml.Node) { at(at(at(r, "first"), "candy"), "volume").Content[0].Content[1].Value = "cache" },
			"- name: data", "- name: cache",
		},
		"deleted entry": {
			func(r *yaml.Node) {
				body := at(at(r, "first"), "candy")
				body.Content = append(body.Content[:2], body.Content[4:]...)
			},
			"        volume:\n            - name: data\n              path: ~/.data\n", "",
		},
		"appended entry": {
			func(r *yaml.Node) {
				body := at(at(r, "first"), "candy")
				body.Content = append(body.Content, scalar("status"), scalar("working"))
			},
			"                  true\n", "                  true\n        status: working\n",
		},
		"flow mapping": {
			func(r *yaml.Node) { at(at(r, "second"), "candy").Content[1].Value = "changed" },
			"candy: {description: flow}", "candy: {description: changed}",
		},
	} {
		t.Run(name, func(t *testing.T) {
			want := strings.Replace(spliceSource, c.old, c.new, 1)
			if got := edit(t, spliceSource, c.f); got != want {
				t.Errorf("got:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

func TestSpliceMultiDocument(t *testing.T) {
	src := "a: 1   # one\n---\nb:   2\n"
	var first, second yaml.Node
	dec := yaml.NewDecoder(strings.NewReader(src))
	if err := dec.Decode(&first); err != nil {
		t.Fatal(err)
	}
	if err := dec.Decode(&second); err != nil {
		t.Fatal(err)
	}
	second.Content[0].Content[1].Value = "3"
	out, err := spliceDocs([]byte(src), []*yaml.Node{&first, &second})
	if err != nil {
		t.Fatal(err)
	}
	if want := "a: 1   # one\n---\nb: 3\n"; string(out) != want {
		t.Fatalf("got %q want %q", out, want)
	}
}

// An item's dash may sit on its own line above the first key, followed by a comment
// that holds a hyphen of its own. The dash stays when that key goes.
func TestSpliceKeepsAnItemsDash(t *testing.T) {
	src := "plan:\n    - check: one\n      id: a\n    - # a build-context check\n      check: two\n      id: b\n"
	got := edit(t, src, func(r *yaml.Node) {
		item := at(r, "plan").Content[1]
		item.Content = item.Content[2:]
	})
	var want, have any
	if err := yaml.Unmarshal([]byte("plan:\n    - {check: one, id: a}\n    - {id: b}\n"), &want); err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal([]byte(got), &have); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(have, want) || !strings.HasPrefix(got, "plan:\n    - check: one\n      id: a\n    - ") {
		t.Fatalf("got:\n%s", got)
	}
}

// A stream's markers are found with either line ending, so each document keeps its
// own bytes.
func TestSpliceCRLFStream(t *testing.T) {
	src := "a: 1\r\n---\r\nb: 2\r\n"
	var first, second yaml.Node
	dec := yaml.NewDecoder(strings.NewReader(src))
	if err := dec.Decode(&first); err != nil {
		t.Fatal(err)
	}
	if err := dec.Decode(&second); err != nil {
		t.Fatal(err)
	}
	first.Content[0].Content[1].Value = "3"
	out, err := spliceDocs([]byte(src), []*yaml.Node{&first, &second})
	if err != nil {
		t.Fatal(err)
	}
	if want := "a: 3\r\n---\r\nb: 2\r\n"; string(out) != want {
		t.Fatalf("got %q want %q", out, want)
	}
}

// A root that is not a block collection on both sides is the changed value itself.
func TestSpliceEncodesAnUnwalkableRootWhole(t *testing.T) {
	got := edit(t, "{a: 1}\n", func(r *yaml.Node) { r.Content[1].Value = "2" })
	if got != "{a: 2}\n" {
		t.Fatalf("got %q", got)
	}
}
