// Package plugin runs Midwatch's plugins: TypeScript that reports events and
// performs actions, and nothing else. A plugin reaches only the hosts its
// manifest names, and never holds the credentials its requests carry.
package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/MoeForge/moejs"
	"github.com/MoeForge/moejs/eventloop"
	"github.com/MoeForge/moejs/webapi"
)

const (
	callTimeout = 60 * time.Second
	memoryLimit = 64 << 20
)

// Manifest is a plugin's plugin.json.
type Manifest struct {
	Name        string            `json:"name"`
	Version     string            `json:"version"`
	Description string            `json:"description"`
	Hosts       []string          `json:"hosts"`   // hosts it may reach
	Auth        map[string]string `json:"auth"`    // host → credential the core adds
	Actions     []string          `json:"actions"` // what it can be asked to do
}

// Credentials returns the value of the Authorization header for a credential
// a manifest names.
type Credentials func(ctx context.Context, name string) (string, error)

// Plugin is a loaded plugin. Every call runs in a new sandbox, so calls share
// nothing but what the engine keeps for them.
type Plugin struct {
	Manifest
	mod   *moejs.Module
	creds Credentials
	http  http.RoundTripper
}

// Load reads plugin.json and main.ts from dir.
func Load(dir fs.FS, creds Credentials) (*Plugin, error) {
	b, err := fs.ReadFile(dir, "plugin.json")
	if err != nil {
		return nil, err
	}
	p := &Plugin{creds: creds, http: http.DefaultTransport}
	if err := json.Unmarshal(b, &p.Manifest); err != nil {
		return nil, fmt.Errorf("plugin.json: %w", err)
	}
	if p.Name == "" {
		return nil, errors.New("plugin.json: no name")
	}
	for host := range p.Auth {
		if !slices.Contains(p.Hosts, host) {
			return nil, fmt.Errorf("%s: auth for %s, which is not in hosts", p.Name, host)
		}
	}
	src, err := fs.ReadFile(dir, "main.ts")
	if err != nil {
		return nil, err
	}
	if p.mod, err = moejs.CompileTS(p.Name+"/main.ts", string(src)); err != nil {
		return nil, fmt.Errorf("%s: %w", p.Name, err)
	}
	return p, nil
}

// Event is something a source saw.
type Event struct {
	Key         string `json:"key"`         // names the thing, the same each time
	Fingerprint string `json:"fingerprint"` // changes when there is something new about it
	Kind        string `json:"kind"`
	Title       string `json:"title"`
	URL         string `json:"url"`
	Author      string `json:"author"`
	Body        string `json:"body"`
}

// Polled is what a look at a source found.
type Polled struct {
	Events []Event `json:"events"`
	Cursor string  `json:"cursor"` // where the next look starts
}

// Poll asks the plugin what is new in repo since cursor.
func (p *Plugin) Poll(ctx context.Context, repo, trunk, cursor string) (Polled, error) {
	var out Polled
	err := p.call(ctx, "poll", map[string]any{"repo": repo, "trunk": trunk, "cursor": cursor}, &out)
	return out, err
}

// Do asks the plugin to perform one of its actions.
func (p *Plugin) Do(ctx context.Context, action string, args, into any) error {
	if !slices.Contains(p.Actions, action) {
		return fmt.Errorf("%s has no action %q", p.Name, action)
	}
	return p.call(ctx, "action", map[string]any{"name": action, "args": args}, into)
}

func (p *Plugin) call(ctx context.Context, hook string, arg, into any) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	in, err := json.Marshal(arg)
	if err != nil {
		return err
	}
	rt := moejs.NewRuntime(moejs.Options{MemoryLimit: memoryLimit, DisableDynamicCode: true})
	loop, err := eventloop.New(rt, eventloop.Options{})
	if err != nil {
		return err
	}
	api, err := webapi.Install(loop, webapi.Options{
		Client:  &http.Client{Transport: &transport{p}, Timeout: callTimeout},
		Allow:   webapi.AllowHosts(p.Hosts...),
		Context: ctx,
	})
	if err != nil {
		return err
	}
	defer api.Close()
	defer context.AfterFunc(ctx, func() { loop.Interrupt(context.Cause(ctx)) })()

	var result moejs.Value
	if err := loop.Run(func(rt *moejs.Runtime) error {
		if err := rt.Load(p.mod); err != nil {
			return err
		}
		h, err := p.mod.Hook(hook)
		if err != nil {
			return err
		}
		v, err := rt.ParseJSON(in)
		if err != nil {
			return err
		}
		result, err = rt.Call(h, v)
		return err
	}); err != nil {
		return fmt.Errorf("%s: %s: %w", p.Name, hook, err)
	}
	return p.settle(rt, hook, result, into)
}

// transport adds the credential of a request's host, after the sandbox let the
// request go, so no script sees it.
type transport struct{ p *Plugin }

func (t *transport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Del("Authorization")
	r.Header.Set("User-Agent", "Midwatch")
	if name := t.p.Auth[r.URL.Hostname()]; name != "" {
		if r.URL.Scheme != "https" && !loopback(r.URL) {
			return nil, errors.New("credentials go over https only")
		}
		v, err := t.p.creds(r.Context(), name)
		if err != nil {
			return nil, fmt.Errorf("%s credential: %w", name, err)
		}
		r.Header.Set("Authorization", v)
	}
	return t.p.http.RoundTrip(r)
}

func loopback(u *url.URL) bool {
	return u.Hostname() == "localhost" || strings.HasPrefix(u.Hostname(), "127.")
}

// settle waits for nothing: the loop has run dry, so what a hook returned is
// a value or a promise that is settled, or one that never will be.
func (p *Plugin) settle(rt *moejs.Runtime, hook string, v moejs.Value, into any) error {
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
			return fmt.Errorf("%s: %v", p.Name, text)
		default:
			return fmt.Errorf("%s: %s never finished", p.Name, hook)
		}
	}
	if into == nil {
		return nil
	}
	if err := rt.Unmarshal(v, into); err != nil {
		return fmt.Errorf("%s: %s returned something else than asked: %w", p.Name, hook, err)
	}
	return nil
}
