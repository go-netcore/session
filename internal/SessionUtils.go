// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by the Apache License 2.0, which can
// be found in the LICENSE file.

package internal

import (
	"fmt"
	"net/textproto"
	"strings"

	"github.com/go-netcore/abs/http/header"
	"github.com/go-netcore/abs/http/lex"
	"github.com/go-netcore/core/threading"
)

// canceledTask 创建一个已按取消令牌启动的任务。
func canceledTask(cancellationToken *threading.CancellationToken) threading.Task {
	task := threading.NewTask(func(...any) {})
	task.Start(cancellationToken)
	return task
}

// requestCookie 从 Cookie 请求头中查找指定名称的值。非法项会被跳过；出现
// 多个有效同名 Cookie 时返回错误，调用方据此拒绝该请求中的旧会话标识。
func requestCookie(headers header.IHeader, name string) (string, bool, error) {
	if headers == nil {
		return "", false, nil
	}
	values := headers.Values(header.Cookie)
	if len(values) == 0 {
		return "", false, nil
	}
	matched := ""
	count := 0
	for _, line := range values {
		line = textproto.TrimString(line)
		for len(line) > 0 {
			var part string
			part, line, _ = strings.Cut(line, ";")
			part = textproto.TrimString(part)
			if part == "" {
				continue
			}
			cookieName, cookieValue, _ := strings.Cut(part, "=")
			cookieName = textproto.TrimString(cookieName)
			if cookieName != name || !lex.IsToken(cookieName) {
				continue
			}
			if len(cookieValue) > 1 && cookieValue[0] == '"' && cookieValue[len(cookieValue)-1] == '"' {
				cookieValue = cookieValue[1 : len(cookieValue)-1]
			}
			if !validCookieValue(cookieValue) {
				continue
			}
			count++
			if count == 1 {
				matched = cookieValue
			}
		}
	}
	if count == 0 {
		return "", false, nil
	}
	if count > 1 {
		return "", true, fmt.Errorf("request contains %d cookies named %q", count, name)
	}
	return matched, true, nil
}

// validCookieValue 判断值是否符合 RFC 6265 Cookie 值字符范围。
func validCookieValue(value string) bool {
	for i := 0; i < len(value); i++ {
		c := value[i]
		if c == 0x21 || (0x23 <= c && c <= 0x2b) || (0x2d <= c && c <= 0x3a) || (0x3c <= c && c <= 0x5b) || (0x5d <= c && c <= 0x7e) {
			continue
		}
		return false
	}
	return true
}
