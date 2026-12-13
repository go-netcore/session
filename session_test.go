package session

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-netcore/core"

	"github.com/go-netcore/core/caching"
	"github.com/go-netcore/core/guid"
	"github.com/go-netcore/core/threading"
	"github.com/go-netcore/session/internal"
)

func newTestSession(cache caching.ICache, key string, idle, ioTimeout time.Duration, isNew bool) *defaultSession {
	return newTestSessionWithAbsolute(cache, key, idle, ioTimeout, defaultAbsoluteTimeout, isNew)
}

func newTestSessionAt(cache caching.ICache, key string, idle, ioTimeout time.Duration, isNew bool, current time.Time) *defaultSession {
	return newTestSessionWithAbsoluteAt(cache, key, idle, ioTimeout, defaultAbsoluteTimeout, isNew, current)
}

func newTestSessionWithAbsolute(cache caching.ICache, key string, idle, ioTimeout, absolute time.Duration, isNew bool) *defaultSession {
	return newTestSessionWithAbsoluteAt(cache, key, idle, ioTimeout, absolute, isNew, time.Now())
}

func newTestSessionWithAbsoluteAt(cache caching.ICache, key string, idle, ioTimeout, absolute time.Duration, isNew bool, current time.Time) *defaultSession {
	if idle <= 0 {
		idle = time.Minute
	}
	if ioTimeout <= 0 {
		ioTimeout = time.Second
	}
	sessionValue := core.New[*defaultSession]()
	sessionValue._now = func() time.Time { return current }
	sessionValue.Ctor_(cache, key, idle, ioTimeout, absolute, func() bool { return true }, isNew)
	return sessionValue
}

func waitTask(t *testing.T, task threading.Task) {
	t.Helper()
	if task == nil {
		t.Fatal("task cannot be nil")
	}
	task.Wait()
	if task.IsCanceled() {
		t.Fatal("task was canceled")
	}
}

func TestNewSessionCanSetAndReload(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	key := guid.NewGuid().ToMicrosoftString()
	created := newTestSession(cache, key, time.Minute, time.Second, true)
	created.SetString("name", "value")
	created.Set("empty", []byte{})
	waitTask(t, created.CommitAsync(nil))

	loaded := newTestSession(cache, key, time.Minute, time.Second, false)
	if !loaded.IsAvailable() {
		t.Fatal("persisted session is not available")
	}
	if value := loaded.GetString("name"); value != "value" {
		t.Fatalf("name = %q, want value", value)
	}
	if value, ok := loaded.TryGetValue("empty"); !ok || len(value) != 0 {
		t.Fatalf("empty value = %q, %v; want present and empty", value, ok)
	}
}

func TestSynchronousAndAsynchronousLoadAreConsistent(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	key := guid.NewGuid().ToMicrosoftString()
	created := newTestSession(cache, key, time.Minute, time.Second, true)
	created.SetString("a", "alpha")
	created.SetString("b", "beta")
	created.SetInt("negative", -42)
	waitTask(t, created.CommitAsync(nil))

	synchronous := newTestSession(cache, key, time.Minute, time.Second, false)
	asynchronous := newTestSession(cache, key, time.Minute, time.Second, false)
	waitTask(t, asynchronous.LoadAsync(nil))
	if !synchronous.IsAvailable() || !asynchronous.IsAvailable() {
		t.Fatal("session did not load")
	}
	if synchronous.GetString("a") != asynchronous.GetString("a") || synchronous.GetString("b") != asynchronous.GetString("b") {
		t.Fatal("synchronous and asynchronous loads returned different values")
	}
	if got := asynchronous.GetInt("negative"); got != -42 {
		t.Fatalf("negative int = %d, want -42", got)
	}
}

func TestSessionClearRemoveAndKeys(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	key := guid.NewGuid().ToMicrosoftString()
	created := newTestSession(cache, key, time.Minute, time.Second, true)
	created.SetString("b", "2")
	created.SetString("a", "1")
	if got := created.Keys(); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("keys = %v, want [a b]", got)
	}
	created.Remove("a")
	if value := created.GetString("a"); value != "" {
		t.Fatalf("removed value = %q", value)
	}
	waitTask(t, created.CommitAsync(nil))

	loaded := newTestSession(cache, key, time.Minute, time.Second, false)
	if got := loaded.Keys(); len(got) != 1 || got[0] != "b" {
		t.Fatalf("persisted keys = %v, want [b]", got)
	}
	loaded.Clear()
	if len(loaded.Keys()) != 0 {
		t.Fatal("Clear did not remove session entries")
	}
	waitTask(t, loaded.CommitAsync(nil))
	reloaded := newTestSession(cache, key, time.Minute, time.Second, false)
	if got := reloaded.Keys(); len(got) != 0 {
		t.Fatalf("persisted keys after Clear = %v", got)
	}
}

