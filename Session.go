// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by Apache-style license that can
// be found in the LICENSE file.

package session

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/go-netcore/abs/http/session"
	"github.com/go-netcore/core/caching"
	"github.com/go-netcore/core/threading"
	"github.com/go-netcore/session/internal"
)

const (
	idCount               = 16
	sessionFormatVersion  = byte(3)
	sessionCreatedAtSize  = 8
	sessionHeaderSize     = 4 + idCount + sessionCreatedAtSize
	maxSessionEntries     = 65_535
	maxSessionKeySize     = 65_535
	maxSessionValueSize   = 16 << 20
	maxSessionPayloadSize = 32 << 20
)

type ISession = session.ISession

type decodedSession struct {
	ID        [idCount]byte
	CreatedAt time.Time
	Store     internal.DefaultSessionStore
}

type defaultSession struct {
	_mu              sync.Mutex
	_c               caching.ICache
	_k               string
	_d               time.Duration
	_i               time.Duration
	_absolute        time.Duration
	_now             func() time.Time
	_createdAt       time.Time
	_absoluteExpired bool
	_t               func() bool
	_n               bool
	_isAvailable     bool
	_id              string
	_loaded          bool
	_modified        bool
	_idBytes         [idCount]byte
	_hasID           bool
	_store           internal.IStore
	_loading         bool
	_loadDone        chan struct{}
	_loadErr         error
	_generation      uint64
	_lastError       error
	_rotateApply     func(string) bool
	_rotateRollback  func()
}

func (t *defaultSession) Ctor() {
	t._now = time.Now
	t._store = internal.NewDefaultSessionStore()
}

func (t *defaultSession) Ctor_(c caching.ICache, key string, idle time.Duration, io time.Duration, absolute time.Duration, tryEstablish func() bool, isNew bool) {
	if c == nil {
		panic("session cache cannot be nil")
	}
	if key == "" {
		panic("session key cannot be empty")
	}
	if tryEstablish == nil {
		panic("session establishment delegate cannot be nil")
	}
	if absolute < 0 {
		panic("session absolute timeout cannot be negative")
	}
	t._c = c
	t._k = key
	t._d = idle
	t._i = io
	t._absolute = absolute
	if t._now == nil {
		t._now = time.Now
	}
	t._createdAt = t.now()
	t._t = tryEstablish
	t._n = isNew
	t._store = internal.NewDefaultSessionStore()
}

func (t *defaultSession) now() time.Time {
	if t._now == nil {
		return time.Now()
	}
	return t._now()
}

func (t *defaultSession) IsAvailable() bool {
	return t.load()
}

// AbsoluteExpired reports whether the server-side session has reached its
// absolute lifetime. It is intentionally not part of session.ISession so the
// public interface remains backward compatible.
func (t *defaultSession) AbsoluteExpired() bool {
	t.load()
	t._mu.Lock()
	defer t._mu.Unlock()
	return t._absoluteExpired
}

func (t *defaultSession) Id() string {
	t.load()
	t._mu.Lock()
	defer t._mu.Unlock()
	if t._id == "" {
		id := t.idBytesLocked()
		t._id = hex.EncodeToString(id[:])
	}
	return t._id
}

func (t *defaultSession) Keys() []string {
	t.load()
	t._mu.Lock()
	defer t._mu.Unlock()
	if !t._isAvailable {
		return nil
	}
	keys := t._store.Keys()
	result := make([]string, len(keys))
	for i, key := range keys {
		result[i] = key.KeyString()
	}
	return result
}

func (t *defaultSession) load() bool {
	for {
		t._mu.Lock()
		if t._loaded {
			available := t._isAvailable
			t._mu.Unlock()
			return available
		}
		if t._loading {
			done := t._loadDone
			t._mu.Unlock()
			<-done
			continue
		}
		t._loading = true
		t._loadDone = make(chan struct{})
		cache, key := t._c, t._k
		t._mu.Unlock()

		data, err := t.loadData(cache, key)
		t.finishLoad(data, err)
	}
}

