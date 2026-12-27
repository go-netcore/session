// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by the Apache License 2.0, which can
// be found in the LICENSE file.

package internal

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/go-netcore/core/caching"
	"github.com/go-netcore/core/threading"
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

// decodedSession 是版本 3 会话载荷反序列化后的结果。
type decodedSession struct {
	ID        [idCount]byte
	CreatedAt time.Time
	Store     DefaultSessionStore
}

// sessionLoadFailure 区分缓存故障与载荷无效，避免把缓存故障误判为会话失效。
type sessionLoadFailure uint8

const (
	sessionLoadFailureNone sessionLoadFailure = iota
	sessionLoadFailureStore
	sessionLoadFailureInvalid
)

// DefaultSession 是 ISession 的默认实现，维护单次请求内的加载、存储和轮换状态。
type DefaultSession struct {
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
	_store           IStore
	_loading         bool
	_loadDone        chan struct{}
	_err             error
	_loadFailure     sessionLoadFailure
	_generation      uint64
	_rotateApply     func(string) bool
	_rotateRollback  func() bool
}

func (t *DefaultSession) Ctor() {
	t._now = time.Now
	t._store = NewDefaultSessionStore()
}

func (t *DefaultSession) Ctor_(c caching.ICache, key string, idle time.Duration, io time.Duration, absolute time.Duration, tryEstablish func() bool, isNew bool) {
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
	t._store = NewDefaultSessionStore()
	t._loadFailure = sessionLoadFailureNone
}

func (t *DefaultSession) now() time.Time {
	if t._now == nil {
		return time.Now()
	}
	return t._now()
}

// IsAvailable 按需加载会话并报告当前是否可用。
func (t *DefaultSession) IsAvailable() bool {
	return t.load()
}

// AbsoluteExpired 报告会话是否已达到不可续期的绝对超时。已加载会话和新会话
// 直接判断；尚未加载的既有会话按需读取缓存。该方法不属于 session.ISession，
// 以保持公开接口兼容。
func (t *DefaultSession) AbsoluteExpired() bool {
	t._mu.Lock()
	if t._loaded || t._n {
		expired := t.absoluteExpiredNowLocked(t.now())
		t._mu.Unlock()
		return expired
	}
	t._mu.Unlock()

	t.load()
	t._mu.Lock()
	defer t._mu.Unlock()
	return t.absoluteExpiredNowLocked(t.now())
}

// Id 返回服务端会话标识的十六进制字符串；会话不可用时返回空字符串。
func (t *DefaultSession) Id() string {
	t.load()
	t._mu.Lock()
	defer t._mu.Unlock()
	if !t._isAvailable {
		return ""
	}
	if t._id == "" {
		id := t.idBytesLocked()
		t._id = hex.EncodeToString(id[:])
	}
	return t._id
}

// Keys 返回会话键的字典序快照；会话不可用时返回 nil。
func (t *DefaultSession) Keys() []string {
	t.load()
	t._mu.Lock()
	defer t._mu.Unlock()
	if !t._isAvailable {
		return nil
	}
	return t._store.Keys()
}

// load 串行化同一会话实例的首次加载，并等待正在进行的加载完成。
func (t *DefaultSession) load() bool {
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

		data, err := t.loadData(cache, key, nil)
		t.finishLoad(data, err)
	}
}

