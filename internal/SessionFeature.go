// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by Apache-style license that can
// be found in the LICENSE file.

package internal

import (
	"github.com/go-netcore/abs/http/session"
	"github.com/go-netcore/core"
)

type SessionFeature struct {
	S	session.ISession
}

func (t *SessionFeature) Ctor() {}

func (t *SessionFeature) Session() core.Property[session.ISession] {
	return core.PropertyFactory(func() session.ISession {
		return t.S
	}, func(s session.ISession) {
		t.S = s
	})
}
