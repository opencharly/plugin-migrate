package migrate

import (
	"strings"
	"testing"
)

// TestReshapeCandyVolumeMount proves the mount-point cutover's candy rewrite (D-VOL-1): a candy's
// `volume:` list becomes its `mount:` map at the same position, its comments kept; a shared store
// keeps `lease: shared` and becomes the candy's default mount naming the store `<candy>-<key>`; an
// exclusive or unmarked one is just a mount point, `exclusive` by default; a `$HOME` path takes the
// `~/` form; and a deployment's own `volume:` list is untouched.
func TestReshapeCandyVolumeMount(t *testing.T) {
	src := `comfyui:
  candy:
    description: An image generator.
    volume:
      # The model store is shared.
      - name: comfyui-models
        path: /home/user/ComfyUI/models
        sharing: shared
      # The application state stays exclusive.
      - name: comfyui
        path: "~/ComfyUI"
        sharing: exclusive
      - name: cache
        path: $HOME/.cache
    port: [8188]
comfyui-pod:
  pod:
    from: comfyui
    volume:
      - name: comfyui-models
        type: bind
        host: ~/models
`
	doc := parseDoc(t, src)
	if !reshapeCandyVolumeMount(doc) {
		t.Fatal("reshapeCandyVolumeMount reported no change on a candy carrying volume:")
	}
	got := renderDoc(t, doc)
	want := `comfyui:
    candy:
        description: An image generator.
        mount:
            # The model store is shared.
            comfyui-models: {path: /home/user/ComfyUI/models, lease: shared}
            # The application state stays exclusive.
            comfyui: {path: ~/ComfyUI}
            cache: {path: ~/.cache}
        port: [8188]
        default:
            mount:
                comfyui-models: {name: comfyui-comfyui-models}
comfyui-pod:
    pod:
        from: comfyui
        volume:
            - name: comfyui-models
              type: bind
              host: ~/models
`
	if got != want {
		t.Errorf("rewrite mismatch\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
	if reshapeCandyVolumeMount(doc) {
		t.Errorf("a second pass changed the document again:\n%s", renderDoc(t, doc))
	}
}

// TestReshapeCandyVolumeMountMerges proves an existing `mount:` and `default:` are merged into,
// never overwritten: an entry already there wins over the list item of the same name.
func TestReshapeCandyVolumeMountMerges(t *testing.T) {
	src := `app:
  candy:
    mount:
      data: {path: /srv/data, lease: exclusive}
    volume:
      - name: data
        path: /old/data
      - name: models
        path: /models
        sharing: shared
    default:
      publish: {web: {port: 8080}}
`
	doc := parseDoc(t, src)
	if !reshapeCandyVolumeMount(doc) {
		t.Fatal("no change on a candy carrying volume:")
	}
	got := renderDoc(t, doc)
	for _, w := range []string{
		"data: {path: /srv/data, lease: exclusive}",
		"models: {path: /models, lease: shared}",
		"models: {name: app-models}",
		"publish: {web: {port: 8080}}",
	} {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in:\n%s", w, got)
		}
	}
	if strings.Contains(got, "/old/data") || strings.Contains(got, "volume:") {
		t.Errorf("the list survived or overwrote an existing mount point:\n%s", got)
	}
	if strings.Count(got, "mount:") != 2 {
		t.Errorf("want exactly the candy's mount: and its default's mount:\n%s", got)
	}
}
