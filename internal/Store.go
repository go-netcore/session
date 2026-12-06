// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by Apache-style license that can
// be found in the LICENSE file.

package internal

import (
	"sort"

	"github.com/go-netcore/core/collection"
	"github.com/go-netcore/core/collection/generic"
)

type IStore interface {
	Keys() collection.List[*EncodeKey]
	TryGetValue(key *EncodeKey) ([]byte, bool)
	SetValue(key *EncodeKey, val []byte)
	Remove(key *EncodeKey) bool
	Clear()
	Count() int
	ForEach(action func(v generic.KeyValuePair[*EncodeKey, []byte]))
	ToArray() []generic.KeyValuePair[*EncodeKey, []byte]
}

type DefaultSessionStore map[string]generic.KeyValuePair[*EncodeKey, []byte]

// NewDefaultSessionStore creates an initialized session store.
func NewDefaultSessionStore() DefaultSessionStore {
	return make(DefaultSessionStore)
}

func (t DefaultSessionStore) Ctor() {}

func (t DefaultSessionStore) ForEach(action func(v generic.KeyValuePair[*EncodeKey, []byte])) {
	if action == nil {
		panic("session store action cannot be nil")
	}
	for _, value := range t.ToArray() {
		action(value)
	}
}

func (t DefaultSessionStore) Count() int {
	return len(t)
}

func (t DefaultSessionStore) Keys() collection.List[*EncodeKey] {
	keys := make(collection.List[*EncodeKey], 0, len(t))
	for _, value := range t {
		keys = append(keys, value.Key())
	}
	sort.Slice(keys, func(i, j int) bool {
		return keys[i].KeyString() < keys[j].KeyString()
	})
	return keys
}

func (t DefaultSessionStore) TryGetValue(key *EncodeKey) ([]byte, bool) {
	if key == nil {
		return nil, false
	}
	value, ok := t[key._k]
	if !ok {
		return nil, false
	}
	return cloneBytes(value.Value()), true
}

func (t DefaultSessionStore) SetValue(key *EncodeKey, val []byte) {
	if t == nil {
		panic("session store is not initialized")
	}
	if key == nil {
		panic("session store key cannot be nil")
	}
	pair := generic.KeyValuePair[*EncodeKey, []byte]{}
	pair.Ctor_(&EncodeKey{_k: key._k, _b: append([]byte(nil), key._b...)}, cloneBytes(val))
	t[key._k] = pair
}

func (t DefaultSessionStore) Remove(key *EncodeKey) bool {
	if key == nil {
		return false
	}
	if _, ok := t[key._k]; ok {
		delete(t, key._k)
		return true
	}
	return false
}

func (t DefaultSessionStore) Clear() {
	for key := range t {
		delete(t, key)
	}
}

func (t DefaultSessionStore) ToArray() []generic.KeyValuePair[*EncodeKey, []byte] {
	keys := t.Keys()
	result := make([]generic.KeyValuePair[*EncodeKey, []byte], 0, len(keys))
	for _, key := range keys {
		if value, ok := t[key._k]; ok {
			value.Ctor_(key, cloneBytes(value.Value()))
			result = append(result, value)
		}
	}
	return result
}

func cloneBytes(value []byte) []byte {
	if value == nil {
		return nil
	}
	return append([]byte(nil), value...)
}