func (t *defaultSession) LoadAsync(cancellationToken *threading.CancellationToken) threading.Task {
	t._mu.Lock()
	if t._loaded {
		t._mu.Unlock()
		return threading.CompletedTask()
	}
	if t._loading {
		done := t._loadDone
		t._mu.Unlock()
		return threading.RunTask(func(states ...any) { <-done }, cancellationToken)
	}
	t._loading = true
	t._loadDone = make(chan struct{})
	cache, key := t._c, t._k
	t._mu.Unlock()

	if cancellationToken != nil && cancellationToken.IsCancel() {
		t.finishLoad(nil, errors.New("session load canceled"))
		return threading.CompletedTask()
	}
	loadTask := threading.RunTask(func(states ...any) {
		data, err := t.loadData(cache, key)
		t.finishLoad(data, err)
	}, cancellationToken)
	return loadTask.Finally(func(states ...any) {
		if loadTask.IsCanceled() {
			t.finishLoad(nil, errors.New("session load canceled"))
		}
	})
}

// loadData 在 IOTimeout 内等待缓存读取完成。ICache 没有接收 context 的同步
// 接口，因此超时只能释放请求 worker；底层缓存调用若永久阻塞，仍会留下一个
// 协作 goroutine，但不会再阻塞请求处理。
func (t *defaultSession) loadData(cache caching.ICache, key string) ([]byte, error) {
	timeout := t._i
	if timeout <= 0 {
		return getSessionData(cache, key)
	}
	type loadResult struct {
		data []byte
		err  error
	}
	task := threading.RunTaskAny(func(...any) loadResult {
		data, err := getSessionData(cache, key)
		return loadResult{data: data, err: err}
	}, nil)
	if !waitTaskWithin(task, timeout) {
		return nil, fmt.Errorf("%w after %s", errSessionIOTimeout, timeout)
	}
	value := task.Result()
	if task.IsCanceled() {
		return nil, fmt.Errorf("%w: %v", errSessionIOTimeout, taskFailureError(task))
	}
	return value.data, value.err
}

func (t *defaultSession) finishLoad(data []byte, loadErr error) {
	t._mu.Lock()
	defer t._mu.Unlock()
	if !t._loading {
		return
	}
	t._loadErr = loadErr
	t._loading = false
	t._loaded = true
	done := t._loadDone
	t._loadDone = nil
	defer close(done)

	if loadErr != nil {
		t.markUnavailableLocked()
		return
	}
	if data == nil {
		if !t._n {
			t.markUnavailableLocked()
			return
		}
		t._isAvailable = true
		return
	}
	decoded, err := decodeSession(data)
	if err != nil {
		t.markUnavailableLocked()
		return
	}
	t._createdAt = decoded.CreatedAt
	if t.isAbsoluteExpiredLocked(t.now()) {
		t._absoluteExpired = true
		t._isAvailable = false
		t._modified = false
		t._store = internal.NewDefaultSessionStore()
		t._id = ""
		t._hasID = false
		t._idBytes = [idCount]byte{}
		return
	}
	t._idBytes = decoded.ID
	t._hasID = true
	t._id = ""
	t._store = decoded.Store
	t._isAvailable = true
	t._modified = false
}

func (t *defaultSession) markUnavailableLocked() {
	t._isAvailable = false
	t._absoluteExpired = false
	t._id = ""
	t._hasID = false
	t._idBytes = [idCount]byte{}
	t._store = internal.NewDefaultSessionStore()
	t._createdAt = time.Time{}
}

func (t *defaultSession) isAbsoluteExpiredLocked(now time.Time) bool {
	if t._absolute <= 0 || t._createdAt.IsZero() {
		return false
	}
	return !now.Before(t._createdAt.Add(t._absolute))
}

