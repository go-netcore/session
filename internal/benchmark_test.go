package internal

import (
	"encoding/base64"
	"testing"
	"time"

	abshttp "github.com/go-netcore/abs/http"
	"github.com/go-netcore/abs/http/features"
	"github.com/go-netcore/abs/http/header"
	absession "github.com/go-netcore/abs/http/session"
	"github.com/go-netcore/core"
	"github.com/go-netcore/core/caching"
	"github.com/go-netcore/core/threading"
	nethttp "github.com/go-netcore/http"
)

var (
	benchmarkSessionSink      absession.ISession
	benchmarkSessionValueSink string
	benchmarkSessionBytesSink []byte
	benchmarkSessionOKSink    bool
	benchmarkSessionErrSink   error
	benchmarkSessionIntSink   int
	benchmarkSessionDecoded   decodedSession
)

func newBenchmarkSession(cache caching.ICache, key string) *DefaultSession {
	value := core.New[*DefaultSession]()
	value.Ctor_(cache, key, time.Minute, time.Second, 0, func() bool { return true }, true)
	return value
}

func BenchmarkSessionFactoryCreate(b *testing.B) {
	cache := core.New[*caching.MemoryCache](1024)
	factory := core.New[*SessionFactory](cache)
	establish := func() bool { return true }
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchmarkSessionSink = factory.Create("benchmark-key", time.Minute, time.Second, establish, true)
		if benchmarkSessionSink == nil {
			b.Fatal("session factory returned nil")
		}
	}
}

func BenchmarkSessionSetGet(b *testing.B) {
	cache := core.New[*caching.MemoryCache](1024)
	value := newBenchmarkSession(cache, "benchmark-key")
	if !value.IsAvailable() {
		b.Fatal("benchmark session is not available")
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		value.SetString("key", "value")
		benchmarkSessionValueSink = value.GetString("key")
		if benchmarkSessionValueSink != "value" {
			b.Fatal("session value was not stored")
		}
	}
}

func BenchmarkSessionGetString(b *testing.B) {
	cache := core.New[*caching.MemoryCache](1024)
	value := newBenchmarkSession(cache, "benchmark-key")
	if !value.IsAvailable() {
		b.Fatal("benchmark session is not available")
	}
	value.SetString("key", "value")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchmarkSessionValueSink = value.GetString("key")
	}
	if benchmarkSessionValueSink != "value" {
		b.Fatalf("session value = %q, want value", benchmarkSessionValueSink)
	}
}

func BenchmarkSessionTryGetValue(b *testing.B) {
	cache := core.New[*caching.MemoryCache](1024)
	value := newBenchmarkSession(cache, "benchmark-key")
	if !value.IsAvailable() {
		b.Fatal("benchmark session is not available")
	}
	value.SetString("key", "value")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchmarkSessionBytesSink, benchmarkSessionOKSink = value.TryGetValue("key")
	}
	if !benchmarkSessionOKSink || string(benchmarkSessionBytesSink) != "value" {
		b.Fatalf("session value = %q, %v; want value", benchmarkSessionBytesSink, benchmarkSessionOKSink)
	}
}

func BenchmarkSessionCommitAsync(b *testing.B) {
	cache := core.New[*caching.MemoryCache](1024)
	value := newBenchmarkSession(cache, "benchmark-key")
	if !value.IsAvailable() {
		b.Fatal("benchmark session is not available")
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		value.SetString("key", "value")
		task := value.CommitAsync(nil)
		task.Wait()
		if err := threading.TaskErrorOf(task); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSessionEncode(b *testing.B) {
	store := NewDefaultSessionStore()
	store.SetString("name", "value")
	id := [idCount]byte{1}
	createdAt := time.Unix(1_700_000_000, 0).UTC()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		payload, err := EncodeSession(id, createdAt, store)
		if err != nil {
			b.Fatal(err)
		}
		benchmarkSessionBytesSink = payload
		if len(benchmarkSessionBytesSink) == 0 {
			b.Fatal("encoded session is empty")
		}
	}
}

func BenchmarkSessionDecode(b *testing.B) {
	store := NewDefaultSessionStoreWithCapacity(3)
	store.SetString("user", "alice")
	store.SetString("role", "admin")
	store.SetString("token", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	payload, err := EncodeSession([idCount]byte{1}, time.Unix(1_700_000_000, 0).UTC(), store)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchmarkSessionDecoded, benchmarkSessionErrSink = DecodeSession(payload)
	}
	if benchmarkSessionErrSink != nil {
		b.Fatal(benchmarkSessionErrSink)
	}
	if count := benchmarkSessionDecoded.Store.Count(); count != 3 {
		b.Fatalf("decoded entry count = %d, want 3", count)
	}
	benchmarkSessionIntSink = benchmarkSessionDecoded.Store.Count()
}

func BenchmarkRequestCookie(b *testing.B) {
	key, err := NewSessionKey()
	if err != nil {
		b.Fatal(err)
	}
	headers := header.NewDefaultHeader()
	headers.Add(header.Cookie, "theme=dark; "+absession.CookieName+"="+key+"; lang=zh")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchmarkSessionValueSink, benchmarkSessionOKSink, benchmarkSessionErrSink = requestCookie(headers, absession.CookieName)
	}
	if benchmarkSessionErrSink != nil || !benchmarkSessionOKSink || benchmarkSessionValueSink != key {
		b.Fatalf("request cookie result = %q, %v, %v; want %q", benchmarkSessionValueSink, benchmarkSessionOKSink, benchmarkSessionErrSink, key)
	}
}