func TestSessionValueSnapshotIsIsolated(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	key := guid.NewGuid().ToMicrosoftString()
	created := newTestSession(cache, key, time.Minute, time.Second, true)
	value := []byte("value")
	created.Set("key", value)
	value[0] = 'X'
	loaded, _ := created.TryGetValue("key")
	loaded[0] = 'Y'
	again, _ := created.TryGetValue("key")
	if string(again) != "value" {
		t.Fatalf("session exposed internal value storage: %q", again)
	}
}

func TestSessionValidation(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	sessionValue := newTestSession(cache, guid.NewGuid().ToMicrosoftString(), time.Minute, time.Second, true)
	assertPanics(t, func() { sessionValue.Set("key", nil) })
	assertPanics(t, func() { sessionValue.Set("", []byte("value")) })
	assertPanics(t, func() { sessionValue.Set(string(make([]byte, maxSessionKeySize+1)), []byte("value")) })
	assertPanics(t, func() { sessionValue.Set("key", make([]byte, maxSessionValueSize+1)) })
}

func TestIdleTimeoutExpiresSession(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	key := guid.NewGuid().ToMicrosoftString()
	sessionValue := newTestSession(cache, key, 50*time.Millisecond, time.Second, true)
	sessionValue.SetString("name", "value")
	waitTask(t, sessionValue.CommitAsync(nil))
	time.Sleep(150 * time.Millisecond)
	if value := cache.Get(key); value != nil {
		t.Fatalf("session did not expire after idle timeout: %d bytes", len(value))
	}
}

func TestCommitRefreshesIdleTimeout(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	key := guid.NewGuid().ToMicrosoftString()
	created := newTestSession(cache, key, 300*time.Millisecond, time.Second, true)
	created.SetString("name", "value")
	waitTask(t, created.CommitAsync(nil))

	time.Sleep(180 * time.Millisecond)
	reader := newTestSession(cache, key, 300*time.Millisecond, time.Second, false)
	waitTask(t, reader.CommitAsync(nil))
	time.Sleep(180 * time.Millisecond)
	if value := cache.Get(key); value == nil {
		t.Fatal("unmodified commit did not refresh the sliding expiration")
	}
}

func TestAbsoluteTimeoutExpiresLoadedSession(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	key := guid.NewGuid().ToMicrosoftString()
	t0 := time.UnixMilli(1_700_000_000_000).UTC()
	created := newTestSessionWithAbsoluteAt(cache, key, time.Minute, time.Second, time.Hour, true, t0)
	created.SetString("name", "value")
	waitTask(t, created.CommitAsync(nil))

	stillValid := newTestSessionWithAbsoluteAt(cache, key, time.Minute, time.Second, time.Hour, false, t0.Add(59*time.Minute))
	if stillValid.AbsoluteExpired() || !stillValid.IsAvailable() {
		t.Fatal("session expired before the absolute timeout")
	}
	if value := stillValid.GetString("name"); value != "value" {
		t.Fatalf("value before absolute timeout = %q, want value", value)
	}

	expired := newTestSessionWithAbsoluteAt(cache, key, time.Minute, time.Second, time.Hour, false, t0.Add(time.Hour))
	if !expired.AbsoluteExpired() {
		t.Fatal("session did not expire at the absolute timeout boundary")
	}
	if expired.IsAvailable() {
		t.Fatal("absolute-expired session remained available")
	}
	if _, ok := expired.TryGetValue("name"); ok {
		t.Fatal("absolute-expired session exposed its old values")
	}
	expired.SetString("ignored", "value")
	if _, ok := expired.TryGetValue("ignored"); ok {
		t.Fatal("absolute-expired session accepted a new value")
	}
	before := cache.Get(key)
	waitTask(t, expired.CommitAsync(nil))
	after := cache.Get(key)
	if !bytes.Equal(before, after) {
		t.Fatal("commit rewrote an absolute-expired session")
	}
}

