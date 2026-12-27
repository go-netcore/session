// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by the Apache License 2.0, which can
// be found in the LICENSE file.

package internal

import "sort"

// IStore 抽象会话条目存储，供载荷编解码和会话实现复用。
type IStore interface {
	Keys() []string
	Contains(key string) bool
	TryGetString(key string) (string, bool)
	SetString(key string, value string)
	Remove(key string) bool
	Clear()
	Count() int
}

// DefaultSessionStore 是按键排序输出快照的内存会话存储。
type DefaultSessionStore map[string]string

// NewDefaultSessionStore 创建已初始化的空会话存储。
func NewDefaultSessionStore() DefaultSessionStore {
	return make(DefaultSessionStore)
}

// NewDefaultSessionStoreWithCapacity 创建预留指定条目容量的空会话存储。
func NewDefaultSessionStoreWithCapacity(capacity int) DefaultSessionStore {
	if capacity < 0 {
		capacity = 0
	}
	return make(DefaultSessionStore, capacity)
}

// Count 返回会话条目数量。
func (t DefaultSessionStore) Count() int {
	return len(t)
}

// Keys 返回按键字典序排列的键快照。
func (t DefaultSessionStore) Keys() []string {
	keys := make([]string, 0, len(t))
	for key := range t {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// Contains 报告指定键是否存在。
func (t DefaultSessionStore) Contains(key string) bool {
	_, ok := t[key]
	return ok
}

// TryGetString 返回指定键的值并报告是否存在。
func (t DefaultSessionStore) TryGetString(key string) (string, bool) {
	value, ok := t[key]
	return value, ok
}

// SetString 写入字符串值；未初始化的存储会 panic。
func (t DefaultSessionStore) SetString(key string, value string) {
	if t == nil {
		panic("session store is not initialized")
	}
	t[key] = value
}

// Remove 删除指定键并报告是否实际发生删除。
func (t DefaultSessionStore) Remove(key string) bool {
	if _, ok := t[key]; ok {
		delete(t, key)
		return true
	}
	return false
}

// Clear 删除全部会话条目。
func (t DefaultSessionStore) Clear() {
	for key := range t {
		delete(t, key)
	}
}
