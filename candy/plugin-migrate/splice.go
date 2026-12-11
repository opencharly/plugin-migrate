package migrate

import (
	"bytes"
	"fmt"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// The migration writer. A rewritten document keeps the author's bytes: it is the
// original file with only the changed entries encoded anew. The writer compares a
// fresh decode of the file with the transformed tree, so a transform needs no
// position bookkeeping. An entry that is equal in both is copied; a changed block
// collection is walked; anything else is encoded at the entry's own column.

// splicer renders one document segment of the original file.
type splicer struct {
	lines []string // the segment's lines, newline-terminated
	step  int      // the segment's own indent width
}

// entry is one mapping pair (key and value) or one sequence item (value only).
type entry struct {
	key, val *yaml.Node
}

// head is the node that carries the entry's position and head comment.
func (e entry) head() *yaml.Node {
	if e.key != nil {
		return e.key
	}
	return e.val
}

// spliceDocs renders the transformed documents over the original bytes.
func spliceDocs(data []byte, docs []*yaml.Node) ([]byte, error) {
	segments := documentSegments(data)
	if len(segments) != len(docs) {
		return nil, fmt.Errorf("splicing: %d document segment(s) for %d document(s)", len(segments), len(docs))
	}
	var out strings.Builder
	for i, seg := range segments {
		var before yaml.Node
		if err := yaml.Unmarshal([]byte(strings.Join(seg.body, "")), &before); err != nil {
			return nil, fmt.Errorf("splicing document %d: %w", i+1, err)
		}
		out.WriteString(seg.marker)
		s := splicer{lines: seg.body, step: indentStep(&before)}
		if sameNode(&before, docs[i]) {
			out.WriteString(strings.Join(seg.body, ""))
			continue
		}
		if len(before.Content) == 1 && len(docs[i].Content) == 1 {
			if text, ok := s.collection(before.Content[0], docs[i].Content[0], 0, len(seg.body)); ok {
				out.WriteString(text)
				continue
			}
		}
		text, err := s.encode(docs[i])
		if err != nil {
			return nil, err
		}
		out.WriteString(text)
	}
	result := []byte(out.String())
	if err := sameData(result, docs); err != nil {
		return nil, err
	}
	return result, nil
}

type segment struct {
	marker string // the `---` line that opens the document, if any
	body   []string
}

// documentSegments splits a YAML stream at its document markers, keeping only the
// segments the decoder yields a document for.
func documentSegments(data []byte) []segment {
	var all []segment
	cur := segment{}
	for _, line := range strings.SplitAfter(string(data), "\n") {
		if line == "---\n" || strings.HasPrefix(line, "--- ") {
			all = append(all, cur)
			cur = segment{marker: line}
			continue
		}
		if line != "" {
			cur.body = append(cur.body, line)
		}
	}
	all = append(all, cur)
	// A leading segment holding only comments and blanks belongs to the first marker.
	if len(all) > 1 && blankOrComment(all[0].body) {
		all[1].marker = strings.Join(all[0].body, "") + all[1].marker
		all = all[1:]
	}
	return all
}

func blankOrComment(lines []string) bool {
	for _, l := range lines {
		if t := strings.TrimSpace(l); t != "" && !strings.HasPrefix(t, "#") {
			return false
		}
	}
	return true
}

// collection renders the block mapping or sequence `after` over lines[start:end],
// which hold `before`. ok is false when the pair cannot be walked entry by entry;
// the caller then encodes the entry that holds it.
func (s splicer) collection(before, after *yaml.Node, start, end int) (string, bool) {
	if before.Kind != after.Kind || (before.Kind != yaml.MappingNode && before.Kind != yaml.SequenceNode) {
		return "", false
	}
	if before.Style&yaml.FlowStyle != 0 || after.Style&yaml.FlowStyle != 0 || len(before.Content) == 0 || len(after.Content) == 0 {
		return "", false
	}
	olds, news := entries(before), entries(after)
	starts := make([]int, len(olds))
	cols := make([]int, len(olds))
	for i, e := range olds {
		line, col := e.head().Line-1, e.head().Column-1
		if before.Kind == yaml.SequenceNode {
			var ok bool
			if line, col, ok = s.dash(line, col); !ok {
				return "", false
			}
		}
		if line < start || line >= end {
			return "", false
		}
		floor := start
		if i > 0 {
			floor = olds[i-1].head().Line
		}
		for line > floor && s.isLead(line-1, col) {
			line--
		}
		starts[i], cols[i] = line, col
	}
	starts[0] = start
	// Comments and blanks that close the collection belong to no entry and stay.
	body := end
	for body > olds[len(olds)-1].head().Line && s.isLead(body-1, cols[0]) {
		body--
	}
	tail := strings.Join(s.lines[body:end], "")
	end = body
	// A sequence item's mapping starts at the parent's dash, and its first entry
	// carries that dash on its line or in its lead; it must stay first and keep it.
	dashed := before.Kind == yaml.MappingNode && strings.HasPrefix(strings.TrimSpace(s.lines[start]), "-")
	match := matchEntries(olds, news)
	if dashed && (match[0] != 0 || olds[0].head().HeadComment != news[0].head().HeadComment) {
		return "", false
	}
	var out strings.Builder
	for n, e := range news {
		i := match[n]
		if i < 0 {
			text, err := s.entryText(before.Kind, e, s.pad(cols[0]), true)
			if err != nil {
				return "", false
			}
			out.WriteString(text)
			continue
		}
		stop := end
		if i+1 < len(olds) {
			stop = starts[i+1]
		}
		text, ok := s.changed(before.Kind, olds[i], e, starts[i], stop, cols[i])
		if !ok {
			return "", false
		}
		out.WriteString(terminated(text))
	}
	return out.String() + tail, true
}

// changed renders one entry that exists on both sides, whose old text is lines[start:stop].
func (s splicer) changed(kind yaml.Kind, old, new entry, start, stop, col int) (string, bool) {
	text := strings.Join(s.lines[start:stop], "")
	sameKey := old.key == nil || sameNode(old.key, new.key)
	if sameKey && sameNode(old.val, new.val) {
		return text, true
	}
	keyLine := old.head().Line - 1
	if kind == yaml.SequenceNode {
		var ok bool
		if keyLine, _, ok = s.dash(keyLine, old.head().Column-1); !ok {
			return "", false
		}
	}
	// A renamed plain key with an unchanged value is a one-token edit.
	if !sameKey && sameNode(old.val, new.val) {
		line, at := s.lines[keyLine], old.key.Column-1
		renamed := *old.key
		renamed.Value = new.key.Value
		if sameNode(&renamed, new.key) && old.key.Style == 0 && strings.HasPrefix(line[at:], old.key.Value+":") {
			return strings.Join(s.lines[start:keyLine], "") + line[:at] + new.key.Value + line[at+len(old.key.Value):] +
				strings.Join(s.lines[keyLine+1:stop], ""), true
		}
	}
	// Walk into a block collection that keeps its key.
	if sameKey && len(old.val.Content) > 0 && old.val.Line-1 > keyLine {
		if inner, ok := s.collection(old.val, new.val, keyLine+1, stop); ok {
			return strings.Join(s.lines[start:keyLine+1], "") + inner, true
		}
	}
	if kind == yaml.SequenceNode && old.val.Line-1 == keyLine {
		if inner, ok := s.collection(old.val, new.val, keyLine, stop); ok {
			return strings.Join(s.lines[start:keyLine], "") + inner, true
		}
	}
	// Encode the entry, keeping the author's lead lines when its comment is unchanged.
	prefix := s.lines[keyLine][:col]
	keepLead := old.head().HeadComment == new.head().HeadComment
	lead := s.lines[start:keyLine]
	if !keepLead {
		lead = leadingBlanks(lead)
	}
	encoded, err := s.entryText(kind, new, prefix, !keepLead)
	if err != nil {
		return "", false
	}
	return strings.Join(lead, "") + encoded, true
}

// entryText encodes one entry; its first line takes prefix, the rest the same width.
func (s splicer) entryText(kind yaml.Kind, e entry, prefix string, withHead bool) (string, error) {
	head := *e.head()
	if !withHead {
		head.HeadComment = "" // the author's lead lines are copied instead
	}
	head.FootComment = "" // the collection's closing lines are copied instead
	wrap := &yaml.Node{Kind: kind, Content: []*yaml.Node{&head}}
	if e.key != nil {
		wrap.Content = []*yaml.Node{&head, e.val}
	}
	text, err := s.encode(wrap)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	first := true
	for _, line := range strings.SplitAfter(text, "\n") {
		switch {
		case line == "" || line == "\n":
		case first && !strings.HasPrefix(strings.TrimSpace(line), "#"):
			out.WriteString(prefix)
			first = false
		default:
			out.WriteString(s.pad(len(prefix)))
		}
		out.WriteString(line)
	}
	return out.String(), nil
}

func (s splicer) encode(n *yaml.Node) (string, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(s.step)
	if err := enc.Encode(n); err != nil {
		return "", fmt.Errorf("splicing: %w", err)
	}
	if err := enc.Close(); err != nil {
		return "", fmt.Errorf("splicing: %w", err)
	}
	return buf.String(), nil
}

func (s splicer) pad(n int) string { return strings.Repeat(" ", n) }

// dash finds the `-` that opens the sequence item whose content starts at (line, col):
// the nearest line at or above whose leading run of `- ` markers reaches left of col.
func (s splicer) dash(line, col int) (int, int, bool) {
	for l := line; l >= 0 && l < len(s.lines); l-- {
		text, at := s.lines[l], -1
		for i := 0; i < len(text) && (l != line || i < col); i++ {
			if text[i] == '-' && (i+1 == len(text) || text[i+1] == ' ' || text[i+1] == '\n') {
				at = i
			} else if text[i] != ' ' {
				break
			}
		}
		if at >= 0 {
			return l, at, true
		}
	}
	return 0, 0, false
}

// isLead reports a blank line, or a comment no deeper than the entry it precedes.
func (s splicer) isLead(line, col int) bool {
	t := strings.TrimLeft(s.lines[line], " ")
	if strings.TrimSpace(t) == "" {
		return true
	}
	return strings.HasPrefix(t, "#") && len(s.lines[line])-len(t) <= col
}

func leadingBlanks(lines []string) []string {
	n := 0
	for n < len(lines) && strings.TrimSpace(lines[n]) == "" {
		n++
	}
	return lines[:n]
}

func terminated(text string) string {
	if text == "" || strings.HasSuffix(text, "\n") {
		return text
	}
	return text + "\n"
}

func entries(n *yaml.Node) []entry {
	var out []entry
	if n.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(n.Content); i += 2 {
			out = append(out, entry{n.Content[i], n.Content[i+1]})
		}
		return out
	}
	for _, c := range n.Content {
		out = append(out, entry{val: c})
	}
	return out
}

