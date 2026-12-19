package migrate

import (
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

func parseDoc(t *testing.T, src string) *yaml.Node {
	t.Helper()
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(src), &doc); err != nil {
		t.Fatalf("parse fixture: %v", err)
	}
	return &doc
}

func renderDoc(t *testing.T, doc *yaml.Node) string {
	t.Helper()
	out, err := yaml.Marshal(doc)
	if err != nil {
		t.Fatalf("render doc: %v", err)
	}
	return string(out)
}

// TestStripDeployVolumePath proves the volume-sharing cutover's local rewrite: a deploy
// substrate's own `volume:` list loses its retired `path`, while a CANDY's layer volume —
// the authoritative container path this cutover moves TO — keeps it, and a repeated pass
// is a no-op.
func TestStripDeployVolumePath(t *testing.T) {
	src := `app:
  pod:
    image: app
    volume:
      - name: data
        type: bind
        host: /srv/data
        path: /var/lib/app
      - name: cache
        type: volume
        path: /var/cache/app
layer:
  candy:
    volume:
      - name: models
        path: /models
        sharing: shared
`
	doc := parseDoc(t, src)
	if !stripDeployVolumePath(doc) {
		t.Fatal("stripDeployVolumePath reported no change on a deploy carrying volume paths")
	}
	got := renderDoc(t, doc)
	if strings.Contains(got, "path: /var/lib/app") || strings.Contains(got, "path: /var/cache/app") {
		t.Errorf("a deploy volume still carries path:\n%s", got)
	}
	if !strings.Contains(got, "path: /models") {
		t.Errorf("the candy layer's authoritative path was removed:\n%s", got)
	}
	if !strings.Contains(got, "host: /srv/data") {
		t.Errorf("a placement's non-path keys must be preserved:\n%s", got)
	}
	if stripDeployVolumePath(doc) {
		t.Error("a second pass must be a no-op (idempotency)")
	}
}

// TestStripDeployVolumePath_NoVolume proves a deploy without a volume list, and a document
// with no deploy substrate, are untouched.
func TestStripDeployVolumePath_NoVolume(t *testing.T) {
	for _, src := range []string{
		"app:\n  pod:\n    image: app\n",
		"layer:\n  candy:\n    volume:\n      - name: m\n        path: /models\n",
	} {
		doc := parseDoc(t, src)
		if stripDeployVolumePath(doc) {
			t.Errorf("unexpected change for:\n%s", src)
		}
	}
}

// TestStripDeployVolumePath_DeclarativeOpOverStrips is the R12 candidate comparison, and it
// ASSERTS both arms rather than logging them. A document-wide `delete_key path` (candidate A)
// reaches the volume list items and strips BOTH the deploy placement's retired path AND a candy's
// layer path — the authoritative container path this cutover moves TO — so it is rejected on
// measured behavior. The scoped hook (candidate B) removes the deploy path and keeps the layer
// path.
func TestStripDeployVolumePath_DeclarativeOpOverStrips(t *testing.T) {
	src := `app:
  pod:
    volume:
      - name: data
        path: /var/lib/app
layer:
  candy:
    volume:
      - name: models
        path: /models
`
	opDoc := parseDoc(t, src)
	applyOp(opDoc, migrationOp{Op: "delete_key", Key: "path"})
	opGot := renderDoc(t, opDoc)
	t.Logf("candidate A (delete_key path): deploy path present=%v, layer path present=%v",
		strings.Contains(opGot, "path: /var/lib/app"), strings.Contains(opGot, "path: /models"))
	if strings.Contains(opGot, "path: /var/lib/app") {
		t.Error("candidate A unexpectedly left the deploy placement path — re-check the rationale")
	}
	if strings.Contains(opGot, "path: /models") {
		t.Error("candidate A unexpectedly kept the candy layer path — the rejection rationale no longer holds")
	}
	t.Log("candidate A rejected: it also strips the candy layer path")

	hookDoc := parseDoc(t, src)
	stripDeployVolumePath(hookDoc)
	got := renderDoc(t, hookDoc)
	if strings.Contains(got, "path: /var/lib/app") {
		t.Errorf("candidate B left the deploy placement's retired path:\n%s", got)
	}
	if !strings.Contains(got, "path: /models") {
		t.Errorf("candidate B stripped the candy layer path:\n%s", got)
	}
	t.Log("candidate B winner: deploy path removed, layer path kept")
}
