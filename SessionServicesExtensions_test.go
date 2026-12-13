package session

import (
	"testing"
	"time"

	absession "github.com/go-netcore/abs/http/session"
	"github.com/go-netcore/core"
	"github.com/go-netcore/core/caching"
	"github.com/go-netcore/core/guid"
	"github.com/go-netcore/ginject"
	"github.com/go-netcore/options"
)

func TestAddSessionValidatesArguments(t *testing.T) {
	assertPanics(t, func() { AddSession(nil, &ginject.ServiceCollection{}) })
	assertPanics(t, func() { AddSession(func(*Options) {}, nil) })
	assertPanics(t, func() { UseSession(nil) })
}

func TestAddSessionRegistersFactoryAndOptions(t *testing.T) {
	services := core.New[*ginject.ServiceCollection]()
	ginject.AddSingletonByFactory[caching.ICache](func(core.IServiceProvider) caching.ICache {
		return core.New[*caching.MemoryCache](16)
	}, services)
	AddSession(func(options *Options) {
		options.Cookies().Get().Name().Set("configured-session")
		options.Cookies().Get().Secure().Set(false)
		options.IdleTimeout().Set(5 * time.Minute)
	}, services)
	provider := services.BuildServiceProvider(nil)

	factory := ginject.GetRequiredService[absession.ISessionFactory](provider)
	created := factory.Create(guid.NewGuid().ToMicrosoftString(), time.Minute, time.Second, func() bool { return true }, true)
	if created == nil {
		t.Fatal("registered session factory returned nil")
	}
	configuredOptions := ginject.GetRequiredService[options.IOptions[*Options]](provider)
	configured := configuredOptions.Value()
	if configured.IdleTimeout().Get() != 5*time.Minute {
		t.Fatalf("configured idle timeout = %v", configured.IdleTimeout().Get())
	}
	middleware := core.New[*middleware](&recordingLogger{}, factory, configuredOptions)
	if name := middleware._options.Cookies().Get().Name().Get(); name != "configured-session" {
		t.Fatalf("middleware cookie name = %q, want configured-session", name)
	}
	if middleware._options.Cookies().Get().Secure().Get() {
		t.Fatal("middleware ignored the configured insecure cookie policy")
	}
}
