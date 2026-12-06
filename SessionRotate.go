// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by Apache-style license that can
// be found in the LICENSE file.

package session

import (
	"errors"

	"github.com/go-netcore/abs/http"
	"github.com/go-netcore/abs/http/session"
	"github.com/go-netcore/core"
	"github.com/go-netcore/core/threading"
)

// Rotate 为当前请求的会话生成新的服务端 key，并更新响应 Cookie。
// 应用应在登录成功、权限提升或敏感操作前调用该方法，避免固定会话攻击。
// 响应已经开始、会话不可用或会话实现不支持轮换时返回错误。
func Rotate(context http.IHttpContext) error {
	if context == nil {
		panic("http context cannot be nil")
	}
	if context.Response() != nil && context.Response().HasStarted() {
		return errors.New("the response has already started; session cannot be rotated")
	}
	feature, ok := context.Features().Get(core.TypeOf[session.ISessionFeature]()).(session.ISessionFeature)
	if !ok || feature == nil {
		return errors.New("session feature is not installed")
	}
	value := feature.Session().Get()
	if value == nil {
		return errors.New("session is not available")
	}
	rotator, ok := value.(interface {
		Rotate(*threading.CancellationToken) (string, error)
	})
	if !ok {
		return errors.New("session implementation does not support rotation")
	}
	var cancellationToken *threading.CancellationToken
	if aborted := context.RequestAborted().Get(); aborted != nil {
		cancellationToken = aborted
	}
	_, err := rotator.Rotate(cancellationToken)
	return err
}
