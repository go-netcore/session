package session

import (
	"testing"
	"time"

	"github.com/go-netcore/core"
	"github.com/go-netcore/core/caching"
	sessioninternal "github.com/go-netcore/session/internal"
)

var (
	benchmarkSessionSink      ISession
	benchmarkSessionValueSink string
	benchmarkSessionBytesSink []byte
)

func newBenchmarkSession(cache caching.ICache, key string) *defaultSession {
	value := core.New[*defaultSession]()
	value.Ctor_(cache, key, time.Minute, 0, 0, func() bool { return true }, true)
	return value
}

func BenchmarkSessionFactoryCreate(b *testing.B) {
	cache := core.New[*caching.MemoryCache](1024)
	factory := core.New[*sessionFactory](cache)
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

func BenchmarkSessionCommitNow(b *testing.B) {
	cache := core.New[*caching.MemoryCache](1024)
	value := newBenchmarkSession(cache, "benchmark-key")
	if !value.IsAvailable() {
		b.Fatal("benchmark session is not available")
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		value.SetString("key", "value")
		if err := value.CommitNow(nil); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSessionEncode(b *testing.B) {
	store := sessioninternal.NewDefaultSessionStore()
	store.SetValue(core.New[*sessioninternal.EncodeKey]("name"), []byte("value"))
	id := [idCount]byte{1}
	createdAt := time.Unix(1_700_000_000, 0).UTC()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		payload, err := encodeSession(id, createdAt, store)
		if err != nil {
			b.Fatal(err)
		}
		benchmarkSessionBytesSink = payload
		if len(benchmarkSessionBytesSink) == 0 {
			b.Fatal("encoded session is empty")
		}
	}
}
