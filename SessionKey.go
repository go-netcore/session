// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by Apache-style license that can
// be found in the LICENSE file.

package session

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
)

const (
	// sessionKeyBytes 是服务端会话密钥的随机字节数。256 位熵可以避免
	// 时间戳、进程号或递增序号被用于推测其他用户的会话 key。
	sessionKeyBytes = 32
	// sessionKeyLength 是 32 字节随机数采用无填充 base64url 后的长度。
	sessionKeyLength = 43
)

var errSessionIOTimeout = errors.New("session I/O operation timed out")

// newSessionKey 生成会话 key。返回值本身即可作为 Cookie 值，不需要再次
// base64 编码；字符集满足 RFC 6265 Cookie 值要求。
func newSessionKey() (string, error) {
	return encodeSessionKey(newSessionIDBytes())
}

func mustSessionKey() string {
	key, err := newSessionKey()
	if err != nil {
		panic(err)
	}
	return key
}

// newSessionIDBytes 使用密码学安全随机数生成固定长度字节串。
func newSessionIDBytes() []byte {
	value := make([]byte, sessionKeyBytes)
	if _, err := rand.Read(value); err != nil {
		panic(fmt.Errorf("generating a session key failed: %w", err))
	}
	return value
}

func encodeSessionKey(value []byte) (string, error) {
	if len(value) != sessionKeyBytes {
		return "", fmt.Errorf("session key must contain %d random bytes", sessionKeyBytes)
	}
	return base64.RawURLEncoding.EncodeToString(value), nil
}

func decodeSessionCookie(value string) (string, error) {
	if value == "" {
		return "", errors.New("cookie value is empty")
	}
	if len(value) != sessionKeyLength {
		return "", fmt.Errorf("session key length %d is invalid", len(value))
	}
	decoded, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return "", fmt.Errorf("cookie is not valid base64url: %w", err)
	}
	if len(decoded) != sessionKeyBytes {
		return "", fmt.Errorf("session key contains %d random bytes, want %d", len(decoded), sessionKeyBytes)
	}
	return value, nil
}

// newSessionID 生成会话服务端标识。该标识与客户端 key 分离，同样使用
// 密码学安全随机数，避免暴露时间和进程信息。
func newSessionID() [idCount]byte {
	var value [idCount]byte
	if _, err := rand.Read(value[:]); err != nil {
		panic(fmt.Errorf("generating a session identifier failed: %w", err))
	}
	return value
}
