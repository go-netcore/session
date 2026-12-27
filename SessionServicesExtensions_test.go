package session

import (
	"sync"
	"testing"
	"time"

	"github.com/go-netcore/core"
	"github.com/go-netcore/core/caching"
	"github.com/go-netcore/core/guid"
	"github.com/go-netcore/core/logging"
	"github.com/go-netcore/ginject"
	typelogging "github.com/go-netcore/logging"
	"github.com/go-netcore/options"
	"github.com/go-netcore/session/internal"
)

func assertPanics(t *testing.T, action func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic")
		}
	}()
	action()
}

func newSessionLogger() (*typelogging.Logger[internal.SessionMiddleware], *recordingWriter) {
	writer := &recordingWriter{}
	options := core.New[*logging.Options]()
	options.SetColor(false)
	options.SetLevel(logging.DEBUG)
	options.SetWriter(writer)
	logger := core.New[*typelogging.Logger[internal.SessionMiddleware]]()
	logger.CtorOptions(*options)
	return logger, writer
}

func newTestSessionLogger(t *testing.T) (*typelogging.Logger[internal.SessionMiddleware], *recordingWriter) {
	t.Helper()
	logger, writer := newSessionLogger()
	t.Cleanup(func() { _ = logger.CloseWithTimeout(time.Second) })
	return logger, writer
}

func TestAddSessionValidatesArguments(t *testing.T) {
	assertPanics(t, func() { AddSession(nil, &ginject.ServiceCollection{}) })
	assertPanics(t, func() { AddSession(func(*Options) {}, nil) })
	assertPanics(t, func() { UseSession(nil) })
}

func TestRotateIsLinkedToInternalImplementation(t *testing.T) {
	defer func() {
		if recovered := recover(); recovered != "http context cannot be nil" {
			t.Fatalf("Rotate panic = %v, want internal implementation panic", recovered)
		}
	}()
	_ = Rotate(nil)
}

func TestAddSessionRegistersFactoryAndOptions(t *testing.T) {
	services := core.New[*ginject.ServiceCollection]()
	cache := core.New[*caching.MemoryCache](16)
	ginject.AddSingletonByFactory[caching.ICache](func(core.IServiceProvider) caching.ICache {
		return cache
	}, services)
	AddSession(func(options *Options) {
		options.Cookies().Get().Name().Set("configured-session")
		options.Cookies().Get().Secure().Set(false)
		options.IdleTimeout().Set(5 * time.Minute)
	}, services)
	provider := services.BuildServiceProvider()

	factory := ginject.GetRequiredService[*internal.SessionFactory](provider)
	created := factory.Create(guid.NewGuid().ToMicrosoftString(), time.Minute, time.Second, func() bool { return true }, true)
	if created == nil {
		t.Fatal("registered session factory returned nil")
	}
	configuredOptions := ginject.GetRequiredService[options.IOptions[*Options]](provider)
	configured := configuredOptions.Value()
	if configured.IdleTimeout().Get() != 5*time.Minute {
		t.Fatalf("configured idle timeout = %v", configured.IdleTimeout().Get())
	}
	logger, _ := newTestSessionLogger(t)
	_ = core.New[*internal.SessionMiddleware](logger, factory, configuredOptions)
	options := configuredOptions.Value()
	if name := options.Cookies().Get().Name().Get(); name != "configured-session" {
		t.Fatalf("SessionMiddleware cookie name = %q, want configured-session", name)
	}
	if options.Cookies().Get().Secure().Get() {
		t.Fatal("SessionMiddleware ignored the configured insecure cookie policy")
	}
}

type recordingWriter struct {
	_mu      sync.Mutex
	_entries []string
}

func (t *recordingWriter) Write(p []byte) (int, error) {
	t._mu.Lock()
	defer t._mu.Unlock()
	t._entries = append(t._entries, string(p))
	return len(p), nil
}

func (t *recordingWriter) snapshot() []string {
	t._mu.Lock()
	defer t._mu.Unlock()
	return append([]string(nil), t._entries...)
}
