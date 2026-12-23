package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/saltbo/midwatch/internal/store"
)

// coreTypes are what every fleet keeps, whatever it is connected to.
var coreTypes = map[string]store.Type{
	"settings": {Fields: store.Fields{
		"seats": {Type: "int", Required: true}, "low_water": {Type: "int", Required: true}, "ripen": {Type: "int", Required: true}, "cycle": {Type: "int", Required: true}, "poll": {Type: "int", Required: true},
		"chat": {Type: "string", Required: true}, "office": {Type: "string", Required: true}, "crew": {Type: "string", Required: true}, "secretary": {Type: "string", Required: true},
	}},
	"decision": {Fields: store.Fields{
		"text": {Type: "text", Required: true, Max: 4000}, "by": {Type: "enum", Values: []string{"owner", "captain"}, Required: true},
		"status": {Type: "enum", Values: []string{"active", "superseded"}, Required: true}, "replaced_by": {Type: "ref", To: "core/decision"},
	}},
	"lesson": {Fields: store.Fields{
		"text": {Type: "text", Required: true, Max: 4000}, "status": {Type: "enum", Values: []string{"active", "dropped"}, Required: true},
	}},
	"handbook": {Fields: store.Fields{
		"title": {Type: "string", Required: true, Max: 120}, "for": {Type: "enum", Values: []string{"captain", "crew", "secretary", "all"}, Required: true},
		"text": {Type: "blob", Required: true}, "status": {Type: "enum", Values: []string{"active", "dropped"}, Required: true},
	}},
	"toolbox": {Fields: store.Fields{"commands": {Type: "string[]", Required: true}, "files": {Type: "blob", Required: true}}},
	"quota": {
		Fields: store.Fields{"provider": {Type: "string", Required: true}},
		Events: map[string]store.Fields{"shifted": {
			"news": {Type: "text", Required: true}, "change": {Type: "enum", Values: []string{"plan", "cards", "early_reset", "reset", "reset_time", "nearly_used"}},
			"window": {Type: "string"}, "used": {Type: "number"}, "from_used": {Type: "number"},
			"resets": {Type: "time"}, "from_resets": {Type: "time"}, "plan": {Type: "string"}, "cards": {Type: "int"},
		}},
	},
	"model": {Fields: store.Fields{"good_at": {Type: "text", Required: true, Max: 4000}}},
	"suggestion": {Fields: store.Fields{
		"text": {Type: "text", Required: true, Max: 4000}, "job": {Type: "int"}, "status": {Type: "enum", Values: []string{"open", "taken", "declined"}, Required: true},
	}},
}

// Settings are the numbers and models a captain steers its fleet by. Times
// are in minutes. A model setting is one model, or several in order of
// preference, of which the first with quota left is used.
type Settings struct {
	Seats     int    `json:"seats"`     // how many crew members work at once
	LowWater  int    `json:"low_water"` // the captain is woken when fewer jobs wait
	Ripen     int    `json:"ripen"`     // how long a finished job waits for company before it wakes the captain
	Cycle     int    `json:"cycle"`     // the captain is woken this often in any case
	Poll      int    `json:"poll"`      // how often connections are looked at
	Chat      string `json:"chat"`
	Office    string `json:"office"`
	Crew      string `json:"crew"` // for a job that names no model
	Secretary string `json:"secretary"`
}

func (s Settings) check() error {
	for name, x := range map[string]struct{ v, lo, hi int }{
		"seats": {s.Seats, 1, 20}, "low_water": {s.LowWater, 0, 50}, "ripen": {s.Ripen, 0, 1440}, "cycle": {s.Cycle, 10, 10080}, "poll": {s.Poll, 1, 1440},
	} {
		if x.v < x.lo || x.v > x.hi {
			return fmt.Errorf("%s is between %d and %d", name, x.lo, x.hi)
		}
	}
	for name, list := range map[string]string{"chat": s.Chat, "office": s.Office, "crew": s.Crew, "secretary": s.Secretary} {
		ms, err := models(list)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		for _, m := range ms {
			if name == "secretary" && m.Provider != "claude" && m.Provider != "codex" {
				return fmt.Errorf("the secretary runs on claude or codex, and not on %q", m.Provider)
			}
		}
	}
	return nil
}

