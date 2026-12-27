package internal

import "testing"

func TestDefaultSessionStoreKeysAndValues(t *testing.T) {
	store := NewDefaultSessionStore()
	store.SetString("b", "second")
	store.SetString("a", "first")
	store.SetString("empty", "")

	keys := store.Keys()
	if len(keys) != 3 || keys[0] != "a" || keys[1] != "b" || keys[2] != "empty" {
		t.Fatalf("keys = %v, want deterministic [a b empty]", keys)
	}
	keys[0] = "changed"
	if again := store.Keys(); again[0] != "a" {
		t.Fatalf("Keys exposed internal state: %v", again)
	}
	if value, ok := store.TryGetString("b"); !ok || value != "second" {
		t.Fatalf("stored value = %q, %v; want second", value, ok)
	}
	if value, ok := store.TryGetString("empty"); !ok || value != "" {
		t.Fatalf("empty value = %q, %v; want present and empty", value, ok)
	}
	if _, ok := store.TryGetString("missing"); ok {
		t.Fatal("missing key was found")
	}
	if !store.Contains("a") || store.Contains("missing") {
		t.Fatal("Contains did not report membership correctly")
	}
}

func TestDefaultSessionStoreCapacityAndMutation(t *testing.T) {
	store := NewDefaultSessionStoreWithCapacity(4)
	if store.Count() != 0 {
		t.Fatalf("initial Count = %d, want 0", store.Count())
	}
	store.SetString("a", "1")
	store.SetString("b", "2")
	if !store.Remove("a") || store.Remove("a") {
		t.Fatal("Remove did not report changes correctly")
	}
	if store.Count() != 1 {
		t.Fatalf("Count = %d, want 1", store.Count())
	}
	store.Clear()
	if store.Count() != 0 || len(store.Keys()) != 0 {
		t.Fatalf("Clear left %d entries", store.Count())
	}
}

func TestDefaultSessionStoreNilMutationPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("SetString on nil store did not panic")
		}
	}()
	var store DefaultSessionStore
	store.SetString("a", "1")
}

func TestSessionFeatureIsConcurrencySafe(t *testing.T) {
	feature := NewSessionFeature(nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 1000; i++ {
			feature.Session().Get()
			feature.Session().Set(nil)
		}
	}()
	for i := 0; i < 1000; i++ {
		feature.Session().Set(nil)
		feature.Session().Get()
	}
	<-done
}
