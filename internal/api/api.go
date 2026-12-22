// Package api is how other programs of the user reach the core: a socket only
// they can open. The user's own programs carry the owner's token, and a
// captain's tool carries its fleet's, which reaches that fleet alone.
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
	Accounts []store.Account `json:"accounts"`
	Fleets   []Fleet         `json:"fleets"`
}

// Check is something Midwatch needs of this machine.
type Check struct {
	Name  string `json:"name"`
	Error string `json:"error"` // empty when it is fine
}

// Fleet is a fleet with what is in it.
type Fleet struct {
	store.Fleet
	Busy       bool              `json:"busy"` // the captain is thinking
	Link       string            `json:"link"` // where the captain's session opens
	Projects   []Project         `json:"projects"`
	Messages   []store.Message   `json:"messages"`
	Changes    []store.Change    `json:"changes"`
	Allotments []store.Allotment `json:"allotments"`
}

// Project is a project with what is in it.
type Project struct {
	store.Project
	Repos     []store.Repo     `json:"repos"`
	Tasks     []Task           `json:"tasks"`
	Approvals []store.Approval `json:"approvals"`
	Records   []store.Record   `json:"records"`
	Unread    int              `json:"unread"`   // events not judged yet
	Watching  bool             `json:"watching"` // events are being judged
}

// Task is a task and its sessions.
type Task struct {
	store.Task
	Repo     string          `json:"repo"`
	Sessions []store.Session `json:"sessions"`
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