func (t *defaultSession) markAbsoluteExpiredLocked() {
	t._absoluteExpired = true
	t._isAvailable = false
	t._modified = false
	t._store = internal.NewDefaultSessionStore()
	t._id = ""
	t._hasID = false
	t._idBytes = [idCount]byte{}
}

// Discard invalidates the session locally and best-effort removes its cached
// payload. The caller should discard the client cookie/key separately.
func (t *defaultSession) Discard() error {
	t.load()
	t._mu.Lock()
	cache, key := t._c, t._k
	t._isAvailable = false
	t._modified = false
	t._store = internal.NewDefaultSessionStore()
	t._id = ""
	t._hasID = false
	t._idBytes = [idCount]byte{}
	t._mu.Unlock()
	return runBounded(t._i, func() error {
		return removeSessionData(cache, key)
	})
}

func (t *defaultSession) CommitAsync(cancellationToken *threading.CancellationToken) threading.Task {
	source := createIOToken(cancellationToken)

	t._mu.Lock()
	t._lastError = nil
	if t._loaded && !t._isAvailable {
		t._mu.Unlock()
		source.Dispose()
		return threading.CompletedTask()
	}
	if t.isAbsoluteExpiredLocked(t.now()) {
		t.markAbsoluteExpiredLocked()
		cache, key := t._c, t._k
		t._mu.Unlock()
		return t.startIOTask(func() error {
			return removeSessionData(cache, key)
		}, source)
	}
	if !t._modified {
		if t._n {
			t._mu.Unlock()
			source.Dispose()
			return threading.CompletedTask()
		}
		cache, key := t._c, t._k
		t._mu.Unlock()
		return t.startIOTask(func() error {
			return refreshSessionData(cache, key)
		}, source)
	}

	payload, err := encodeSession(t.idBytesLocked(), t._createdAt, t._store)
	if err != nil {
		t._lastError = err
		t._mu.Unlock()
		source.Dispose()
		return threading.CompletedTask()
	}
	key, cache, idle, generation := t._k, t._c, t._d, t._generation
	t._mu.Unlock()

	options := caching.Options{}
	if idle > 0 {
		options.SlidingExpiration = idle
	}
	return t.startIOTask(func() error {
		if err := setSessionData(cache, key, payload, options); err != nil {
			return err
		}
		t.markCommitted(generation)
		return nil
	}, source)
}

// CommitNow 在当前 goroutine 发起一次有界提交，不向工作池追加任务。
// 该方法是 session 中间件的内部优化接口，公开的 CommitAsync 语义保持不变。
func (t *defaultSession) CommitNow(cancellationToken *threading.CancellationToken) error {
	if cancellationToken != nil && cancellationToken.IsCancel() {
		return errors.New("session commit canceled")
	}
	t._mu.Lock()
	t._lastError = nil
	if t._loaded && !t._isAvailable {
		t._mu.Unlock()
		return nil
	}
	if t.isAbsoluteExpiredLocked(t.now()) {
		t.markAbsoluteExpiredLocked()
		cache, key, timeout := t._c, t._k, t._i
		t._mu.Unlock()
		err := runBounded(timeout, func() error {
			return removeSessionData(cache, key)
		})
		if err != nil {
			t.setLastError(err)
		}
		return err
	}
	if !t._modified {
		if t._n {
			t._mu.Unlock()
			return nil
		}
		cache, key, timeout := t._c, t._k, t._i
		t._mu.Unlock()
		err := runBounded(timeout, func() error {
			return refreshSessionData(cache, key)
		})
		if err != nil {
			t.setLastError(err)
		}
		return err
	}
	payload, err := encodeSession(t.idBytesLocked(), t._createdAt, t._store)
	if err != nil {
		t._lastError = err
		t._mu.Unlock()
		return err
	}
	key, cache, idle, generation, timeout := t._k, t._c, t._d, t._generation, t._i
	t._mu.Unlock()

	options := caching.Options{}
	if idle > 0 {
		options.SlidingExpiration = idle
	}
	err = runBounded(timeout, func() error {
		if err := setSessionData(cache, key, payload, options); err != nil {
			return err
		}
		t.markCommitted(generation)
		return nil
	})
	if err != nil {
		t.setLastError(err)
	}
	return err
}

