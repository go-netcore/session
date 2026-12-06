// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by Apache-style license that can
// be found in the LICENSE file.

package session

import (
	"bytes"
	"encoding/binary"
	"time"
)

import (
	"github.com/go-netcore/abs/http/session"
	"github.com/go-netcore/core"
	"github.com/go-netcore/core/caching"
	"github.com/go-netcore/core/collection/generic"
	"github.com/go-netcore/core/guid"
	"github.com/go-netcore/core/logging"
	"github.com/go-netcore/core/threading"
	"github.com/go-netcore/session/internal"
)

const id_count = 16

type ISession = session.ISession

type defaultSession struct {
	_c caching.ICache
	_k string
	_d				time.Duration
	_i				time.Duration
	_t				func() bool
	_n				bool
	_r				int8
	_isAvailable	bool
	_id				string
	_loaded			bool
	_modified		bool
	_idBytes		[]byte
	_store  internal.IStore
	_logger logging.ILogger
}
func (t *defaultSession) Ctor() {}
func (t *defaultSession) Ctor_(c caching.ICache, key string, idle time.Duration, io time.Duration, tryEstablish func() bool, isNew bool) {
	t._c = c
	t._k = key
	t._d = idle
	t._i = io
	t._t = tryEstablish
	t._n = isNew
	t._r = 2
	t._store = internal.DefaultSessionStore{}
	logger := &logging.Logger{}
	logger.Ctor()
	t._logger = logger
}
func (t *defaultSession) IsAvailable() bool {
	t.load()
	return t._isAvailable
}
func (t *defaultSession) Id() string {
	t.load()
	if t._id == "" {
		buf := new(bytes.Buffer)
		buf.Write(t.idBytes())
		arr := [16]byte{}
		buf.Read(arr[:])
		t._id = guid.NewGuidWithArray(arr).ToString()
	}
	return t._id
}

