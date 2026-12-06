// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by Apache-style license that can
// be found in the LICENSE file.

package internal

import (
	"github.com/go-netcore/core"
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
}



type DefaultSessionStore map[string]generic.KeyValuePair[*EncodeKey, []byte]

func (t DefaultSessionStore) Ctor() {}
func (t DefaultSessionStore) ForEach(action func(v generic.KeyValuePair[*EncodeKey, []byte])) {
	for _, v := range t {
		action(v)
	}
}

func (t DefaultSessionStore) Count() int {
	return len(t)
}

func (t DefaultSessionStore) Keys() collection.List[*EncodeKey] {
	keys := core.New[collection.List[*EncodeKey]]()
	for _, v := range t {
		keys = append(keys, v.Key())
	}
	return keys
}

func (t DefaultSessionStore) TryGetValue(key *EncodeKey) ([]byte, bool) {
	v, o := t[key._k]
	return v.Value(), o
}

func (t DefaultSessionStore) SetValue(key *EncodeKey, val []byte) {
	kv := generic.KeyValuePair[*EncodeKey, []byte]{}
	kv.Ctor_(key, val)
	t[key._k] = kv
}

func (t DefaultSessionStore) Remove(key *EncodeKey) bool {
	if _, ok := t[key._k]; ok {
		delete(t, key._k)
		return true
	}
	return false
}

func (t DefaultSessionStore) Clear() {
	t.Ctor()
}

func (t DefaultSessionStore) ToArray() []generic.KeyValuePair[*EncodeKey, []byte] {
	r := make([]generic.KeyValuePair[*EncodeKey, []byte], len(t))
	for _, v := range t {
		r = append(r, v)
	}
	return r
}