func TestAbsoluteTimeoutCannotBeRenewedByActivity(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	key := guid.NewGuid().ToMicrosoftString()
	t0 := time.UnixMilli(1_700_000_000_000).UTC()
	created := newTestSessionWithAbsoluteAt(cache, key, time.Minute, time.Second, time.Hour, true, t0)
	created.SetString("name", "value")
	waitTask(t, created.CommitAsync(nil))

	renewed := newTestSessionWithAbsoluteAt(cache, key, time.Minute, time.Second, time.Hour, false, t0.Add(30*time.Minute))
	if !renewed.IsAvailable() {
		t.Fatal("session unexpectedly unavailable before the absolute timeout")
	}
	renewed.SetString("activity", "extended")
	waitTask(t, renewed.CommitAsync(nil))

	decoded, err := decodeSession(cache.Get(key))
	if err != nil {
		t.Fatal(err)
	}
	if !decoded.CreatedAt.Equal(t0) {
		t.Fatalf("created at changed to %s after activity, want %s", decoded.CreatedAt, t0)
	}
	if decoded.Store.Count() != 2 {
		t.Fatalf("persisted entry count = %d, want 2", decoded.Store.Count())
	}

	expired := newTestSessionWithAbsoluteAt(cache, key, time.Minute, time.Second, time.Hour, false, t0.Add(time.Hour))
	if !expired.AbsoluteExpired() || expired.IsAvailable() {
		t.Fatal("activity extended the absolute lifetime")
	}
}

func TestCommitStopsSessionThatExpiresDuringRequest(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	key := guid.NewGuid().ToMicrosoftString()
	t0 := time.UnixMilli(1_700_000_000_000).UTC()
	created := newTestSessionWithAbsoluteAt(cache, key, time.Minute, time.Second, time.Hour, true, t0)
	created.SetString("name", "value")
	waitTask(t, created.CommitAsync(nil))

	current := t0.Add(30 * time.Minute)
	loaded := newTestSessionWithAbsoluteAt(cache, key, time.Minute, time.Second, time.Hour, false, current)
	loaded._now = func() time.Time { return current }
	if !loaded.IsAvailable() {
		t.Fatal("session unexpectedly unavailable before the absolute timeout")
	}

	current = t0.Add(time.Hour)
	loaded.SetString("should-not-persist", "value")
	waitTask(t, loaded.CommitAsync(nil))
	if !loaded.AbsoluteExpired() {
		t.Fatal("commit did not mark the session absolute-expired")
	}
	if payload := cache.Get(key); payload != nil {
		t.Fatal("commit did not remove the absolute-expired cache entry")
	}
}

func TestZeroAbsoluteTimeoutDisablesExpiration(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	key := guid.NewGuid().ToMicrosoftString()
	t0 := time.UnixMilli(1_700_000_000_000).UTC()
	created := newTestSessionWithAbsoluteAt(cache, key, time.Minute, time.Second, time.Hour, true, t0)
	created.SetString("name", "value")
	waitTask(t, created.CommitAsync(nil))

	loaded := newTestSessionWithAbsoluteAt(cache, key, time.Minute, time.Second, 0, false, t0.Add(100*time.Hour))
	if loaded.AbsoluteExpired() || !loaded.IsAvailable() {
		t.Fatal("zero absolute timeout did not disable expiration")
	}
	if value := loaded.GetString("name"); value != "value" {
		t.Fatalf("value = %q, want value", value)
	}
}

func TestMissingExistingSessionDoesNotResurrectTheKey(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	key := guid.NewGuid().ToMicrosoftString()
	existing := newTestSession(cache, key, time.Minute, time.Second, false)
	if existing.IsAvailable() {
		t.Fatal("missing existing session was treated as an available session")
	}
	fresh := newTestSession(cache, key, time.Minute, time.Second, true)
	if !fresh.IsAvailable() {
		t.Fatal("new session without cached data was unavailable")
	}
}

