// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by Apache-style license that can
// be found in the LICENSE file.

package internal

import (
	"sync"

	"github.com/go-netcore/abs/http/session"
	"github.com/go-netcore/core"
)

type SessionFeature struct {
	_mu sync.RWMutex
	_s  session.ISession
}

func (t *SessionFeature) Ctor() {}

// NewSessionFeature creates a session feature containing the supplied session.
func NewSessionFeature(s session.ISession) *SessionFeature {
	feature := &SessionFeature{}
	feature.Session().Set(s)
	return feature
}

func (t *SessionFeature) Session() core.Property[session.ISession] {
	return core.PropertyFactory(func() session.ISession {
		t._mu.RLock()
		defer t._mu.RUnlock()
		return t._s
	}, func(s session.ISession) {
		t._mu.Lock()
		defer t._mu.Unlock()
		t._s = s
	})
}