func models(list string) ([]store.Model, error) {
	var out []store.Model
	for _, s := range strings.Split(list, ",") {
		m, err := store.ParseModel(s)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

// defaults are the settings of a new fleet, for the providers at hand.
func defaults(providers []string) Settings {
	s := Settings{Seats: 3, LowWater: 2, Ripen: 15, Cycle: 240, Poll: 3}
	kinds := []struct {
		to   *string
		with map[string]string
	}{
		{&s.Chat, map[string]string{"claude": "claude/claude-opus-5-6@medium", "codex": "codex/gpt-6.2-sol@medium"}},
		{&s.Office, map[string]string{"claude": "claude/claude-opus-5-6@high", "codex": "codex/gpt-6.2-sol@high"}},
		{&s.Crew, map[string]string{"claude": "claude/claude-opus-5-6@high", "codex": "codex/gpt-6.2-sol@high"}},
		{&s.Secretary, map[string]string{"claude": "claude/claude-haiku-5-5", "codex": "codex/gpt-6-luna@low"}},
	}
	for _, k := range kinds {
		var list []string
		for _, p := range providers {
			list = append(list, k.with[p])
		}
		*k.to = strings.Join(list, ", ")
	}
	return s
}

const settingsKey = "fleet"

func (e *Engine) settings(fleet int64) (Settings, error) {
	var s Settings
	o, err := e.Store.Object(store.Scope{Fleet: fleet}, "core/settings", settingsKey)
	if err != nil {
		return s, err
	}
	b, err := json.Marshal(o.Data)
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(b, &s)
}

// Settings returns a fleet's settings.
func (e *Engine) Settings(fleet int64) (Settings, error) { return e.settings(fleet) }

// SetSettings changes some of a fleet's settings.
func (e *Engine) SetSettings(fleet int64, by store.Actor, change map[string]any, why string) error {
	now, err := e.settings(fleet)
	if err != nil {
		return err
	}
	b, err := json.Marshal(change)
	if err != nil {
		return err
	}
	next := now
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&next); err != nil {
		return fmt.Errorf("the settings are %s: %w", strings.Join(settingNames(), ", "), err)
	}
	if err := next.check(); err != nil {
		return err
	}
	return e.Store.Tx(func(tx *store.Store) error {
		_, changed, err := tx.Commit(store.Scope{Fleet: fleet}, by, store.Put{Type: "core/settings", Key: settingsKey, Patch: fields(next), Note: why})
		if err != nil || !changed {
			return err
		}
		return e.notify(tx, "The settings changed: "+string(b), "fleet_id = ? AND kind IN ('chat', 'office') AND id <> ?", fleet, by.Session)
	})
}

func settingNames() (out []string) {
	t := reflect.TypeFor[Settings]()
	for i := range t.NumField() {
		out = append(out, t.Field(i).Tag.Get("json"))
	}
	return out
}

func fields(v any) map[string]any {
	var out map[string]any
	b, err := json.Marshal(v)
	if err == nil {
		err = json.Unmarshal(b, &out)
	}
	if err != nil {
		panic(err) // a struct of plain fields always goes through JSON
	}
	return out
}

// number is the key of the next object of a type that numbers them.
func number(tx *store.Store, at store.Scope, typ string) (string, error) {
	all, err := store.Find[store.Object](tx, "WHERE fleet_id = ? AND type = ? ORDER BY id DESC LIMIT 1", at.Fleet, typ)
	if err != nil {
		return "", err
	}
	n := 0
	if len(all) > 0 {
		_, _ = fmt.Sscanf(all[0].Key, "%d", &n)
	}
	return fmt.Sprint(n + 1), nil
}

// Decide records a decision, in place of an earlier one if replaces names it.
// What the owner decided is changed by the owner alone.
func (e *Engine) Decide(at store.Scope, by store.Actor, text, whose, replaces string) (key string, err error) {
	err = e.Store.Tx(func(tx *store.Store) error {
		var old store.Object
		if replaces != "" {
			if old, err = store.One[store.Object](tx, "WHERE fleet_id = ? AND type = 'core/decision' AND key = ?", at.Fleet, replaces); err != nil {
				return fmt.Errorf("there is no decision %s", replaces)
			}
			if old.Text("by") == "owner" && whose != "owner" {
				return errors.New("the owner made that decision, so only the owner changes it: ask them with `mw say`")
			}
			at.Project = old.ProjectID
		}
		if key, err = number(tx, at, "core/decision"); err != nil {
			return err
		}
		if _, _, err := tx.Commit(at, by, store.Put{Type: "core/decision", Key: key, Patch: map[string]any{"text": text, "by": whose, "status": "active"}}); err != nil {
			return err
		}
		if replaces != "" {
			if _, _, err := tx.Commit(at, by, store.Put{Type: "core/decision", Key: replaces, Patch: map[string]any{"status": "superseded", "replaced_by": key}}); err != nil {
				return err
			}
		}
		news := fmt.Sprintf("A new decision by the %s (%s): %s", whose, key, text)
		if replaces != "" {
			news += fmt.Sprintf(" It replaces decision %s.", replaces)
		}
		return e.notify(tx, news, "fleet_id = ? AND id <> ? AND (project_id = 0 OR ? = 0 OR project_id = ?)", at.Fleet, by.Session, at.Project, at.Project)
	})
	return key, err
}

// Learn records something later sessions should know.
func (e *Engine) Learn(at store.Scope, by store.Actor, text string) (key string, err error) {
	err = e.Store.Tx(func(tx *store.Store) error {
		if key, err = number(tx, at, "core/lesson"); err != nil {
			return err
		}
		_, _, err := tx.Commit(at, by, store.Put{Type: "core/lesson", Key: key, Patch: map[string]any{"text": text, "status": "active"}})
		return err
	})
	return key, err
}

// kept returns what applies to a project, or to the whole fleet when project
// is 0: things of the fleet, and of that project.
func (e *Engine) kept(typ string, at store.Scope) ([]store.Object, error) {
	return store.Find[store.Object](e.Store, "WHERE fleet_id = ? AND project_id IN (0, ?) AND type = ? AND json_extract(data, '$.status') = 'active' ORDER BY project_id, id", at.Fleet, at.Project, typ)
}