func BenchmarkRequestCookieLegacy(b *testing.B) {
	key, err := NewSessionKey()
	if err != nil {
		b.Fatal(err)
	}
	headers := header.NewDefaultHeader()
	headers.Add(header.Cookie, "theme=dark; "+absession.CookieName+"="+key+"; lang=zh")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchmarkSessionValueSink, benchmarkSessionOKSink, benchmarkSessionErrSink = requestCookieReference(headers, absession.CookieName)
	}
	if benchmarkSessionErrSink != nil || !benchmarkSessionOKSink || benchmarkSessionValueSink != key {
		b.Fatalf("legacy request cookie result = %q, %v, %v; want %q", benchmarkSessionValueSink, benchmarkSessionOKSink, benchmarkSessionErrSink, key)
	}
}

func BenchmarkDecodeSessionCookie(b *testing.B) {
	key, err := NewSessionKey()
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchmarkSessionValueSink, benchmarkSessionErrSink = decodeSessionCookie(key)
	}
	if benchmarkSessionErrSink != nil || benchmarkSessionValueSink != key {
		b.Fatalf("decoded session cookie = %q, %v; want %q", benchmarkSessionValueSink, benchmarkSessionErrSink, key)
	}
}

func BenchmarkDecodeSessionCookieLegacy(b *testing.B) {
	key, err := NewSessionKey()
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchmarkSessionValueSink, benchmarkSessionErrSink = decodeSessionCookieReference(key)
	}
	if benchmarkSessionErrSink != nil || benchmarkSessionValueSink != key {
		b.Fatalf("legacy decoded session cookie = %q, %v; want %q", benchmarkSessionValueSink, benchmarkSessionErrSink, key)
	}
}

func BenchmarkDecodeSessionCookieRawURLEncoding(b *testing.B) {
	key, err := NewSessionKey()
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchmarkSessionBytesSink, benchmarkSessionErrSink = base64.RawURLEncoding.DecodeString(key)
	}
	if benchmarkSessionErrSink != nil || len(benchmarkSessionBytesSink) != sessionKeyBytes {
		b.Fatalf("decoded session key length = %d, %v; want %d", len(benchmarkSessionBytesSink), benchmarkSessionErrSink, sessionKeyBytes)
	}
}

func BenchmarkNewSessionKey(b *testing.B) {
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchmarkSessionValueSink, benchmarkSessionErrSink = NewSessionKey()
	}
	if benchmarkSessionErrSink != nil || len(benchmarkSessionValueSink) != sessionKeyLength {
		b.Fatalf("generated session key = %q, %v", benchmarkSessionValueSink, benchmarkSessionErrSink)
	}
}

func BenchmarkSessionMiddlewareInvokeSyncCompleted(b *testing.B) {
	cache := core.New[*caching.MemoryCache](1024)
	factory := core.New[*SessionFactory](cache)
	options := core.New[*Options]()
	logger, _ := newSessionLogger()
	defer logger.Close()
	middleware := core.New[*SessionMiddleware](logger, factory, staticSessionOptions{value: options})
	next := func(abshttp.IHttpContext) threading.Task { return threading.CompletedTask() }

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		context := newBenchmarkMiddlewareContext()
		task := middleware.InvokeAsync(context, next)
		task.Wait()
		if state := threading.TaskStateOf(task); state != threading.TaskSucceeded {
			b.Fatalf("middleware task state = %s, want succeeded", state)
		}
	}
}

func newBenchmarkMiddlewareContext() *nethttp.DefaultHttpContext {
	collection := core.New[*features.FeatureCollection]()
	request := newTestRequestFeature()
	response := &testResponseFeature{status: 200, headers: header.NewDefaultHeader(), request: request}
	body := &testResponseBodyFeature{}
	collection.Set(core.TypeOf[features.IHttpRequestFeature](), request)
	collection.Set(core.TypeOf[features.IHttpResponseFeature](), response)
	collection.Set(core.TypeOf[features.IHttpResponseBodyFeature](), body)
	return core.New[*nethttp.DefaultHttpContext](collection)
}