// matchEntries pairs each new entry with the old one it came from, -1 for none:
// by key (or, for items, equal content), then a renamed key by equal value, then
// by order: an entry replaced in place.
func matchEntries(olds, news []entry) []int {
	match := make([]int, len(news))
	used := make([]bool, len(olds))
	for n := range match {
		match[n] = -1
	}
	pair := func(same func(o, e entry) bool) {
		for n, e := range news {
			if match[n] >= 0 {
				continue
			}
			i := slices.IndexFunc(olds, func(o entry) bool { return same(o, e) })
			for i >= 0 && used[i] {
				next := slices.IndexFunc(olds[i+1:], func(o entry) bool { return same(o, e) })
				if next < 0 {
					i = -1
					break
				}
				i += next + 1
			}
			if i >= 0 {
				match[n], used[i] = i, true
			}
		}
	}
	pair(func(o, e entry) bool {
		if e.key != nil {
			return o.key.Value == e.key.Value
		}
		return sameNode(o.val, e.val)
	})
	pair(func(o, e entry) bool {
		if e.key != nil {
			return sameNode(o.val, e.val)
		}
		return false
	})
	next := 0
	for n := range news {
		if match[n] >= 0 {
			next = match[n] + 1
			continue
		}
		if next < len(olds) && !used[next] {
			match[n], used[next] = next, true
			next++
		}
	}
	return match
}