func (t *defaultSession) setLastError(err error) {
	t._mu.Lock()
	t._lastError = err
	t._mu.Unlock()
}

func (t *defaultSession) markCommitted(generation uint64) {
	t._mu.Lock()
	defer t._mu.Unlock()
	if t._generation == generation {
		t._modified = false
	}
}

// LastError returns the result of the most recent commit attempt.
func (t *defaultSession) LastError() error {
	t._mu.Lock()
	defer t._mu.Unlock()
	return t._lastError
}

// SetRotationHandler 安装 Cookie 轮换回调。apply 成功表示新 Cookie 已登记，
// rollback 用于在后续缓存操作失败时撤销尚未发送的 Cookie。
func (t *defaultSession) SetRotationHandler(apply func(string) bool, rollback func()) {
	if apply == nil || rollback == nil {
		panic("session rotation handler cannot be nil")
	}
	t._mu.Lock()
	defer t._mu.Unlock()
	t._rotateApply = apply
	t._rotateRollback = rollback
}

// Rotate 原子迁移会话到新的服务端 key：先写新载荷，再登记新 Cookie，
// 最后删除旧缓存。任何一步失败都不会向浏览器发出指向空载荷的新 Cookie。
func (t *defaultSession) Rotate(cancellationToken *threading.CancellationToken) (string, error) {
	if cancellationToken != nil && cancellationToken.IsCancel() {
		return "", errors.New("session rotation canceled")
	}
	t.load()
	t._mu.Lock()
	if !t._isAvailable {
		t._mu.Unlock()
		return "", errors.New("session is not available")
	}
	if t._rotateApply == nil || t._rotateRollback == nil {
		t._mu.Unlock()
		return "", errors.New("session rotation is not configured")
	}
	oldKey, cache := t._k, t._c
	createdAt, store, timeout := t._createdAt, t._store, t._i
	generation := t._generation
	newKey, err := newSessionKey()
	if err != nil {
		t._mu.Unlock()
		return "", err
	}
	payload, err := encodeSession(newSessionID(), createdAt, store)
	if err != nil {
		t._mu.Unlock()
		return "", err
	}
	apply, rollback := t._rotateApply, t._rotateRollback
	t._mu.Unlock()

	options := caching.Options{}
	if t._d > 0 {
		options.SlidingExpiration = t._d
	}
	if err := runBounded(timeout, func() error {
		return setSessionData(cache, newKey, payload, options)
	}); err != nil {
		return "", err
	}
	if !apply(newKey) {
		_ = runBounded(timeout, func() error {
			return removeSessionData(cache, newKey)
		})
		return "", errors.New("the response has already started; session cannot be rotated")
	}
	if err := runBounded(timeout, func() error {
		return removeSessionData(cache, oldKey)
	}); err != nil {
		rollback()
		_ = runBounded(timeout, func() error {
			return removeSessionData(cache, newKey)
		})
		return "", err
	}
	t._mu.Lock()
	t._k = newKey
	if t._generation == generation {
		t._modified = false
	}
	t._mu.Unlock()
	return newKey, nil
}

// LoadError 返回最近一次加载中的缓存错误。缓存未命中和载荷损坏不计入该
// 错误，只有后端故障与超时才会上报，中间件据此避免轮换仍然有效的 Cookie。
func (t *defaultSession) LoadError() error {
	t._mu.Lock()
	defer t._mu.Unlock()
	return t._loadErr
}