func TestCorruptSessionPayloadFailsClosed(t *testing.T) {
	valid := validSessionPayload(t)
	tests := map[string][]byte{
		"empty":             {},
		"unknown version":   append([]byte{99}, valid[1:]...),
		"truncated id":      append([]byte(nil), valid[:10]...),
		"trailing bytes":    append(append([]byte(nil), valid...), 1),
		"truncated created": append([]byte(nil), valid[:sessionHeaderSize-4]...),
	}
	hugeCount := append([]byte(nil), valid...)
	hugeCount[1], hugeCount[2], hugeCount[3] = 0xff, 0xff, 0xff
	tests["excessive count"] = hugeCount
	oversizedValue := sessionPayloadHeaderForTest(1, [idCount]byte{}, time.UnixMilli(1_700_000_000_123))
	oversizedValue = append(oversizedValue, 0, 1, 'k', 0xff, 0xff, 0xff, 0xff)
	tests["oversized value"] = oversizedValue
	tests["truncated value"] = append([]byte(nil), valid[:len(valid)-1]...)
	zeroKeyLength := append([]byte(nil), valid[:sessionHeaderSize]...)
	zeroKeyLength = append(zeroKeyLength, 0, 0, 0, 0, 0, 1, 'v')
	tests["zero key length"] = zeroKeyLength
	duplicateKey := append([]byte(nil), valid...)
	duplicateKey[3] = 2
	duplicateKey = append(duplicateKey, valid[sessionHeaderSize:]...)
	tests["duplicate key"] = duplicateKey
	zeroCreatedAt := append([]byte(nil), valid...)
	for index := 4 + idCount; index < sessionHeaderSize; index++ {
		zeroCreatedAt[index] = 0
	}
	tests["zero creation time"] = zeroCreatedAt

	for name, payload := range tests {
		t.Run(name, func(t *testing.T) {
			cache := core.New[*caching.MemoryCache](16)
			key := guid.NewGuid().ToMicrosoftString()
			cache.Set(key, payload, caching.Options{})
			sessionValue := newTestSession(cache, key, time.Minute, time.Second, false)
			if sessionValue.IsAvailable() {
				t.Fatal("corrupt session was treated as available")
			}
			sessionValue.SetString("ignored", "value")
			if _, ok := sessionValue.TryGetValue("ignored"); ok {
				t.Fatal("write was accepted for a corrupt session")
			}
			waitTask(t, sessionValue.CommitAsync(nil))
		})
	}
}

func TestConcurrentSessionAccess(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	key := guid.NewGuid().ToMicrosoftString()
	sessionValue := newTestSession(cache, key, time.Minute, time.Second, true)
	sessionValue.SetString("initial", "value")

	var wait sync.WaitGroup
	for worker := 0; worker < 16; worker++ {
		wait.Add(1)
		go func(worker int) {
			defer wait.Done()
			for iteration := 0; iteration < 100; iteration++ {
				sessionValue.SetString("key", "value")
				sessionValue.GetString("initial")
				sessionValue.Keys()
				sessionValue.TryGetValue("key")
			}
		}(worker)
	}
	wait.Wait()
}

func TestSessionIdAndShortInteger(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	sessionValue := newTestSession(cache, guid.NewGuid().ToMicrosoftString(), time.Minute, time.Second, true)
	first := sessionValue.Id()
	second := sessionValue.Id()
	if len(first) != 32 || first != second {
		t.Fatalf("session id = %q, %q", first, second)
	}
	sessionValue.Set("short", []byte{1, 2, 3})
	if value := sessionValue.GetInt("short"); value != 0 {
		t.Fatalf("short int = %d, want 0", value)
	}
}

func TestSessionCacheFailuresAreReported(t *testing.T) {
	key := guid.NewGuid().ToMicrosoftString()
	loadFailure := newTestSession(&failingCache{getPanic: true}, key, time.Minute, time.Second, false)
	if loadFailure.IsAvailable() {
		t.Fatal("cache get failure was treated as an available session")
	}
	asyncLoadFailure := newTestSession(&failingCache{getPanic: true}, key, time.Minute, time.Second, false)
	waitTask(t, asyncLoadFailure.LoadAsync(nil))
	if asyncLoadFailure.IsAvailable() {
		t.Fatal("asynchronous cache get failure was treated as an available session")
	}

	setFailure := newTestSession(&failingCache{setPanic: true}, key, time.Minute, time.Second, true)
	setFailure.SetString("name", "value")
	setTask := setFailure.CommitAsync(nil)
	setTask.Wait()
	if err := setFailure.LastError(); err == nil || !strings.Contains(err.Error(), "cache set failed") {
		t.Fatalf("set failure = %v", err)
	}

	refreshFailure := newTestSession(&failingCache{refreshPanic: true}, key, time.Minute, time.Second, false)
	refreshTask := refreshFailure.CommitAsync(nil)
	refreshTask.Wait()
	if err := refreshFailure.LastError(); err == nil || !strings.Contains(err.Error(), "cache refresh failed") {
		t.Fatalf("refresh failure = %v", err)
	}
}

