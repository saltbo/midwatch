// Package script calls TypeScript in a sandbox that has the standard library,
// timers, and what its host hands it.
package script

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/MoeForge/moejs"
	"github.com/MoeForge/moejs/eventloop"
	"github.com/MoeForge/moejs/webapi"
)

const memoryLimit = 128 << 20

// Host is what a script can reach.
type Host struct {
	Client *http.Client // for fetch; nil for no network
	Hosts  []string     // the hosts fetch reaches; empty for all
	// Funcs are functions of the global object "host". Each takes a JSON text
	// and returns one, which passes any value and shares none.
	Funcs map[string]func(in json.RawMessage) (any, error)
}

// Call loads m in a runtime of its own and calls its export named fn with
// arg, both as JSON.
func Call(ctx context.Context, m *moejs.Module, fn string, arg any, h Host, into any) error {
	in, err := json.Marshal(arg)
	if err != nil {
		return err
	}
	rt := moejs.NewRuntime(moejs.Options{MemoryLimit: memoryLimit, DisableDynamicCode: true})
	loop, err := eventloop.New(rt, eventloop.Options{})
	if err != nil {
		return err
	}
	opts := webapi.Options{Client: h.Client, Context: ctx}
	if len(h.Hosts) > 0 {
		opts.Allow = webapi.AllowHosts(h.Hosts...)
	}
	api, err := webapi.Install(loop, opts)
	if err != nil {
		return err
	}
	defer api.Close()
	funcs := map[string]any{}
	for name, f := range h.Funcs {
		funcs[name] = moejs.NativeFunc(func(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			text, err := rt.ToGo(moejs.Arg(args, 0))
			if err != nil {
				return moejs.Undefined(), err
			}
			in, ok := text.(string)
			if !ok {
				return moejs.Undefined(), fmt.Errorf("host.%s takes JSON", name)
			}
			out, err := f(json.RawMessage(in))
			if err != nil {
				return moejs.Undefined(), err
			}
			b, err := json.Marshal(out)
			return moejs.String(string(b)), err
		})
	}
	if err := rt.SetGlobal("host", funcs); err != nil {
		return err
	}
	defer context.AfterFunc(ctx, func() { loop.Interrupt(context.Cause(ctx)) })()

	var res moejs.Value
	if err := loop.Run(func(rt *moejs.Runtime) error {
		if err := rt.Load(m); err != nil {
			return err
		}
		h, err := m.Hook(fn)
		if err != nil {
			return err
		}
		v, err := rt.ParseJSON(in)
		if err != nil {
			return err
		}
		res, err = rt.Call(h, v)
		return err
	}); err != nil {
		return plain(err)
	}
	return settle(rt, fn, res, into)
}

// settle waits for nothing: the loop has run dry, so what a function returned
// is a value, a promise that is settled, or one that never will be.
func settle(rt *moejs.Runtime, fn string, v moejs.Value, into any) error {
	if state, res, ok := moejs.PromiseResult(v); ok {
		switch state {
		case moejs.PromiseFulfilled:
			v = res
		case moejs.PromiseRejected:
			msg, err := rt.Get(res, "message")
			if err != nil || msg.IsUndefined() {
				msg = res
			}
			text, _ := rt.ToGo(msg)
			return fmt.Errorf("%v", text)
		default:
			return fmt.Errorf("%s never finished", fn)
		}
	}
	if into == nil {
		return nil
	}
	if err := rt.Unmarshal(v, into); err != nil {
		return fmt.Errorf("%s returned something else than asked: %w", fn, err)
	}
	return nil
}

func plain(err error) error {
	var x *moejs.Exception
	if errors.As(err, &x) && x.Message() != "" {
		return errors.New(x.Message())
	}
	return err
}
