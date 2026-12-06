// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by Apache-style license that can
// be found in the LICENSE file.

package session

import (
	"encoding/base64"
	"strings"
)
import (
	"github.com/go-netcore/abs/http"
	"github.com/go-netcore/abs/http/header"
	"github.com/go-netcore/abs/http/session"
	"github.com/go-netcore/core"
	"github.com/go-netcore/core/guid"
	"github.com/go-netcore/core/logging"
	"github.com/go-netcore/core/threading"
	"github.com/go-netcore/session/internal"
)

const _length int = 36

type middleware struct {
	_logger  logging.ILogger
	_factory ISessionFactory
	_options	Options
}

func (t *middleware) Ctor() {}

func (t *middleware) Ctor_(logger logging.ILogger, store ISessionFactory) {
	t._logger = logger
	t._factory = store
}

func (t *middleware) Ctor__(logger logging.ILogger, store ISessionFactory, options *Options) {
	t.Ctor_(logger, store)
	t._options = *options
}

func (t *middleware) InvokeAsync(context http.IHttpContext, next http.RequestHandler) threading.Task {
	_, cv := context.Request().Cookies().TryGetValue(t._options.Cookies().Get().Name().Get())
	bytes, err := base64.URLEncoding.DecodeString(cv)
	if err != nil {
		t._logger.LogCore(core.TypeOf[middleware](), logging.ERROR, "decoding the session error: %s", err.Error())
	}
	key := string(bytes)
	tryEstablish := func() bool { return true }
	isNew := false
	if key == "" || strings.ReplaceAll(key, " ", "") == "" || len(key) != _length {
		key = guid.NewGuid().ToMicrosoftString()
		cv = base64.URLEncoding.EncodeToString([]byte(key))
		es := core.New[*establisher](context, cv, t._options)
		tryEstablish = es.Try
		isNew = true
	}
	feature := &internal.SessionFeature{ S: t._factory.Create(key, t._options.IdleTimeout().Get(), t._options.IOTimeout().Get(), tryEstablish, isNew) }
	context.Features().Set(core.TypeOf[session.ISessionFeature](), feature)
	defer func() {
		context.Features().Set(core.TypeOf[session.ISessionFeature](), nil)
		if feature.Session().Get() != nil {
			feature.Session().Get().CommitAsync(nil).Wait().Catch(func(err error) {
				t._logger.LogCore(core.TypeOf[middleware](), logging.ERROR, "committing the session error: %s", err.Error())
			})
		}
	}()
	return next(context)
}


type establisher struct {
	_context http.IHttpContext
	_cookie  string
	_options		Options
	_ses			bool
}

func (t *establisher) Ctor() {}

func (t *establisher) Ctor_(c http.IHttpContext, cookie string, options Options) {
	t._context = c
	t._cookie = cookie
	t._options = options
	c.Response().OnStarting(t.callback, t)
}

func (t *establisher) callback(state any) threading.Task {
	es := state.(*establisher)
	if es._ses {
		t.set()
	}
	return threading.CompletedTask()
}

func (t *establisher) set() {
	o := t._options.Cookies().Get().Build()
	r := t._context.Response()
	r.Cookies().AppendWithOptions(t._options.Cookies().Get().Name().Get(), t._cookie, o)
	r.Headers().Set(header.CacheControl, "no-cache,no-store")
	r.Headers().Set(header.Pragma, "no-cache")
	r.Headers().Set(header.Expires, "-1")
}

func (t *establisher) Try() bool {
	t._ses = t._ses || !t._context.Response().HasStarted()
	return t._ses
}