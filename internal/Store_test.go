package internal

import (
	"bytes"
	"testing"

	"github.com/go-netcore/core"

	"github.com/go-netcore/core/collection/generic"
)

func newTestEncodeKey(value string) *EncodeKey {
	key := core.New[*EncodeKey](value)
	return key
}

func TestDefaultSessionStoreMutationAndSnapshotSemantics(t *testing.T) {
	store := NewDefaultSessionStore()
	first := []byte("first")
	store.SetValue(newTestEncodeKey("b"), first)
	store.SetValue(newTestEncodeKey("a"), []byte("second"))
	first[0] = 'X'

	if value, ok := store.TryGetValue(newTestEncodeKey("b")); !ok || string(value) != "first" {
		t.Fatalf("stored value = %q, %v; want first", value, ok)
	}
	value, _ := store.TryGetValue(newTestEncodeKey("a"))
	value[0] = 'Y'
	again, _ := store.TryGetValue(newTestEncodeKey("a"))
	if string(again) != "second" {
		t.Fatalf("TryGetValue exposed internal storage: %q", again)
	}

	keys := store.Keys()
	if len(keys) != 2 || keys[0].KeyString() != "a" || keys[1].KeyString() != "b" {
		t.Fatalf("keys = %v, want deterministic [a b]", keys)
	}
	array := store.ToArray()
	if len(array) != 2 || array[0].Key().KeyString() != "a" || array[1].Key().KeyString() != "b" {
		t.Fatalf("ToArray length/content = %d/%v, want two sorted entries", len(array), array)
	}
	array[0].Value()[0] = 'Z'
	original, _ := store.TryGetValue(newTestEncodeKey("a"))
	if !bytes.Equal(original, []byte("second")) {
		t.Fatalf("ToArray exposed internal storage: %q", original)
	}
}

func TestDefaultSessionStoreClearAndRemove(t *testing.T) {
	store := NewDefaultSessionStore()
	store.Ctor()
	store.SetValue(newTestEncodeKey("a"), []byte("1"))
	store.SetValue(newTestEncodeKey("b"), []byte("2"))
	if !store.Remove(newTestEncodeKey("a")) || store.Remove(newTestEncodeKey("a")) {
		t.Fatal("Remove did not report changes correctly")
	}
	if store.Count() != 1 {
		t.Fatalf("Count = %d, want 1", store.Count())
	}
	store.Clear()
	if store.Count() != 0 || len(store.ToArray()) != 0 {
		t.Fatalf("Clear left %d entries", store.Count())
	}
}

func TestDefaultSessionStoreForEachUsesSortedSnapshot(t *testing.T) {
	store := NewDefaultSessionStore()
	store.SetValue(newTestEncodeKey("b"), []byte("2"))
	store.SetValue(newTestEncodeKey("a"), []byte("1"))
	var keys []string
	store.ForEach(func(value generic.KeyValuePair[*EncodeKey, []byte]) {
		keys = append(keys, value.Key().KeyString())
	})
	if len(keys) != 2 || keys[0] != "a" || keys[1] != "b" {
		t.Fatalf("ForEach keys = %v, want [a b]", keys)
	}
}

func TestDefaultSessionStoreNilMutationPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("SetValue on nil store did not panic")
		}
	}()
	var store DefaultSessionStore
	store.SetValue(newTestEncodeKey("a"), []byte("1"))
}

func TestEncodeKeyCopiesBytesAndComparesContent(t *testing.T) {
	source := []byte("key")
	key := core.New[*EncodeKey](source)
	source[0] = 'X'
	if key.KeyString() != "key" {
		t.Fatalf("key = %q, want key", key.KeyString())
	}
	exposed := key.KeyBytes()
	exposed[0] = 'Y'
	if key.KeyString() != "key" || string(key.KeyBytes()) != "key" {
		t.Fatal("KeyBytes exposed internal storage")
	}
	other := newTestEncodeKey("other")
	if key.Equals(nil) || key.Equals(other) || key.CompareTo(other) >= 0 || other.CompareTo(key) <= 0 {
		t.Fatal("EncodeKey comparison is not content based")
	}
	if key.CompareTo(newTestEncodeKey("key")) != 0 || key.GetHashCode() != newTestEncodeKey("key").GetHashCode() {
		t.Fatal("equal keys must have equal comparison and hash values")
	}
	if key.ToString() != "key" {
		t.Fatalf("ToString = %q", key.ToString())
	}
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
