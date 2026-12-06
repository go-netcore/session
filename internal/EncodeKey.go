// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by Apache-style license that can
// be found in the LICENSE file.

package internal

import "github.com/go-netcore/core"

type EncodeKey struct {
	_k string
	_b []byte
	_h int
}

func (t *EncodeKey) Ctor(key string) {
	t._k = key
	t._b = []byte(key)
}

func (t *EncodeKey) Ctor_(arr []byte) {
	t._k = string(arr)
	t._b = append([]byte(nil), arr...)
}

func (t *EncodeKey) KeyString() string {
	return t._k
}

func (t *EncodeKey) KeyBytes() []byte {
	return append([]byte(nil), t._b...)
}

func (t *EncodeKey) Equals(target *EncodeKey) bool {
	return target != nil && t._k == target.KeyString()
}

func (t *EncodeKey) CompareTo(target *EncodeKey) int {
	if target == nil {
		return 1
	}
	if t._k == target.KeyString() {
		return 0
	}
	if t._k < target.KeyString() {
		return -1
	}
	return 1
}

func (t *EncodeKey) GetHashCode() uint32 {
	return core.MurmurHash([]byte(t._k))
}

func (t *EncodeKey) ToString() string {
	return t._k
}
