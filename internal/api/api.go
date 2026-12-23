// Package api is how other programs of the user reach the core: a socket only
// they can open. The user's own programs carry the owner's token, and the tool of
// a session carries that session's, by which the core knows who asks.
package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"

	"github.com/saltbo/midwatch/internal/engine"
	"github.com/saltbo/midwatch/internal/home"
	"github.com/saltbo/midwatch/internal/store"
)

// State is everything the user's programs show.
type State struct {
	Rev      int64           `json:"rev"`
	Version  string          `json:"version"`
	Runtime  string          `json:"runtime"`
	Runtimes []string        `json:"runtimes"`
	Checks   []Check         `json:"checks"`
	LegacyDB string          `json:"legacy_db,omitempty"`
	Accounts []store.Account `json:"accounts"`
	Fleets   []Fleet         `json:"fleets"`
}

// Check is something Midwatch needs of this machine.
type Check struct {
	Name  string `json:"name"`
	Error string `json:"error"` // empty when it is fine
	Lack  string `json:"lack"`  // one of runtime.Lack, where that is what is wrong
}

// Fleet is a fleet with what is in it.
type Fleet struct {
	store.Fleet
	Busy       bool              `json:"busy"`   // the captain writes an answer
	Link       string            `json:"link"`   // where the chat's session opens
	Office     *store.Session    `json:"office"` // the captain at work now, if it is
	Projects   []Project         `json:"projects"`
	Messages   []store.Message   `json:"messages"`
	Mail       []Mail            `json:"mail"` // what is open, and what was closed last
	Jobs       []Job             `json:"jobs"` // what waits or runs, and what ended last
	Settings   engine.Settings   `json:"settings"`
	Handbook   []Page            `json:"handbook"`
	Commands   []string          `json:"commands"` // of the toolbox
	Decisions  []store.Object    `json:"decisions"`
	Lessons    []store.Object    `json:"lessons"`
	Models     []engine.Record   `json:"models"`
	Changes    []Change          `json:"changes"` // of the settings, the handbook and the toolbox
	Allotments []store.Allotment `json:"allotments"`
}

// Project is a project and what it is connected to.
type Project struct {
	store.Project
	Connections []store.Connection `json:"connections"`
}

// Mail is a mail and what it points at.
type Mail struct {
	store.Mail
	Project string `json:"project"`
	URL     string `json:"url"`
	// What it says, for an app to put in the language of its user: the object as
	// it was when the mail came and the change that brought it, or the report.
	Object *store.Object `json:"object"`
	Entry  *store.Entry  `json:"entry"`
	Report *Report       `json:"report"`
}

// Report is what a crew said of a job.
type Report struct {
	Title  string `json:"title"`
	Status string `json:"status"` // done or stuck
}

// Job is a job and its sessions.
type Job struct {
	store.Job
	Project  string          `json:"project"`
	Sessions []store.Session `json:"sessions"`
	Waits    []engine.Wait   `json:"waits"` // what keeps it in the queue
}

// Page is a page of the handbook.
type Page struct {
	store.Object
	Project string `json:"project"`
	Text    string `json:"text"`
}

// Change is something a captain, or its owner, changed about how the fleet works.
type Change struct {
	store.Entry
	Type string `json:"type"`
	Key  string `json:"key"`
	Now  int64  `json:"now"` // the revision the thing is at
}

// Client calls the core.
type Client struct {
	http  *http.Client
	token string
}

// ErrNotRunning is returned when no core listens.
var ErrNotRunning = errors.New("Midwatch is not running")

// Dial prepares a client; token is empty for the owner's.
func Dial(d home.Dir, token string) (*Client, error) {
	if token == "" {
		b, err := os.ReadFile(d.OwnerToken())
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNotRunning
		}
		if err != nil {
			return nil, err
		}
		token = strings.TrimSpace(string(b))
	}
	return &Client{token: token, http: &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var nd net.Dialer
			return nd.DialContext(ctx, "unix", d.Socket())
		},
	}}}, nil
}

// Close lets go of the connection.
func (c *Client) Close() { c.http.CloseIdleConnections() }

// Call asks the core for op.
func (c *Client) Call(ctx context.Context, op string, args, into any) error {
	b, err := json.Marshal(args)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://midwatch/v1/"+op, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	res, err := c.http.Do(req)
	if err != nil {
		var ne *net.OpError
		if errors.As(err, &ne) && ne.Op == "dial" {
			return ErrNotRunning
		}
		return err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(body, &e) != nil || e.Error == "" {
			e.Error = fmt.Sprintf("HTTP %d", res.StatusCode)
		}
		return errors.New(e.Error)
	}
	if into == nil {
		return nil
	}
	return json.Unmarshal(body, into)
}

// ownerToken reads the owner's token, making it the first time.
func ownerToken(d home.Dir) (string, error) {
	b, err := os.ReadFile(d.OwnerToken())
	if err == nil && len(bytes.TrimSpace(b)) > 0 {
		return string(bytes.TrimSpace(b)), nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	var r [24]byte
	_, _ = rand.Read(r[:])
	t := hex.EncodeToString(r[:])
	return t, os.WriteFile(d.OwnerToken(), []byte(t+"\n"), 0o600)
}
