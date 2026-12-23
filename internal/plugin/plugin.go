// Package plugin runs Midwatch's plugins. A plugin connects something outside:
// it declares what it keeps, and reports how that stands and what happened to
// it. It reaches only the hosts its manifest names, and never holds the
// credentials its requests carry.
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

	"github.com/saltbo/midwatch/internal/script"
	"github.com/saltbo/midwatch/internal/store"
)

const callTimeout = 2 * time.Minute

// Manifest is a plugin's plugin.json.
type Manifest struct {
	Name        string                `json:"name"`
	Version     string                `json:"version"`
	Description string                `json:"description"`
	Target      string                `json:"target"` // what it connects to, for a person: "owner/name"
	Hosts       []string              `json:"hosts"`  // hosts it may reach
	Auth        map[string]string     `json:"auth"`   // host → credential the core adds
	Types       map[string]store.Type `json:"types"`  // what it keeps; "issue" is stored as name/issue
}

// Credentials returns the value of the Authorization header for a credential
// a manifest names.
type Credentials func(ctx context.Context, name string) (string, error)

// Plugin is a loaded plugin. Every call runs in a new sandbox, so calls share
// nothing but what the core keeps for them.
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
	if p.Name == "" || p.Name == "core" || p.Name == "own" {
		return nil, fmt.Errorf("plugin.json: %q is not a name for a plugin", p.Name)
	}
	if len(p.Hosts) == 0 {
		return nil, fmt.Errorf("%s: names no hosts", p.Name)
	}
	for host := range p.Auth {
		if !slices.Contains(p.Hosts, host) {
			return nil, fmt.Errorf("%s: auth for %s, which is not in hosts", p.Name, host)
		}
	}
	for name, t := range p.Types {
		if err := store.CheckType(p.Name+"/"+name, t); err != nil {
			return nil, err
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

// Connected is what a plugin found where it was pointed at.
type Connected struct {
	Target string         `json:"target"` // as the other side writes it
	Facts  map[string]any `json:"facts"`  // what agents should know of it
	Clone  string         `json:"clone"`  // a git URL, if work is done on its files
	Trunk  string         `json:"trunk"`  // the branch that work starts from
}

// Connect checks a target before it is watched.
func (p *Plugin) Connect(ctx context.Context, target string) (Connected, error) {
	var out Connected
	return out, p.call(ctx, "connect", map[string]any{"target": target}, nil, &out)
}

// Known returns the data of an object the plugin reported before, its blobs as
// their texts, or nil.
type Known func(typ, key string) (map[string]any, error)

// Polled is what a look found.
type Polled struct {
	Puts   []store.Put `json:"puts"`
	Cursor string      `json:"cursor"` // where the next look starts
}

// Poll asks the plugin how things stand since cursor, which is empty the
// first time.
func (p *Plugin) Poll(ctx context.Context, target, trunk, cursor string, known Known) (Polled, error) {
	var out Polled
	err := p.call(ctx, "poll", map[string]any{"target": target, "trunk": trunk, "cursor": cursor}, known, &out)
	for i := range out.Puts {
		out.Puts[i].Type = p.Name + "/" + out.Puts[i].Type
	}
	return out, err
}

func (p *Plugin) call(ctx context.Context, hook string, arg any, known Known, into any) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	h := script.Host{
		Client: &http.Client{Transport: &transport{p}, Timeout: callTimeout}, Hosts: p.Hosts,
		Funcs: map[string]func(json.RawMessage) (any, error){"known": func(in json.RawMessage) (any, error) {
			var a [2]string
			if err := json.Unmarshal(in, &a); err != nil || known == nil {
				return nil, err
			}
			return known(p.Name+"/"+a[0], a[1])
		}},
	}
	if err := script.Call(ctx, p.mod, hook, arg, h, into); err != nil {
		return fmt.Errorf("%s: %w", p.Name, err)
	}
	return nil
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