func (t *defaultSession) startIOTask(action func() error, source *threading.CancellationTokenSource) threading.Task {
	if source == nil {
		panic("session I/O cancellation source cannot be nil")
	}
	task := threading.NewTask(func(states ...any) {
		defer source.Dispose()
		source.CancelAfter(durationMilliseconds(t._i))
		if err := action(); err != nil {
			t._mu.Lock()
			t._lastError = err
			t._mu.Unlock()
		}
	})
	task.Start(source.Token())
	return task
}

func (t *defaultSession) TryGetValue(key string) ([]byte, bool) {
	t.load()
	t._mu.Lock()
	defer t._mu.Unlock()
	if !t._isAvailable {
		return nil, false
	}
	encoded := &internal.EncodeKey{}
	encoded.Ctor(key)
	value, ok := t._store.TryGetValue(encoded)
	if !ok {
		return nil, false
	}
	return append([]byte(nil), value...), true
}

func (t *defaultSession) Set(key string, val []byte) {
	if val == nil {
		panic("session value cannot be nil")
	}
	if key == "" {
		panic("session key cannot be empty")
	}
	if len(key) > maxSessionKeySize {
		panic("the session key length must be less than 65536")
	}
	if len(val) > maxSessionValueSize {
		panic("the session value is too large")
	}
	t.load()
	t._mu.Lock()
	defer t._mu.Unlock()
	if !t._isAvailable {
		return
	}
	encoded := &internal.EncodeKey{}
	encoded.Ctor(key)
	if _, exists := t._store.TryGetValue(encoded); !exists && t._store.Count() >= maxSessionEntries {
		panic("the number of session entries exceeds the supported limit")
	}
	if !t._t() {
		panic("the response has already started; session changes cannot be established")
	}
	t._store.SetValue(encoded, val)
	t._modified = true
	t._generation++
}

func (t *defaultSession) Remove(key string) {
	if key == "" {
		return
	}
	t.load()
	t._mu.Lock()
	defer t._mu.Unlock()
	if !t._isAvailable {
		return
	}
	encoded := &internal.EncodeKey{}
	encoded.Ctor(key)
	if t._store.Remove(encoded) {
		t._modified = true
		t._generation++
	}
}

func (t *defaultSession) Clear() {
	t.load()
	t._mu.Lock()
	defer t._mu.Unlock()
	if !t._isAvailable || t._store.Count() == 0 {
		return
	}
	t._store.Clear()
	t._modified = true
	t._generation++
}

func (t *defaultSession) GetInt(key string) int {
	data, ok := t.TryGetValue(key)
	if !ok || len(data) < 4 {
		return 0
	}
	return int(int32(binary.BigEndian.Uint32(data[:4])))
}

func (t *defaultSession) SetInt(key string, val int) {
	data := make([]byte, 4)
	binary.BigEndian.PutUint32(data, uint32(val))
	t.Set(key, data)
}

func (t *defaultSession) GetString(key string) string {
	data, ok := t.TryGetValue(key)
	if !ok {
		return ""
	}
	return string(data)
}

func (t *defaultSession) SetString(key, val string) {
	t.Set(key, []byte(val))
}

func (t *defaultSession) idBytesLocked() [idCount]byte {
	if !t._hasID {
		t._idBytes = newSessionID()
		t._hasID = true
	}
	return t._idBytes
}

// runBounded 通过全局伪线程池执行可能阻塞的缓存调用，并最多等待 timeout。
// 超时后调用方立即返回，底层调用仍由池中的任务继续完成或在缓存实现返回后退出。
func runBounded(timeout time.Duration, action func() error) error {
	if action == nil {
		return errors.New("session I/O action cannot be nil")
	}
	if timeout <= 0 {
		return action()
	}
	task := threading.RunTaskAny(func(...any) (result error) {
		defer func() {
			if recovered := recover(); recovered != nil {
				result = fmt.Errorf("session I/O operation failed: %v", recovered)
			}
		}()
		return action()
	}, nil)
	if !waitTaskWithin(task, timeout) {
		return fmt.Errorf("%w after %s", errSessionIOTimeout, timeout)
	}
	if task.IsCanceled() {
		return errors.New("session I/O task was canceled")
	}
	return task.Result()
}

