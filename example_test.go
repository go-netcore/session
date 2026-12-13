package session

import (
	"fmt"
	"time"

	abshttp "github.com/go-netcore/abs/http"
	"github.com/go-netcore/core"
	"github.com/go-netcore/core/caching"
	"github.com/go-netcore/ginject"
	optionspkg "github.com/go-netcore/options"
)

func ExampleAddSession() {
	services := core.New[*ginject.ServiceCollection]()
	ginject.AddSingletonByFactory[caching.ICache](func(core.IServiceProvider) caching.ICache {
		return core.New[*caching.MemoryCache](10_000)
	}, services)

	AddSession(func(options *Options) {
		options.Cookies().Get().Name().Set("app-session")
		options.IOTimeout().Set(time.Second)
		options.IdleTimeout().Set(20 * time.Minute)
		options.AbsoluteTimeout().Set(8 * time.Hour)
	}, services)

	provider := services.BuildServiceProvider(nil)
	configured := ginject.GetRequiredService[optionspkg.IOptions[*Options]](provider).Value()
	fmt.Printf("%s %s %s %s\n",
		configured.Cookies().Get().Name().Get(),
		configured.IOTimeout().Get(),
		configured.IdleTimeout().Get(),
		configured.AbsoluteTimeout().Get())
	// Output: app-session 1s 20m0s 8h0m0s
}

type exampleApplicationBuilder struct {
	abshttp.IApplicationBuilder
	registered int
}

func (t *exampleApplicationBuilder) UseMiddleware(abshttp.IMiddleware, ...any) {
	t.registered++
}

func ExampleUseSession() {
	app := &exampleApplicationBuilder{}
	UseSession(app)
	fmt.Println(app.registered)
	// Output: 1
}