// LoadAsync 异步加载会话；已加载时返回已完成任务，预取消时返回取消任务。
func (t *DefaultSession) LoadAsync(cancellationToken *threading.CancellationToken) threading.Task {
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
		return canceledTask(cancellationToken)
	}
	loadTask := threading.RunTask(func(states ...any) {
		data, err := t.loadData(cache, key, cancellationToken)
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
func (t *DefaultSession) loadData(cache caching.ICache, key string, cancellationToken *threading.CancellationToken) ([]byte, error) {
	timeout := t._i
	if timeout <= 0 {
		if cancellationToken != nil && cancellationToken.IsCancel() {
			return nil, errors.New("session load canceled")
		}
		return getSessionData(cache, key)
	}
	type loadResult struct {
		data []byte
		err  error
	}
	task := threading.RunTaskAny(func(...any) loadResult {
		data, err := getSessionData(cache, key)
		return loadResult{data: data, err: err}
	}, cancellationToken)
	if !waitTaskWithin(task, timeout) {
		return nil, fmt.Errorf("%w after %s", errSessionIOTimeout, timeout)
	}
	if err := threading.TaskErrorOf(task); err != nil {
		return nil, err
	}
	if task.IsCanceled() {
		if cancellationToken != nil && cancellationToken.IsCancel() {
			return nil, errors.New("session load canceled")
		}
		return nil, errors.New("session load task was canceled")
	}
	value := task.Result()
	return value.data, value.err
}

// finishLoad 在加载完成后更新状态，并区分缓存故障、缺失、载荷损坏和绝对超时。
func (t *DefaultSession) finishLoad(data []byte, loadErr error) {
	t._mu.Lock()
	defer t._mu.Unlock()
	if !t._loading {
		return
	}
	t._loading = false
	t._loaded = true
	done := t._loadDone
	t._loadDone = nil
	defer close(done)

	if loadErr != nil {
		t._err = loadErr
		t._loadFailure = sessionLoadFailureStore
		t.markUnavailableLocked()
		return
	}
	if data == nil {
		t._err = nil
		t._loadFailure = sessionLoadFailureNone
		if !t._n {
			t.markUnavailableLocked()
			return
		}
		t._isAvailable = true
		return
	}
	decoded, err := DecodeSession(data)
	if err != nil {
		t._err = err
		t._loadFailure = sessionLoadFailureInvalid
		t.markUnavailableLocked()
		return
	}
	t._createdAt = decoded.CreatedAt
	if t.isAbsoluteExpiredLocked(t.now()) {
		t._err = nil
		t._loadFailure = sessionLoadFailureNone
		t._absoluteExpired = true
		t._isAvailable = false
		t._modified = false
		t._store = NewDefaultSessionStore()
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
	t._err = nil
	t._loadFailure = sessionLoadFailureNone
}

// PreserveCookieOnLoadFailure 报告加载失败是否来自缓存故障；只有缓存故障才应
// 保留浏览器现有 Cookie。
func (t *DefaultSession) PreserveCookieOnLoadFailure() bool {
	t._mu.Lock()
	defer t._mu.Unlock()
	return t._loadFailure == sessionLoadFailureStore
}

// markUnavailableLocked 在持有锁时将会话重置为不可用并清空内存状态。
func (t *DefaultSession) markUnavailableLocked() {
	t._isAvailable = false
	t._absoluteExpired = false
	t._id = ""
	t._hasID = false
	t._idBytes = [idCount]byte{}
	t._store = NewDefaultSessionStore()
	t._createdAt = time.Time{}
}

// isAbsoluteExpiredLocked 在持有锁时判断会话是否达到绝对超时。
func (t *DefaultSession) isAbsoluteExpiredLocked(now time.Time) bool {
	if t._absolute <= 0 || t._createdAt.IsZero() {
		return false
	}
	return !now.Before(t._createdAt.Add(t._absolute))
}

// absoluteExpiredNowLocked 在持有锁时同时考虑已标记过期和当前时刻已达到期限。
func (t *DefaultSession) absoluteExpiredNowLocked(now time.Time) bool {
	return t._absoluteExpired || t.isAbsoluteExpiredLocked(now)
}

// markAbsoluteExpiredLocked 在持有锁时标记绝对超时并清空会话内容。
func (t *DefaultSession) markAbsoluteExpiredLocked() {
	t._absoluteExpired = true
	t._isAvailable = false
	t._modified = false
	t._loadFailure = sessionLoadFailureNone
	t._store = NewDefaultSessionStore()
	t._id = ""
	t._hasID = false
	t._idBytes = [idCount]byte{}
}

// CommitAsync 持久化待提交修改并刷新空闲期限。已修改会话重新编码并写入；
// 未修改的既有会话调用 Refresh；未修改的新会话直接完成；绝对超时会话移除旧条目
// 并返回绝对过期错误。
func (t *DefaultSession) CommitAsync(cancellationToken *threading.CancellationToken) threading.Task {
	if cancellationToken != nil && cancellationToken.IsCancel() {
		err := errors.New("session commit canceled")
		t.setError(err)
		return threading.FromError(err)
	}

	t._mu.Lock()
	if t._loaded && !t._isAvailable {
		expired := t._absoluteExpired
		t._mu.Unlock()
		if expired {
			return t.absoluteExpiredTask()
		}
		return threading.CompletedTask()
	}
	if t.absoluteExpiredNowLocked(t.now()) {
		t.markAbsoluteExpiredLocked()
		cache, key := t._c, t._k
		t._mu.Unlock()
		return t.startIOTask(cancellationToken, func() error {
			if err := removeSessionData(cache, key); err != nil {
				return err
			}
			return errSessionAbsoluteExpired
		})
	}
	if !t._modified {
		if t._n {
			t._mu.Unlock()
			return threading.CompletedTask()
		}
		cache, key := t._c, t._k
		t._mu.Unlock()
		return t.startIOTask(cancellationToken, func() error {
			if err := refreshSessionData(cache, key); err != nil {
				return err
			}
			t._mu.Lock()
			expired := t.absoluteExpiredNowLocked(t.now())
			if expired {
				t.markAbsoluteExpiredLocked()
			}
			t._mu.Unlock()
			if !expired {
				return nil
			}
			if err := removeSessionData(cache, key); err != nil {
				return err
			}
			return errSessionAbsoluteExpired
		})
	}

	payload, err := EncodeSession(t.idBytesLocked(), t._createdAt, t._store)
	if err != nil {
		t._err = err
		t._mu.Unlock()
		return threading.FromError(err)
	}
	key, cache, idle, generation := t._k, t._c, t._d, t._generation
	t._mu.Unlock()

	options := caching.Options{}
	if idle > 0 {
		options.SlidingExpiration = idle
	}
	return t.startIOTask(cancellationToken, func() error {
		if err := setSessionData(cache, key, payload, options); err != nil {
			return err
		}
		t._mu.Lock()
		expired := t.absoluteExpiredNowLocked(t.now())
		if expired {
			t.markAbsoluteExpiredLocked()
		} else if t._generation == generation {
			t._modified = false
		}
		t._mu.Unlock()
		if !expired {
			return nil
		}
		if err := removeSessionData(cache, key); err != nil {
			return err
		}
		return errSessionAbsoluteExpired
	})
}

// absoluteExpiredTask 创建已报绝对过期错误的失败任务，并同步最近错误。
func (t *DefaultSession) absoluteExpiredTask() threading.Task {
	t.setError(errSessionAbsoluteExpired)
	return threading.FromError(errSessionAbsoluteExpired)
}

// startIOTask 将提交动作交给伪线程池执行，并把任务错误与最近一次会话错误
// 保持一致。调用方负责在 IOTimeout 内等待任务完成。
func (t *DefaultSession) startIOTask(cancellationToken *threading.CancellationToken, action func() error) threading.Task {
	return threading.RunTaskWithError(func(...any) error {
		err := executeSessionIOAction(action)
		if err == nil && cancellationToken != nil && cancellationToken.IsCancel() {
			err = errors.New("session commit canceled")
		}
		if err != nil {
			t.setError(err)
			return err
		}
		t.clearError()
		return nil
	}, cancellationToken)
}

// setError 记录最近一次会话错误。
func (t *DefaultSession) setError(err error) {
	t._mu.Lock()
	t._err = err
	t._mu.Unlock()
}

// clearError 在会话操作成功后清除之前的错误。
func (t *DefaultSession) clearError() {
	t._mu.Lock()
	t._err = nil
	t._mu.Unlock()
}

// SetRotationHandler 安装 Cookie 轮换回调。apply 成功表示新 Cookie 已登记，
// rollback 返回是否成功撤销尚未发送的 Cookie。
func (t *DefaultSession) SetRotationHandler(apply func(string) bool, rollback func() bool) {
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
// Rotate 不是线程安全的，调用方必须保证同一会话实例上的 Rotate 与提交操作
// 串行执行。
func (t *DefaultSession) Rotate(cancellationToken *threading.CancellationToken) (newKey string, err error) {
	defer func() {
		if err != nil {
			t.setError(err)
			return
		}
		t.clearError()
	}()
	if cancellationToken != nil && cancellationToken.IsCancel() {
		return "", errors.New("session rotation canceled")
	}
	t.load()
	t._mu.Lock()
	if t._absoluteExpired || t.isAbsoluteExpiredLocked(t.now()) {
		t.markAbsoluteExpiredLocked()
		cache, key, timeout := t._c, t._k, t._i
		t._mu.Unlock()
		if removeErr := runBounded(timeout, func() error {
			return removeSessionData(cache, key)
		}); removeErr != nil {
			return "", fmt.Errorf("%w: removing the expired session failed: %v", errSessionAbsoluteExpired, removeErr)
		}
		return "", errSessionAbsoluteExpired
	}
	if !t._isAvailable {
		cause := t._err
		t._mu.Unlock()
		if cause != nil {
			return "", cause
		}
		return "", errors.New("session is not available")
	}
	if t._rotateApply == nil || t._rotateRollback == nil {
		t._mu.Unlock()
		return "", errors.New("session rotation is not configured")
	}
	oldKey, cache := t._k, t._c
	createdAt, store, timeout, idle := t._createdAt, t._store, t._i, t._d
	generation := t._generation
	newKey, err = NewSessionKey()
	if err != nil {
		t._mu.Unlock()
		return "", err
	}
	newID := newSessionID()
	payload, err := EncodeSession(newID, createdAt, store)
	if err != nil {
		t._mu.Unlock()
		return "", err
	}
	apply, rollback := t._rotateApply, t._rotateRollback
	t._mu.Unlock()

	options := caching.Options{}
	if idle > 0 {
		options.SlidingExpiration = idle
	}
	if err := runBounded(timeout, func() error {
		return setSessionData(cache, newKey, payload, options)
	}); err != nil {
		return "", err
	}
	t._mu.Lock()
	expired := t.absoluteExpiredNowLocked(t.now())
	if expired {
		t.markAbsoluteExpiredLocked()
	}
	t._mu.Unlock()
	if expired {
		if err := runBounded(timeout, func() error {
			return removeSessionData(cache, newKey)
		}); err != nil {
			return "", fmt.Errorf("%w: removing the expired session failed: %v", errSessionAbsoluteExpired, err)
		}
		if err := runBounded(timeout, func() error {
			return removeSessionData(cache, oldKey)
		}); err != nil {
			return "", fmt.Errorf("%w: removing the expired session failed: %v", errSessionAbsoluteExpired, err)
		}
		return "", errSessionAbsoluteExpired
	}
	if !apply(newKey) {
		_ = runBounded(timeout, func() error {
			return removeSessionData(cache, newKey)
		})
		return "", errors.New("the session cannot be rotated after the response has started or the session has been replaced")
	}
	if err := runBounded(timeout, func() error {
		return removeSessionData(cache, oldKey)
	}); err != nil {
		if !rollback() {
			t._mu.Lock()
			t._k = newKey
			t._idBytes = newID
			t._hasID = true
			t._id = ""
			if t._generation == generation {
				t._modified = false
			}
			t._mu.Unlock()
			return newKey, fmt.Errorf("session rotated but removing the old session failed: %w", err)
		}
		_ = runBounded(timeout, func() error {
			return removeSessionData(cache, newKey)
		})
		return "", err
	}
	t._mu.Lock()
	t._k = newKey
	t._idBytes = newID
	t._hasID = true
	t._id = ""
	if t._generation == generation {
		t._modified = false
	}
	t._mu.Unlock()
	return newKey, nil
}

// Error 返回最近一次会话加载、序列化或缓存操作的错误。成功的操作会清除
// 之前的错误；没有错误时返回空字符串。
func (t *DefaultSession) Error() string {
	t._mu.Lock()
	defer t._mu.Unlock()
	if t._err == nil {
		return ""
	}
	return t._err.Error()
}

// Unwrap 返回最近一次会话错误的底层错误，使 errors.Is 和 errors.As 可以
// 识别超时等哨兵错误。
func (t *DefaultSession) Unwrap() error {
	t._mu.Lock()
	defer t._mu.Unlock()
	return t._err
}

// TryGetValue 返回值的独立字节切片并报告键是否存在；会话不可用时返回 nil 和 false。
func (t *DefaultSession) TryGetValue(key string) ([]byte, bool) {
	value, ok := t.tryGetString(key)
	if !ok {
		return nil, false
	}
	return []byte(value), true
}

// tryGetString 加载并读取字符串值，供字节和类型化读取方法复用。
func (t *DefaultSession) tryGetString(key string) (string, bool) {
	t.load()
	t._mu.Lock()
	defer t._mu.Unlock()
	if !t._isAvailable {
		return "", false
	}
	return t._store.TryGetString(key)
}

// Set 存储原始字节值。会话不可用时静默忽略；nil 值、非法键、容量超限，或
// 尚未建立的新会话在响应开始后写入时会 panic。
func (t *DefaultSession) Set(key string, val []byte) {
	if val == nil {
		panic("session value cannot be nil")
	}
	validateSessionKey(key)
	if len(val) > maxSessionValueSize {
		panic("the session value is too large")
	}
	t.load()
	t._mu.Lock()
	defer t._mu.Unlock()
	if !t._isAvailable {
		return
	}
	if !t._store.Contains(key) && t._store.Count() >= maxSessionEntries {
		panic("the number of session entries exceeds the supported limit")
	}
	if !t._t() {
		panic("the response has already started; session changes cannot be established")
	}
	t._store.SetString(key, string(val))
	t._modified = true
	t._generation++
}

// validateSessionKey 校验会话键非空且长度不超过 65535 字节，否则 panic。
func validateSessionKey(key string) {
	if key == "" {
		panic("session key cannot be empty")
	}
	if len(key) > maxSessionKeySize {
		panic("the session key length must be less than 65536")
	}
}

// Remove 删除指定键；空键或不可用会话会被直接忽略。
func (t *DefaultSession) Remove(key string) {
	if key == "" {
		return
	}
	t.load()
	t._mu.Lock()
	defer t._mu.Unlock()
	if !t._isAvailable {
		return
	}
	if t._store.Remove(key) {
		t._modified = true
		t._generation++
	}
}

// Clear 清空全部会话条目；不可用或空会话会被直接忽略。
func (t *DefaultSession) Clear() {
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

// GetInt 读取 4 字节大端整数；键缺失、会话不可用或值长度不足时返回 0。
func (t *DefaultSession) GetInt(key string) int {
	value, ok := t.tryGetString(key)
	if !ok || len(value) < 4 {
		return 0
	}
	raw := uint32(value[0])<<24 | uint32(value[1])<<16 | uint32(value[2])<<8 | uint32(value[3])
	return int(int32(raw))
}

// SetInt 将 val 截断为 32 位后按 4 字节大端存储。
func (t *DefaultSession) SetInt(key string, val int) {
	var data [4]byte
	binary.BigEndian.PutUint32(data[:], uint32(val))
	t.Set(key, data[:])
}

// GetString 读取字符串值；键缺失或会话不可用时返回空字符串。
func (t *DefaultSession) GetString(key string) string {
	value, _ := t.tryGetString(key)
	return value
}

// SetString 存储字符串值，校验、容量和响应启动后的 panic 规则与 Set 相同。
func (t *DefaultSession) SetString(key, val string) {
	validateSessionKey(key)
	if len(val) > maxSessionValueSize {
		panic("the session value is too large")
	}
	t.load()
	t._mu.Lock()
	defer t._mu.Unlock()
	if !t._isAvailable {
		return
	}
	if !t._store.Contains(key) && t._store.Count() >= maxSessionEntries {
		panic("the number of session entries exceeds the supported limit")
	}
	if !t._t() {
		panic("the response has already started; session changes cannot be established")
	}
	t._store.SetString(key, val)
	t._modified = true
	t._generation++
}

// idBytesLocked 在持有锁时返回会话标识，不存在时惰性生成 16 字节随机标识。
func (t *DefaultSession) idBytesLocked() [idCount]byte {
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
		return executeSessionIOAction(action)
	}
	task := threading.RunTaskAny(func(...any) error {
		return executeSessionIOAction(action)
	}, nil)
	if !waitTaskWithin(task, timeout) {
		return fmt.Errorf("%w after %s", errSessionIOTimeout, timeout)
	}
	if err := threading.TaskErrorOf(task); err != nil {
		return err
	}
	if task.IsCanceled() {
		return errors.New("session I/O task was canceled")
	}
	return task.Result()
}

// executeSessionIOAction 执行缓存操作，并将实现抛出的 panic 转换为错误。
func executeSessionIOAction(action func() error) (result error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			result = fmt.Errorf("session I/O operation failed: %v", recovered)
		}
	}()
	return action()
}

// waitTaskWithin 最多等待 timeout，并报告任务是否已完成或已取消。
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

// EncodeSession 将值编码为版本 3 会话载荷。条目按键排序以保证确定性；nil 存储、
// 零时间或 Unix 纪元前时间、非法键值及超限载荷会返回错误。
func EncodeSession(id [idCount]byte, createdAt time.Time, store IStore) ([]byte, error) {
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
	total := sessionHeaderSize
	for _, key := range keys {
		if len(key) == 0 || len(key) > maxSessionKeySize {
			return nil, fmt.Errorf("session key length %d is invalid", len(key))
		}
		value, ok := store.TryGetString(key)
		if !ok {
			return nil, fmt.Errorf("session key %q disappeared during serialization", key)
		}
		if len(value) > maxSessionValueSize {
			return nil, fmt.Errorf("session value for key %q is too large", key)
		}
		required := 2 + len(key) + 4 + len(value)
		if required > maxSessionPayloadSize-total {
			return nil, fmt.Errorf("session payload exceeds limit %d", maxSessionPayloadSize)
		}
		total += required
	}

	result := make([]byte, sessionHeaderSize, total)
	result[0] = sessionFormatVersion
	result[1] = byte(count >> 16)
	result[2] = byte(count >> 8)
	result[3] = byte(count)
	copy(result[4:4+idCount], id[:])
	binary.BigEndian.PutUint64(result[4+idCount:sessionHeaderSize], uint64(createdAtMillis))
	for _, key := range keys {
		value, ok := store.TryGetString(key)
		if !ok {
			return nil, fmt.Errorf("session key %q disappeared during serialization", key)
		}
		keyLength := len(key)
		valueLength := len(value)
		result = append(result, byte(keyLength>>8), byte(keyLength))
		result = append(result, key...)
		result = append(result, byte(valueLength>>24), byte(valueLength>>16), byte(valueLength>>8), byte(valueLength))
		result = append(result, value...)
	}
	return result, nil
}

// DecodeSession 严格解码版本 3 载荷，拒绝未知版本、截断、重复键、超限与尾随字节。
func DecodeSession(data []byte) (decodedSession, error) {
	decoded := decodedSession{}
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
	capacity := count
	if maxEntries := (len(data) - sessionHeaderSize) / 7; capacity > maxEntries {
		capacity = maxEntries
	}
	decoded.Store = NewDefaultSessionStoreWithCapacity(capacity)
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
		if decoded.Store.Contains(keyString) {
			return decoded, fmt.Errorf("duplicate session key %q", keyString)
		}
		decoded.Store.SetString(keyString, string(data[offset:offset+valueLength]))
		offset += valueLength
	}
	if offset != len(data) {
		return decoded, fmt.Errorf("session payload has %d trailing bytes", len(data)-offset)
	}
	return decoded, nil
}

// getSessionData 调用 ICache.Get，并将实现抛出的 panic 转换为错误。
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

// setSessionData 调用 ICache.Set，并将实现抛出的 panic 转换为错误。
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

// refreshSessionData 调用 ICache.Refresh，并将实现抛出的 panic 转换为错误。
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

// removeSessionData 调用 ICache.Remove，并将实现抛出的 panic 转换为错误。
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
