package migrate

import "testing"

// TestReshapeSharedMountLease proves the repair: a default mount
// named after its bare key, over a lease-less mount point, gets `lease: shared` and the store
// `<candy>-<key>`. A name an author chose and a point with a lease are untouched, and a second pass
// changes nothing.
func TestReshapeSharedMountLease(t *testing.T) {
	src := `ollama:
  candy:
    mount:
      models: {path: ~/.ollama}
      own: {path: /own}
      locked: {path: /locked, lease: exclusive}
    default:
      mount:
        models: {name: models}
        own: {name: chosen-store}
        locked: {name: locked}
qwen3-tts:
  candy:
    mount:
      models: {path: ~/.cache/huggingface}
    default:
      mount:
        models: {name: models}
`
	doc := parseDoc(t, src)
	if !reshapeSharedMountLease(doc) {
		t.Fatal("reshapeSharedMountLease reported no change on a key-named shared store")
	}
	got := renderDoc(t, doc)
	want := `ollama:
    candy:
        mount:
            models: {path: ~/.ollama, lease: shared}
            own: {path: /own}
            locked: {path: /locked, lease: exclusive}
        default:
            mount:
                models: {name: ollama-models}
                own: {name: chosen-store}
                locked: {name: locked}
qwen3-tts:
    candy:
        mount:
            models: {path: ~/.cache/huggingface, lease: shared}
        default:
            mount:
                models: {name: qwen3-tts-models}
`
	if got != want {
		t.Errorf("rewrite mismatch\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
	if reshapeSharedMountLease(doc) {
		t.Errorf("a second pass changed the document again:\n%s", renderDoc(t, doc))
	}
}