func TestSessionKeysAreCryptographicallyRandom(t *testing.T) {
	seen := make(map[string]struct{}, 256)
	for index := 0; index < 256; index++ {
		key, err := newSessionKey()
		if err != nil {
			t.Fatalf("new session key failed: %v", err)
		}
		if len(key) != sessionKeyLength {
			t.Fatalf("session key length = %d, want %d", len(key), sessionKeyLength)
		}
		if _, err := decodeSessionCookie(key); err != nil {
			t.Fatalf("generated key does not decode: %v", err)
		}
		raw, err := base64.RawURLEncoding.DecodeString(key)
		if err != nil || len(raw) != sessionKeyBytes {
			t.Fatalf("decoded key = %d bytes, %v", len(raw), err)
		}
		if _, exists := seen[key]; exists {
			t.Fatalf("duplicate session key generated at index %d", index)
		}
		seen[key] = struct{}{}
	}
}

func TestSessionIdentifiersAreCryptographicallyRandom(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	first := newTestSession(cache, testSessionKey(t), time.Minute, time.Second, true).Id()
	second := newTestSession(cache, testSessionKey(t), time.Minute, time.Second, true).Id()
	if len(first) != 32 || len(second) != 32 {
		t.Fatalf("session identifier lengths = %d, %d", len(first), len(second))
	}
	if first == second {
		t.Fatal("two sessions received the same identifier")
	}
}

func TestBlockingLoadHonorsIOTimeout(t *testing.T) {
	cache := &blockingCache{
		getStarted: make(chan struct{}),
		getRelease: make(chan struct{}),
	}
	sessionValue := newTestSession(cache, testSessionKey(t), time.Minute, 30*time.Millisecond, false)
	started := time.Now()
	if sessionValue.IsAvailable() {
		t.Fatal("blocked session load was treated as available")
	}
	elapsed := time.Since(started)
	if elapsed > 250*time.Millisecond {
		t.Fatalf("blocked load took %s, expected it to respect the 30ms I/O timeout", elapsed)
	}
	close(cache.getRelease)
}

func TestBlockingCommitHonorsIOTimeout(t *testing.T) {
	cache := &blockingCache{
		setStarted: make(chan struct{}),
		setRelease: make(chan struct{}),
	}
	sessionValue := newTestSession(cache, testSessionKey(t), time.Minute, 30*time.Millisecond, true)
	sessionValue.SetString("name", "value")
	started := time.Now()
	err := sessionValue.CommitNow(nil)
	elapsed := time.Since(started)
	if !errors.Is(err, errSessionIOTimeout) {
		t.Fatalf("commit error = %v, want session I/O timeout", err)
	}
	if elapsed > 250*time.Millisecond {
		t.Fatalf("blocked commit took %s, expected it to respect the 30ms I/O timeout", elapsed)
	}
	if sessionValue.LastError() == nil {
		t.Fatal("timed-out commit did not record its error")
	}
	close(cache.setRelease)
}

