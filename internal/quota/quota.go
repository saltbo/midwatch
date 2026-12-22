// Package quota reads how much of a subscription is used, from the programs
// the user is signed in to. Reading costs nothing of it.
package quota

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"time"

	"github.com/saltbo/midwatch/internal/runtime"
	"github.com/saltbo/midwatch/internal/store"
)

const (
	codexInit  = `{"id":"init","method":"initialize","params":{"clientInfo":{"name":"midwatch","version":"1"}}}`
	codexReady = `{"method":"initialized"}`
)

// UseCard spends one of the resets the user was granted. The same key never
// spends a second one, so a call that broke off can be made again.
func UseCard(ctx context.Context, provider, bin, key string) error {
	if provider != "codex" {
		return fmt.Errorf("%s has no reset cards", provider)
	}
	req, err := json.Marshal(map[string]any{"id": "usage", "method": "account/rateLimitResetCredit/consume", "params": map[string]string{"idempotencyKey": key}})
	if err != nil {
		return err
	}
	raw, err := ask(ctx, bin, []string{"app-server"}, codexInit, codexReady, string(req))
	if err != nil {
		return err
	}
	var m struct {
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
		Result struct {
			Outcome string `json:"outcome"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}
	switch {
	case m.Error != nil:
		return errors.New(m.Error.Message)
	case m.Result.Outcome == "reset", m.Result.Outcome == "alreadyRedeemed":
		return nil
	case m.Result.Outcome == "nothingToReset":
		return errors.New("Codex has no limit to reset now, and the card was not used")
	case m.Result.Outcome == "noCredit":
		return errors.New("there is no reset card left")
	}
	return fmt.Errorf("Codex answered %q", m.Result.Outcome)
}

// Read reads the account of a provider whose program is bin.
func Read(ctx context.Context, provider, bin string) (store.Account, error) {
	switch provider {
	case "claude":
		raw, err := ask(ctx, bin, []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose"},
			`{"type":"control_request","request_id":"init","request":{"subtype":"initialize"}}`,
			`{"type":"control_request","request_id":"usage","request":{"subtype":"get_usage"}}`)
		if err != nil {
			return store.Account{}, err
		}
		return claude(raw)
	case "codex":
		raw, err := ask(ctx, bin, []string{"app-server"},
			codexInit, codexReady,
			`{"id":"usage","method":"account/rateLimits/read"}`)
		if err != nil {
			return store.Account{}, err
		}
		return codex(raw)
	}
	return store.Account{}, fmt.Errorf("no way to read the quota of %q", provider)
}

// ask starts a program that talks JSON lines, and returns the line that
// answers the request called "usage".
func ask(ctx context.Context, bin string, args []string, lines ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = runtime.Env()
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	for _, l := range lines {
		if _, err := io.WriteString(in, l+"\n"); err != nil {
			return nil, err
		}
	}
	sc := bufio.NewScanner(out)
	sc.Buffer(nil, 4<<20)
	for sc.Scan() {
		var m struct {
			ID       any `json:"id"`
			Response struct {
				RequestID string `json:"request_id"`
			} `json:"response"`
		}
		if json.Unmarshal(sc.Bytes(), &m) == nil && (m.ID == "usage" || m.Response.RequestID == "usage") {
			return append([]byte(nil), sc.Bytes()...), nil
		}
	}
	if ctx.Err() != nil {
		return nil, errors.New("no answer in 30 seconds")
	}
	return nil, errors.New("it ended without an answer")
}

func claude(raw []byte) (store.Account, error) {
	type window struct {
		Used   float64 `json:"utilization"`
		Resets string  `json:"resets_at"`
	}
	var m struct {
		Response struct {
			Error    string `json:"error"`
			Response struct {
				Plan   string `json:"subscription_type"`
				Limits *struct {
					Five  *window `json:"five_hour"`
					Seven *window `json:"seven_day"`
				} `json:"rate_limits"`
			} `json:"response"`
		} `json:"response"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return store.Account{}, err
	}
	if m.Response.Error != "" {
		return store.Account{}, errors.New(m.Response.Error)
	}
	r := m.Response.Response
	a := store.Account{Provider: "claude", Plan: r.Plan}
	if r.Limits == nil {
		return a, errors.New("this sign-in has no subscription limits to read")
	}
	for _, w := range []struct {
		name string
		w    *window
	}{{"5h", r.Limits.Five}, {"7d", r.Limits.Seven}} {
		if w.w != nil {
			t, _ := time.Parse(time.RFC3339, w.w.Resets)
			a.Windows = append(a.Windows, store.Window{Name: w.name, Used: w.w.Used, Resets: store.Stamp(t)})
		}
	}
	return a, nil
}

func codex(raw []byte) (store.Account, error) {
	type window struct {
		Used   float64 `json:"usedPercent"`
		Mins   int     `json:"windowDurationMins"`
		Resets int64   `json:"resetsAt"`
	}
	var m struct {
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
		Result struct {
			Limits struct {
				Plan      string  `json:"planType"`
				Primary   *window `json:"primary"`
				Secondary *window `json:"secondary"`
			} `json:"rateLimits"`
			Cards *struct {
				Available int `json:"availableCount"`
				List      []struct {
					Status  string `json:"status"`
					Expires int64  `json:"expiresAt"`
				} `json:"credits"`
			} `json:"rateLimitResetCredits"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return store.Account{}, err
	}
	if m.Error != nil {
		return store.Account{}, errors.New(m.Error.Message)
	}
	a := store.Account{Provider: "codex", Plan: m.Result.Limits.Plan}
	if c := m.Result.Cards; c != nil {
		var first int64
		for _, x := range c.List {
			if x.Status == "available" && x.Expires > 0 && (first == 0 || x.Expires < first) {
				first = x.Expires
			}
		}
		a.Cards = c.Available
		if first > 0 {
			a.CardExpires = store.Stamp(time.Unix(first, 0))
		}
	}
	for _, w := range []*window{m.Result.Limits.Primary, m.Result.Limits.Secondary} {
		if w != nil {
			name := fmt.Sprintf("%dh", w.Mins/60)
			if w.Mins >= 1440 {
				name = fmt.Sprintf("%dd", w.Mins/1440)
			}
			a.Windows = append(a.Windows, store.Window{Name: name, Used: w.Used, Resets: store.Stamp(time.Unix(w.Resets, 0))})
		}
	}
	if len(a.Windows) == 0 {
		return a, errors.New("this sign-in has no subscription limits to read")
	}
	return a, nil
}