func waitTaskWithin(task threading.Task, timeout time.Duration) bool {
	if task == nil {
		return false
	}
	milliseconds := int(timeout / time.Millisecond)
	if milliseconds < 1 {
		milliseconds = 1
	}
	<-task.AsyncWaitHandle().WaitOne(milliseconds)
	return task.IsCompleted() || task.IsCanceled()
}

func taskFailureError(task threading.Task) error {
	if task == nil {
		return errors.New("session task is nil")
	}
	if failed, ok := task.(threading.TaskWithError); ok {
		if err := failed.Error(); err != nil {
			return err
		}
	}
	if task.IsCanceled() {
		return errors.New("session task was canceled")
	}
	return nil
}

func encodeSession(id [idCount]byte, createdAt time.Time, store internal.IStore) ([]byte, error) {
	if store == nil {
		return nil, errors.New("session store cannot be nil")
	}
	if createdAt.IsZero() {
		return nil, errors.New("session creation time cannot be zero")
	}
	createdAtMillis := createdAt.UTC().UnixMilli()
	if createdAtMillis <= 0 {
		return nil, fmt.Errorf("session creation time %s is before the Unix epoch", createdAt.UTC().Format(time.RFC3339Nano))
	}
	keys := store.Keys()
	count := len(keys)
	if count > maxSessionEntries {
		return nil, fmt.Errorf("session entry count %d exceeds limit %d", count, maxSessionEntries)
	}

	result := make([]byte, 0, sessionHeaderSize+count*16)
	result = append(result, sessionFormatVersion, byte(count>>16), byte(count>>8), byte(count))
	result = append(result, id[:]...)
	var createdAtBytes [sessionCreatedAtSize]byte
	binary.BigEndian.PutUint64(createdAtBytes[:], uint64(createdAtMillis))
	result = append(result, createdAtBytes[:]...)
	for _, key := range keys {
		keyBytes := key.KeyBytes()
		if len(keyBytes) == 0 || len(keyBytes) > maxSessionKeySize {
			return nil, fmt.Errorf("session key length %d is invalid", len(keyBytes))
		}
		value, ok := store.TryGetValue(key)
		if !ok {
			return nil, fmt.Errorf("session key %q disappeared during serialization", key.KeyString())
		}
		if len(value) > maxSessionValueSize {
			return nil, fmt.Errorf("session value for key %q is too large", key.KeyString())
		}
		required := 2 + len(keyBytes) + 4 + len(value)
		if len(result)+required > maxSessionPayloadSize {
			return nil, fmt.Errorf("session payload exceeds limit %d", maxSessionPayloadSize)
		}
		result = append(result, byte(len(keyBytes)>>8), byte(len(keyBytes)))
		result = append(result, keyBytes...)
		result = append(result, byte(len(value)>>24), byte(len(value)>>16), byte(len(value)>>8), byte(len(value)))
		result = append(result, value...)
	}
	return result, nil
}

