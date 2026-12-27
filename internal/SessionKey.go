// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by the Apache License 2.0, which can
// be found in the LICENSE file.

package internal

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

var (
	// errSessionIOTimeout 表示缓存 I/O 未在 IOTimeout 内完成。
	errSessionIOTimeout = errors.New("session I/O operation timed out")
	// errSessionAbsoluteExpired 表示会话已达到不可续期的绝对超时。
	errSessionAbsoluteExpired = errors.New("session has reached its absolute timeout")
	// errSessionCleared 表示会话引用在建立或提交前已被替换为空。
	errSessionCleared = errors.New("session was cleared before it could be established")
)

// NewSessionKey 生成会话 key。返回值本身即可作为 Cookie 值，不需要再次
// base64 编码；字符集满足 RFC 6265 Cookie 值要求。
func NewSessionKey() (string, error) {
	var value [sessionKeyBytes]byte
	if _, err := rand.Read(value[:]); err != nil {
		panic(fmt.Errorf("generating a session key failed: %w", err))
	}
	return encodeSessionKey(value[:])
}

// mustSessionKey 生成会话 key；随机源失败时 panic。
func mustSessionKey() string {
	key, err := NewSessionKey()
	if err != nil {
		panic(err)
	}
	return key
}

// encodeSessionKey 将 32 字节随机值编码为无填充 base64url 字符串。
func encodeSessionKey(value []byte) (string, error) {
	if len(value) != sessionKeyBytes {
		return "", fmt.Errorf("session key must contain %d random bytes", sessionKeyBytes)
	}
	var encoded [sessionKeyLength]byte
	base64.RawURLEncoding.Encode(encoded[:], value)
	return string(encoded[:]), nil
}

// decodeSessionCookie 校验外部传入的会话 Cookie，要求长度和字符集均符合
// 32 字节无填充 base64url 编码。
func decodeSessionCookie(value string) (string, error) {
	if value == "" {
		return "", errors.New("cookie value is empty")
	}
	if len(value) != sessionKeyLength {
		return "", fmt.Errorf("session key length %d is invalid", len(value))
	}
	if !isValidSessionCookie(value) {
		return "", errors.New("cookie is not valid base64url")
	}
	return value, nil
}

// isValidSessionCookie 判断字符串是否只包含无填充 base64url 字符。
func isValidSessionCookie(value string) bool {
	for i := 0; i < len(value); i++ {
		c := value[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			continue
		}
		return false
	}
	return true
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