func TestOptionsDefaultsAndValidation(t *testing.T) {
	options := core.New[*Options]()
	if options.IdleTimeout().Get() != defaultIdleTimeout {
		t.Fatalf("idle timeout = %v, want %v", options.IdleTimeout().Get(), defaultIdleTimeout)
	}
	if options.IOTimeout().Get() != defaultIOTimeout {
		t.Fatalf("I/O timeout = %v, want %v", options.IOTimeout().Get(), defaultIOTimeout)
	}
	if options.AbsoluteTimeout().Get() != defaultAbsoluteTimeout {
		t.Fatalf("absolute timeout = %v, want %v", options.AbsoluteTimeout().Get(), defaultAbsoluteTimeout)
	}
	if !options.Cookies().Get().HttpOnly().Get() || !options.Cookies().Get().IsEssential().Get() {
		t.Fatal("default cookie security flags are not enabled")
	}
	if !options.Cookies().Get().Secure().Get() {
		t.Fatal("default session cookie is not Secure")
	}
	cookieOptions := options.Cookies().Get().Build()
	if cookieOptions.MaxAge().Get() != 0 {
		t.Fatalf("default session cookie MaxAge = %d, want 0", cookieOptions.MaxAge().Get())
	}
	if !cookieOptions.Expiration().Get().IsZero() {
		t.Fatalf("default session cookie Expiration = %v, want zero", cookieOptions.Expiration().Get())
	}
	options.IOTimeout().Set(2 * time.Second)
	if options.IOTimeout().Get() != 2*time.Second {
		t.Fatalf("I/O timeout = %v, want 2s", options.IOTimeout().Get())
	}
	assertPanics(t, func() { options.IOTimeout().Set(2*time.Second + time.Nanosecond) })
	assertPanics(t, func() { options.IdleTimeout().Set(0) })
	assertPanics(t, func() { options.IOTimeout().Set(-time.Second) })
	assertPanics(t, func() { options.AbsoluteTimeout().Set(0) })
	assertPanics(t, func() { options.AbsoluteTimeout().Set(-time.Hour) })
	assertPanics(t, func() { options.Cookies().Set(nil) })
	assertPanics(t, func() { options.Cookies().Get().Expiration().Set(time.Now()) })
}

func TestSessionFactoryValidation(t *testing.T) {
	factory := &sessionFactory{}
	factory.Ctor_(nil)
	assertPanics(t, func() {
		factory.Create(guid.NewGuid().ToMicrosoftString(), time.Minute, time.Second, func() bool { return true }, true)
	})

	factory.Ctor_(core.New[*caching.MemoryCache](1))
	assertPanics(t, func() { factory.Create("", time.Minute, time.Second, func() bool { return true }, true) })
	assertPanics(t, func() { factory.Create(guid.NewGuid().ToMicrosoftString(), time.Minute, time.Second, nil, true) })
	assertPanics(t, func() {
		factory.Create(guid.NewGuid().ToMicrosoftString(), 0, time.Second, func() bool { return true }, true)
	})
	assertPanics(t, func() {
		factory.Create(guid.NewGuid().ToMicrosoftString(), time.Minute, 0, func() bool { return true }, true)
	})
	assertPanics(t, func() {
		factory.Create(guid.NewGuid().ToMicrosoftString(), time.Minute, time.Second, func() bool { return false }, true)
	})
	assertPanics(t, func() {
		factory.CreateWithAbsolute(guid.NewGuid().ToMicrosoftString(), time.Minute, time.Second, -time.Hour, func() bool { return true }, true)
	})
	if created := factory.CreateWithAbsolute(guid.NewGuid().ToMicrosoftString(), time.Minute, time.Second, time.Hour, func() bool { return true }, true); created == nil {
		t.Fatal("factory did not create a session with an absolute timeout")
	}
}

func TestEncodeDecodeRoundTripAndDeterminism(t *testing.T) {
	store := internal.NewDefaultSessionStore()
	keyB := core.New[*internal.EncodeKey]("b")
	store.SetValue(keyB, []byte("2"))
	keyA := core.New[*internal.EncodeKey]("a")
	store.SetValue(keyA, []byte("1"))
	id := guid.NewGuid().Bytes()
	createdAt := time.UnixMilli(1_700_000_000_123).UTC()

	first, err := encodeSession(id, createdAt, store)
	if err != nil {
		t.Fatal(err)
	}
	second, err := encodeSession(id, createdAt, store)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Fatal("session serialization is not deterministic")
	}
	decoded, err := decodeSession(first)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.ID != id || decoded.Store.Count() != 2 {
		t.Fatalf("round trip id/count = %v/%d", decoded.ID, decoded.Store.Count())
	}
	if !decoded.CreatedAt.Equal(createdAt) {
		t.Fatalf("round trip created at = %s, want %s", decoded.CreatedAt, createdAt)
	}
}