func decodeSession(data []byte) (decodedSession, error) {
	decoded := decodedSession{Store: internal.NewDefaultSessionStore()}
	if len(data) == 0 {
		return decoded, errors.New("session payload is empty")
	}
	if len(data) > maxSessionPayloadSize {
		return decoded, fmt.Errorf("session payload exceeds limit %d", maxSessionPayloadSize)
	}
	if data[0] != sessionFormatVersion {
		return decoded, fmt.Errorf("unsupported session format version %d", data[0])
	}
	if len(data) < 4+idCount {
		return decoded, errors.New("session payload is truncated before the session identifier")
	}
	count := int(data[1])<<16 | int(data[2])<<8 | int(data[3])
	if count > maxSessionEntries {
		return decoded, fmt.Errorf("session entry count %d exceeds limit %d", count, maxSessionEntries)
	}
	offset := 4
	copy(decoded.ID[:], data[offset:offset+idCount])
	offset += idCount
	if len(data) < sessionHeaderSize {
		return decoded, errors.New("session payload is truncated before the creation time")
	}
	createdAtMillis := int64(binary.BigEndian.Uint64(data[offset : offset+sessionCreatedAtSize]))
	offset += sessionCreatedAtSize
	if createdAtMillis <= 0 {
		return decoded, fmt.Errorf("session creation time %d is invalid", createdAtMillis)
	}
	decoded.CreatedAt = time.UnixMilli(createdAtMillis).UTC()
	seen := make(map[string]struct{}, count)
	for index := 0; index < count; index++ {
		if len(data)-offset < 2 {
			return decoded, fmt.Errorf("session key length %d is truncated", index)
		}
		keyLength := int(data[offset])<<8 | int(data[offset+1])
		offset += 2
		if keyLength == 0 || keyLength > maxSessionKeySize {
			return decoded, fmt.Errorf("session key length %d is invalid", keyLength)
		}
		if len(data)-offset < keyLength+4 {
			return decoded, fmt.Errorf("session key %d is truncated", index)
		}
		keyBytes := data[offset : offset+keyLength]
		offset += keyLength
		rawValueLength := binary.BigEndian.Uint32(data[offset : offset+4])
		offset += 4
		if rawValueLength > maxSessionValueSize {
			return decoded, fmt.Errorf("session value for key %q is too large", string(keyBytes))
		}
		valueLength := int(rawValueLength)
		if len(data)-offset < valueLength {
			return decoded, fmt.Errorf("session value for key %q is truncated", string(keyBytes))
		}
		keyString := string(keyBytes)
		if _, exists := seen[keyString]; exists {
			return decoded, fmt.Errorf("duplicate session key %q", keyString)
		}
		seen[keyString] = struct{}{}
		key := &internal.EncodeKey{}
		key.Ctor_(keyBytes)
		decoded.Store.SetValue(key, data[offset:offset+valueLength])
		offset += valueLength
	}
	if offset != len(data) {
		return decoded, fmt.Errorf("session payload has %d trailing bytes", len(data)-offset)
	}
	return decoded, nil
}

func getSessionData(cache caching.ICache, key string) (data []byte, err error) {
	if cache == nil {
		return nil, errors.New("session cache cannot be nil")
	}
	defer func() {
		if value := recover(); value != nil {
			err = fmt.Errorf("session cache get failed: %v", value)
		}
	}()
	return cache.Get(key), nil
}

func setSessionData(cache caching.ICache, key string, value []byte, options caching.Options) (err error) {
	if cache == nil {
		return errors.New("session cache cannot be nil")
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("session cache set failed: %v", recovered)
		}
	}()
	cache.Set(key, value, options)
	return nil
}

func refreshSessionData(cache caching.ICache, key string) (err error) {
	if cache == nil {
		return errors.New("session cache cannot be nil")
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("session cache refresh failed: %v", recovered)
		}
	}()
	cache.Refresh(key)
	return nil
}

func removeSessionData(cache caching.ICache, key string) (err error) {
	if cache == nil {
		return errors.New("session cache cannot be nil")
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("session cache remove failed: %v", recovered)
		}
	}()
	cache.Remove(key)
	return nil
}

func createIOToken(parent *threading.CancellationToken) *threading.CancellationTokenSource {
	return threading.CreateLinkedTokenSource(parent)
}

func durationMilliseconds(value time.Duration) int {
	if value <= 0 {
		return 0
	}
	maxInt := int64(^uint(0) >> 1)
	milliseconds := value.Milliseconds()
	if milliseconds < maxInt && value%time.Millisecond != 0 {
		milliseconds++
	}
	if milliseconds > maxInt {
		return int(maxInt)
	}
	return int(milliseconds)
}