func (t *defaultSession) idBytes() []byte {
	t.load()
	if t._idBytes == nil {
		nb := guid.NewGuid().Bytes()
		t._idBytes = nb[:]
	}
	return t._idBytes
}
func (t *defaultSession) Keys() []string {
	t.load()
	arr := t._store.Keys()
	r := make([]string, len(arr))
	for i, v := range arr {
		r[i] = v.KeyString()
	}
	return r
}
func (t *defaultSession) load() {
	if !t._loaded {
		defer func() {
			if err := recover(); err != nil {
				t._isAvailable = false
				t._id = ""
				t._store = core.New[*internal.DefaultSessionStore]()
			}
			t._loaded = true
		}()
		src := t._c.Get(t._k)
		if src != nil {
			buf := new(bytes.Buffer)
			buf.Write(src)

			if vision, err := buf.ReadByte(); err != nil  {
				panic("")
			} else {
				if int8(vision) != t._r {
					t._modified = true
					return
				}
			}
			bytes := make([]byte, 3)
			buf.Read(bytes)
			count := int(bytes[0]) << 16 | int(bytes[1]) << 8 | int(bytes[2])
			bytes = make([]byte, id_count)
			if _, err := buf.Read(bytes); err != nil {
				panic("")
			}
			t._idBytes = bytes
			for i := 0; i < count; i++ {
				kh, _ := buf.ReadByte()
				kl, _ := buf.ReadByte()
				bytes = make([]byte, (int(kh) << 8) | int(kl))
				buf.Read(bytes)
				key := core.New[*internal.EncodeKey](bytes)
				bytes = make([]byte, 4)
				v0, _ := buf.ReadByte()
				v1, _ := buf.ReadByte()
				v2, _ := buf.ReadByte()
				v3, _ := buf.ReadByte()
				bytes = make([]byte, (int(v0) << 24) | int(v1) << 16 | int(v2) << 8 | int(v3))
				buf.Read(bytes)
				t._store.SetValue(key, bytes)
			}
		} else if !t._n {
			//log
		}
		t._isAvailable = true
	}
}
func (t *defaultSession) LoadAsync(cancellationToken *threading.CancellationToken) threading.Task {
	if t._loaded { return threading.CompletedTask() }
	timeout := threading.CreateLinkedTokenSource(cancellationToken)
	timeout.CancelAfter(int(t._i.Milliseconds()))
	return t._c.GetAsync(t._k, timeout.Token()).ContinueWithA2(func(result []byte, states ...any) {
		state := states[0].(*defaultSession)
		buf := new(bytes.Buffer)
		buf.Write(result)

		if vision, err := buf.ReadByte(); err != nil  {
			panic("")
		} else {
			if int8(vision) != t._r {
				state._modified = true
			}
		}
		bytes := make([]byte, 3)
		buf.Read(bytes)
		count := int(bytes[2]) << 16 | int(bytes[1]) << 8 | int(bytes[0])
		bytes = make([]byte, id_count)
		if _, err := buf.Read(bytes); err != nil {
			panic("")
		}
		t._idBytes = bytes
		for i := 0; i < count; i++ {
			kh, _ := buf.ReadByte()
			kl, _ := buf.ReadByte()
			bytes = make([]byte, (int(kh) << 8) | int(kl))
			buf.Read(bytes)
			key := core.New[*internal.EncodeKey](bytes)
			bytes = make([]byte, 4)
			v0, _ := buf.ReadByte()
			v1, _ := buf.ReadByte()
			v2, _ := buf.ReadByte()
			v3, _ := buf.ReadByte()
			bytes = make([]byte, (int(v0) << 24) | int(v1) << 16 | int(v2) << 8 | int(v3))
			buf.Read(bytes)
			t._store.SetValue(key, bytes)
		}
		state._loaded = true
		state._isAvailable = true
	}, t)
}
func (t *defaultSession) CommitAsync(cancellationToken *threading.CancellationToken) threading.Task {
	if cancellationToken == nil {
		cancellationToken = core.New[*threading.CancellationTokenSource]().Token()
	}
	timeout := threading.CreateLinkedTokenSource(cancellationToken)
	timeout.CancelAfter(int(t._i.Milliseconds()))
	if t._modified {
		timeout.Token().Register(func(a []any) {
			panic("committing the session canceled")
		}, nil)
		buf := new(bytes.Buffer)
		binary.Write(buf, binary.BigEndian, t._r)
		count := t._store.Count()
		if count < 0 || count > 0xffffff {
			panic("")
		}
		binary.Write(buf, binary.BigEndian, int8(count >> 16))
		binary.Write(buf, binary.BigEndian, int8(0xff & (count >> 8)))
		binary.Write(buf, binary.BigEndian, int8(0xff & (count)))
		binary.Write(buf, binary.BigEndian, t.idBytes())
		t._store.ForEach(func(v generic.KeyValuePair[*internal.EncodeKey, []byte]) {
			kb := v.Key().KeyBytes()
			kl := len(kb)
			binary.Write(buf, binary.BigEndian, int8(kl >> 8))
			binary.Write(buf, binary.BigEndian, int8(0xff & kl))
			binary.Write(buf, binary.BigEndian, kb)
			vb := v.Value()
			vl := len(vb)
			binary.Write(buf, binary.BigEndian, int8(vl >> 24))
			binary.Write(buf, binary.BigEndian, int8(0xff & (vl >> 16)))
			binary.Write(buf, binary.BigEndian, int8(0xff & (vl >> 8)))
			binary.Write(buf, binary.BigEndian, int8(0xff & vl))
			binary.Write(buf, binary.BigEndian, vb)
		})
		return t._c.SetAsync(t._k, buf.Bytes(), caching.Options{}, timeout.Token()).ContinueWith(func(states ...any) {
			state := states[0].(*defaultSession)
			state._modified = false
			state._logger.LogCore(core.TypeOf[ISession](), logging.INFORMATION, "session stored - key: %s Id: %s count: %d", t._k, t.Id(), t._store.Count())
		}, t).Catch(func(err error) {
			panic("session cache err:" + err.Error())
		})
	} else {
		return t._c.RefreshAsync(t._k, timeout.Token()).Catch(func(err error) {
			panic("session refresh error: " + err.Error())
		})
	}
}
func (t *defaultSession) TryGetValue(key string) ([]byte, bool) {
	t.load()
	return t._store.TryGetValue(core.New[*internal.EncodeKey](key))
}
func (t *defaultSession) Set(key string, val []byte) {
	if val == nil || len(val) == 0 {
		panic("session value cannot be nil or empty")
	}
	if t._isAvailable {
		ek := &internal.EncodeKey{}
		ek .Ctor(key)
		if len(ek.KeyBytes()) > (1 << 16) {
			panic("the session key length must be less than 65535")
		}
		if !t._t() {
			panic("invalid session establishment")
		}
		t._modified = true
		n := make([]byte, len(val))
		copy(n, val)
		t._store.SetValue(ek, n)
	}
}
func (t *defaultSession) Remove(key string) {
	t.load()
	t._modified = t._modified || t._store.Remove(core.New[*internal.EncodeKey](key))
}
func (t *defaultSession) Clear() {
	t.load()
	t._modified = t._modified || t._store.Count() > 0
	t._store.Clear()
}
func (t *defaultSession) GetInt(key string) int {
	t.load()
	data, ok := t.TryGetValue(key)
	if !ok || data == nil || len(data) < 4 {
		return 0
	}
	return int(data[0]) << 24 | int(data[1]) << 16 | int(data[2]) << 8 | int(data[3])
}

func (t *defaultSession) SetInt(key string, val int) {
	t.load()
	t.Set(key, []byte{
		byte(val >> 24),
		byte(0xff & (val >> 16)),
		byte(0xff & (val >> 8)),
		byte(0xff & val),
	})
}

func (t *defaultSession) GetString(key string) string {
	t.load()
	data, ok := t.TryGetValue(key)
	if !ok || data == nil {
		return ""
	}
	return string(data)
}

func (t *defaultSession) SetString(key, val string) {
	t.load()
	t.Set(key, []byte(val))
}