func TestNewSessionPersistsVersion3CreationTime(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	key := guid.NewGuid().ToMicrosoftString()
	createdAt := time.UnixMilli(1_700_000_000_456).UTC()
	created := newTestSessionAt(cache, key, time.Minute, time.Second, true, createdAt)
	created.SetString("name", "value")
	waitTask(t, created.CommitAsync(nil))

	payload := cache.Get(key)
	if payload == nil {
		t.Fatal("session was not persisted")
	}
	decoded, err := decodeSession(payload)
	if err != nil {
		t.Fatal(err)
	}
	if !decoded.CreatedAt.Equal(createdAt) {
		t.Fatalf("persisted created at = %s, want %s", decoded.CreatedAt, createdAt)
	}
	if decoded.Store.Count() != 1 {
		t.Fatalf("persisted entry count = %d, want 1", decoded.Store.Count())
	}
}

func TestEncodeSessionRejectsMissingCreationTime(t *testing.T) {
	store := internal.NewDefaultSessionStore()
	id := guid.NewGuid().Bytes()
	if _, err := encodeSession(id, time.Time{}, store); err == nil {
		t.Fatal("zero creation time was accepted")
	}
	if _, err := encodeSession(id, time.UnixMilli(-1).UTC(), store); err == nil {
		t.Fatal("creation time before the Unix epoch was accepted")
	}
}

func validSessionPayload(t *testing.T) []byte {
	t.Helper()
	store := internal.NewDefaultSessionStore()
	key := core.New[*internal.EncodeKey]("name")
	store.SetValue(key, []byte("value"))
	payload, err := encodeSession(guid.NewGuid().Bytes(), time.UnixMilli(1_700_000_000_123).UTC(), store)
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

func sessionPayloadHeaderForTest(count int, id [idCount]byte, createdAt time.Time) []byte {
	payload := []byte{sessionFormatVersion, byte(count >> 16), byte(count >> 8), byte(count)}
	payload = append(payload, id[:]...)
	var timestamp [sessionCreatedAtSize]byte
	binary.BigEndian.PutUint64(timestamp[:], uint64(createdAt.UnixMilli()))
	payload = append(payload, timestamp[:]...)
	return payload
}

func assertPanics(t *testing.T, action func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic")
		}
	}()
	action()
}

type failingCache struct {
	getPanic     bool
	setPanic     bool
	refreshPanic bool
}

type blockingCache struct {
	failingCache
	getStarted chan struct{}
	getRelease chan struct{}
	getOnce    sync.Once
	setStarted chan struct{}
	setRelease chan struct{}
	setOnce    sync.Once
}

func (t *blockingCache) Get(string) []byte {
	if t.getStarted != nil {
		t.getOnce.Do(func() { close(t.getStarted) })
	}
	if t.getRelease != nil {
		<-t.getRelease
	}
	return nil
}

func (t *blockingCache) Set(string, []byte, caching.Options) {
	if t.setStarted != nil {
		t.setOnce.Do(func() { close(t.setStarted) })
	}
	if t.setRelease != nil {
		<-t.setRelease
	}
}

func (t *failingCache) Get(string) []byte {
	if t.getPanic {
		panic("get")
	}
	return nil
}

func (t *failingCache) GetAsync(key string, cancellationToken *threading.CancellationToken) threading.TaskAny[[]byte] {
	return threading.RunTaskAny(func(states ...any) []byte { return t.Get(key) }, cancellationToken)
}

func (t *failingCache) Refresh(string) {
	if t.refreshPanic {
		panic("refresh")
	}
}

func (t *failingCache) RefreshAsync(key string, cancellationToken *threading.CancellationToken) threading.Task {
	return threading.RunTaskA1(func(string) { t.Refresh(key) }, cancellationToken, key)
}

func (t *failingCache) Remove(string) {}

func (t *failingCache) RemoveAsync(key string, cancellationToken *threading.CancellationToken) threading.Task {
	return threading.RunTaskA1(func(string) { t.Remove(key) }, cancellationToken, key)
}

func (t *failingCache) Set(string, []byte, caching.Options) {
	if t.setPanic {
		panic("set")
	}
}

func (t *failingCache) SetAsync(key string, value []byte, options caching.Options, cancellationToken *threading.CancellationToken) threading.Task {
	return threading.RunTaskA3(func(string, []byte, caching.Options) { t.Set(key, value, options) }, cancellationToken, key, value, options)
}
