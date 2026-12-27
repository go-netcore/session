package internal

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/go-netcore/abs/http/cookie"
	"github.com/go-netcore/abs/http/header"
	absession "github.com/go-netcore/abs/http/session"
)

func TestRequestCookieMatchesCookieParse(t *testing.T) {
	name := absession.CookieName
	key := testSessionKey(t)
	tests := []struct {
		name   string
		lines  []string
		target string
	}{
		{name: "no cookie header", target: name},
		{name: "single", lines: []string{name + "=" + key}, target: name},
		{name: "other cookies", lines: []string{"theme=dark; " + name + "=" + key + "; lang=zh"}, target: name},
		{name: "multiple headers", lines: []string{"theme=dark", name + "=" + key}, target: name},
		{name: "duplicate same line", lines: []string{name + "=" + key + "; " + name + "=" + key}, target: name},
		{name: "duplicate headers", lines: []string{name + "=" + key, name + "=" + key}, target: name},
		{name: "quoted", lines: []string{name + "=\"" + key + "\""}, target: name},
		{name: "empty value", lines: []string{name + "="}, target: name},
		{name: "equals in value", lines: []string{name + "=abc=def"}, target: name},
		{name: "invalid value", lines: []string{name + "=bad value"}, target: name},
		{name: "invalid duplicate ignored", lines: []string{name + "=bad value; " + name + "=" + key}, target: name},
		{name: "invalid name", lines: []string{"bad name=value; " + name + "=" + key}, target: name},
		{name: "whitespace", lines: []string{"  theme = dark ;  " + name + "=" + key + "  "}, target: name},
		{name: "custom target", lines: []string{"foo=bar"}, target: "foo"},
		{name: "invalid target", lines: []string{"bad name=value"}, target: "bad name"},
	}

	if _, ok, err := requestCookie(nil, name); ok || err != nil {
		t.Fatal("nil headers returned a cookie")
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			headers := header.NewDefaultHeader()
			for _, line := range test.lines {
				headers.Add(header.Cookie, line)
			}
			gotValue, gotOK, gotErr := requestCookie(headers, test.target)
			wantValue, wantOK, wantErr := requestCookieReference(headers, test.target)
			if gotOK != wantOK || gotValue != wantValue || (gotErr != nil) != (wantErr != nil) {
				t.Fatalf("requestCookie = (%q, %v, %v), want (%q, %v, %v)", gotValue, gotOK, gotErr, wantValue, wantOK, wantErr)
			}
			if gotErr != nil && wantErr != nil && gotErr.Error() != wantErr.Error() {
				t.Fatalf("requestCookie error = %q, want %q", gotErr, wantErr)
			}
		})
	}
}

func requestCookieReference(headers header.IHeader, name string) (string, bool, error) {
	if headers == nil {
		return "", false, nil
	}
	_, cookies := cookie.Parse(headers.Values(header.Cookie))
	matches := make([]string, 0, 1)
	for _, item := range cookies {
		if item.Name().Get() == name {
			matches = append(matches, item.Value().Get())
		}
	}
	if len(matches) == 0 {
		return "", false, nil
	}
	if len(matches) > 1 {
		return "", true, fmt.Errorf("request contains %d cookies named %q", len(matches), name)
	}
	return matches[0], true, nil
}

func TestDecodeSessionCookieMatchesRawURLEncoding(t *testing.T) {
	key := testSessionKey(t)
	tests := []string{
		key,
		strings.Repeat("A", sessionKeyLength),
		strings.Repeat("_", sessionKeyLength),
		strings.Repeat("-", sessionKeyLength),
		key[:sessionKeyLength-1] + "=",
		key[:sessionKeyLength-1] + "+",
		key[:sessionKeyLength-1] + "/",
		key[:sessionKeyLength-1] + ".",
		key[:sessionKeyLength-1] + " ",
		key[:sessionKeyLength-1] + "\n",
		key[:sessionKeyLength-1],
		key + "A",
		"",
	}
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	for i := 0; i < len(alphabet); i++ {
		tests = append(tests, strings.Repeat("A", sessionKeyLength-1)+string(alphabet[i]))
	}
	for _, value := range tests {
		_, err := decodeSessionCookie(value)
		_, wantErr := decodeSessionCookieReference(value)
		if (err == nil) != (wantErr == nil) {
			t.Fatalf("decodeSessionCookie(%q) = %v, want %v", value, err, wantErr)
		}
	}
}

func decodeSessionCookieReference(value string) (string, error) {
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

func TestEncodeSessionKeyValidatesLength(t *testing.T) {
	if _, err := encodeSessionKey(make([]byte, sessionKeyBytes-1)); err == nil {
		t.Fatal("short key was accepted")
	}
	value := make([]byte, sessionKeyBytes)
	encoded, err := encodeSessionKey(value)
	if err != nil {
		t.Fatal(err)
	}
	if len(encoded) != sessionKeyLength {
		t.Fatalf("encoded length = %d, want %d", len(encoded), sessionKeyLength)
	}
}
