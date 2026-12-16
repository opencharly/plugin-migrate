package migrate

import (
	"os"
	"testing"

	"go.yaml.in/yaml/v4"
)

func overlayDoc(t *testing.T, f adoptFixture) map[string]map[string]any {
	t.Helper()
	data, err := os.ReadFile(f.overlay)
	if err != nil {
		t.Fatal(err)
	}
	doc := map[string]map[string]any{}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatalf("the overlay does not parse: %v\n%s", err, data)
	}
	return doc
}

func nodeType(doc map[string]map[string]any, name string) any {
	body, _ := doc[name]["volume"].(map[string]any)
	return body["type"]
}

// TestPlaceAdoptedVolumes_WritesTheNodeOfAnAdoptedName: a deployment the released step already
// rewrote (a name, no node) gets the node, and so does one adopted in this same run; a second run
// changes nothing.
func TestPlaceAdoptedVolumes_WritesTheNodeOfAnAdoptedName(t *testing.T) {
	overlay := "old:\n  pod:\n    image: ghcr.io/opencharly/old\n    mount:\n      data: {path: /data, name: old-data}\n" + adoptOverlay
	f := newAdoptFixture(t, adoptProject, overlay, map[string]string{"charly-app.container": adoptUnit})
	out, changed := f.run(t, false)
	if !changed {
		t.Fatalf("expected nodes to be written; output:\n%s", out)
	}
	doc := overlayDoc(t, f)
	for _, name := range []string{"old-data", "app-data", "app-models"} {
		if got := nodeType(doc, name); got != "volume" {
			t.Errorf("node %s type = %v, want volume; output:\n%s", name, got, out)
		}
		body, _ := doc[name]["volume"].(map[string]any)
		if got := body["description"]; got != "The engine volume charly-"+name {
			t.Errorf("node %s description = %v: every node has one (D-KIND-3)", name, got)
		}
	}
	if out, changed := f.run(t, false); changed {
		t.Errorf("a second run changed the documents:\n%s", out)
	}
}

// TestPlaceAdoptedVolumes_LeavesWhatItDidNotWrite: a name of another form, an entry that places
// itself and a name that already has a node are left as they are.
func TestPlaceAdoptedVolumes_LeavesWhatItDidNotWrite(t *testing.T) {
	overlay := "app:\n  pod:\n    image: ghcr.io/opencharly/app\n    mount:\n" +
		"      models: {path: /models, name: shared-models}\n" +
		"      cache: {path: /cache, name: app-cache, type: bind}\n" +
		"      data: {path: /data, name: app-data}\n" +
		"app-data:\n  volume:\n    type: bind\n"
	f := newAdoptFixture(t, adoptProject, overlay, nil)
	f.run(t, false)
	doc := overlayDoc(t, f)
	for _, name := range []string{"shared-models", "app-cache"} {
		if _, ok := doc[name]; ok {
			t.Errorf("a node %s was written for a name this step does not own", name)
		}
	}
	if got := nodeType(doc, "app-data"); got != "bind" {
		t.Errorf("the written node app-data type = %v, want bind kept", got)
	}
}