// sameNode compares two trees as authored: data, style and comments.
func sameNode(a, b *yaml.Node) bool {
	return a.Kind == b.Kind && a.Style == b.Style && a.ShortTag() == b.ShortTag() && a.Value == b.Value &&
		a.Anchor == b.Anchor && a.HeadComment == b.HeadComment && a.LineComment == b.LineComment &&
		a.FootComment == b.FootComment && slices.EqualFunc(a.Content, b.Content, sameNode)
}

// sameData fails unless the written bytes decode to the transformed documents.
func sameData(result []byte, docs []*yaml.Node) error {
	dec := yaml.NewDecoder(bytes.NewReader(result))
	for i, want := range docs {
		var got yaml.Node
		if err := dec.Decode(&got); err != nil {
			return fmt.Errorf("splicing: document %d does not decode: %w", i+1, err)
		}
		var a, b any
		if err := got.Decode(&a); err != nil {
			return fmt.Errorf("splicing: document %d: %w", i+1, err)
		}
		if err := want.Decode(&b); err != nil {
			return fmt.Errorf("splicing: document %d: %w", i+1, err)
		}
		x, errX := yaml.Marshal(a)
		y, errY := yaml.Marshal(b)
		if errX != nil || errY != nil || !bytes.Equal(x, y) {
			return fmt.Errorf("splicing: document %d differs from the migrated tree", i+1)
		}
	}
	return nil
}

// indentStep is the document's own indent width: the first nested block mapping's.
func indentStep(n *yaml.Node) int {
	if n.Kind == yaml.MappingNode && n.Style&yaml.FlowStyle == 0 {
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			if v.Kind == yaml.MappingNode && v.Style&yaml.FlowStyle == 0 && len(v.Content) > 0 && v.Content[0].Column > k.Column {
				return v.Content[0].Column - k.Column
			}
		}
	}
	for _, c := range n.Content {
		if step := indentStep(c); step != 4 {
			return step
		}
	}
	return 4
}
