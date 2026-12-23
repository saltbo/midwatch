package store

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Field is what a field of an object, or of an event's payload, may hold.
type Field struct {
	// Type is one of string, text, int, number, bool, time, enum, string[],
	// ref, ref[] or blob. A string is short and a text is long; both are for
	// reading, and programs decide by none of them. A blob is kept apart by
	// its hash, and given as the text itself.
	Type     string   `json:"type"`
	Required bool     `json:"required,omitempty"`
	Max      int      `json:"max,omitempty"` // characters of a string or a text
	Values   []string `json:"values,omitempty"`
	To       string   `json:"to,omitempty"` // the type a ref points at
}

// Fields are the fields of a type, by name.
type Fields map[string]Field

// Type is what may be kept under a name such as "github/issue". What does
// not fit is refused when it is written, so whoever reads can rely on it.
type Type struct {
	Fields Fields            `json:"fields"`
	Events map[string]Fields `json:"events,omitempty"`
}

var (
	fieldTypes  = []string{"string", "text", "int", "number", "bool", "time", "enum", "string[]", "ref", "ref[]", "blob"}
	namePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	typePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]*/[a-z][a-z0-9_]*$`)
)

func (f Fields) check(where string) error {
	var errs []error
	for name, x := range f {
		at := where + "." + name
		switch {
		case !namePattern.MatchString(name):
			errs = append(errs, fmt.Errorf("%s: a field's name is lower case letters, digits and _", at))
		case !slices.Contains(fieldTypes, x.Type):
			errs = append(errs, fmt.Errorf("%s: there is no type %q; it is one of %s", at, x.Type, strings.Join(fieldTypes, ", ")))
		case x.Type == "enum" && len(x.Values) == 0:
			errs = append(errs, fmt.Errorf("%s: an enum names its values", at))
		case strings.HasPrefix(x.Type, "ref") && !typePattern.MatchString(x.To):
			errs = append(errs, fmt.Errorf("%s: a ref names the type it points at in \"to\"", at))
		}
	}
	return errors.Join(errs...)
}

// types are the types that may be kept: those of the core and of plugins,
// which every fleet has, and those a fleet declared for itself.
type types struct {
	mu  sync.RWMutex
	all map[string]Type
	own map[int64]map[string]Type
}

func newTypes() *types { return &types{all: map[string]Type{}, own: map[int64]map[string]Type{}} }

// CheckType says what is wrong with a declaration.
func CheckType(name string, t Type) error {
	if !typePattern.MatchString(name) {
		return fmt.Errorf("%q is not the name of a type: write it as owner/name", name)
	}
	errs := []error{t.Fields.check(name)}
	for ev, f := range t.Events {
		if !namePattern.MatchString(ev) {
			errs = append(errs, fmt.Errorf("%s: %q is not a name for an event", name, ev))
		}
		errs = append(errs, f.check(name+" "+ev))
	}
	return errors.Join(errs...)
}

// Declare makes a type known to every fleet.
func (s *Store) Declare(name string, t Type) error {
	if err := CheckType(name, t); err != nil {
		return err
	}
	s.types.mu.Lock()
	defer s.types.mu.Unlock()
	s.types.all[name] = t
	return nil
}

// DeclareOwn replaces the types a fleet declared for itself, whose names
// begin with "own/".
func (s *Store) DeclareOwn(fleet int64, own map[string]Type) error {
	for name, t := range own {
		if !strings.HasPrefix(name, "own/") {
			return fmt.Errorf("%s: a fleet's own types are called own/…", name)
		}
		if err := CheckType(name, t); err != nil {
			return err
		}
	}
	s.types.mu.Lock()
	defer s.types.mu.Unlock()
	s.types.own[fleet] = own
	return nil
}

// TypeOf returns a type a fleet can use.
func (s *Store) TypeOf(fleet int64, name string) (Type, error) {
	s.types.mu.RLock()
	defer s.types.mu.RUnlock()
	if t, ok := s.types.own[fleet][name]; ok {
		return t, nil
	}
	if t, ok := s.types.all[name]; ok {
		return t, nil
	}
	return Type{}, fmt.Errorf("there is no type %q; there are %s", name, strings.Join(s.types.names(fleet), ", "))
}

func (t *types) names(fleet int64) []string {
	var out []string
	for n := range t.all {
		out = append(out, n)
	}
	for n := range t.own[fleet] {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// TypeNames are the types a fleet can use.
func (s *Store) TypeNames(fleet int64) []string {
	s.types.mu.RLock()
	defer s.types.mu.RUnlock()
	return s.types.names(fleet)
}

// fit returns v as f keeps it, or says what is wrong with it. Refs come as
// the ID or the key of the object they mean, which find looks up.
func (f Field) fit(v any, find func(to string, v any) (int64, error), blob func(string) (string, error)) (any, error) {
	wrong := func(want string) error { return fmt.Errorf("wants %s, and got %s", want, brief(v)) }
	whole := func(v any) (int64, bool) {
		switch n := v.(type) {
		case float64:
			return int64(n), n == math.Trunc(n)
		case int64:
			return n, true
		case int:
			return int64(n), true
		}
		return 0, false
	}
	switch f.Type {
	case "string", "text", "blob":
		t, ok := v.(string)
		if !ok {
			return nil, wrong("a " + map[string]string{"string": "string", "text": "text", "blob": "text"}[f.Type])
		}
		if f.Type == "blob" {
			return blob(t)
		}
		most := f.Max
		if most == 0 {
			most = map[string]int{"string": 1000, "text": 100_000}[f.Type]
		}
		if n := utf8.RuneCountInString(t); n > most {
			return nil, fmt.Errorf("wants at most %d characters, and got %d", most, n)
		}
		return t, nil
	case "int":
		if n, ok := whole(v); ok {
			return n, nil
		}
		return nil, wrong("a whole number")
	case "number":
		switch v.(type) {
		case float64, int64, int:
			return v, nil
		}
		return nil, wrong("a number")
	case "bool":
		if _, ok := v.(bool); !ok {
			return nil, wrong("true or false")
		}
		return v, nil
	case "time":
		t, ok := v.(string)
		if !ok {
			return nil, wrong("a time such as 2026-01-31T09:00:00Z")
		}
		at, err := time.Parse(time.RFC3339, t)
		if err != nil {
			return nil, wrong("a time such as 2026-01-31T09:00:00Z")
		}
		return Stamp(at), nil
	case "enum":
		if t, ok := v.(string); !ok || !slices.Contains(f.Values, t) {
			return nil, wrong("one of " + strings.Join(f.Values, ", "))
		}
		return v, nil
	case "ref":
		id, err := find(f.To, v)
		return id, err
	case "string[]", "ref[]":
		xs, ok := v.([]any)
		if !ok {
			if ss, isStrings := v.([]string); isStrings {
				xs, ok = make([]any, len(ss)), true
				for i, x := range ss {
					xs[i] = x
				}
			}
		}
		if !ok {
			return nil, wrong("a list")
		}
		out := make([]any, len(xs))
		one := Field{Type: strings.TrimSuffix(f.Type, "[]"), To: f.To}
		for i, x := range xs {
			y, err := one.fit(x, find, blob)
			if err != nil {
				return nil, fmt.Errorf("item %d %w", i+1, err)
			}
			out[i] = y
		}
		return out, nil
	}
	return nil, fmt.Errorf("there is no type %q", f.Type)
}

func brief(v any) string {
	s := fmt.Sprintf("%#v", v)
	if v == nil {
		s = "null"
	}
	if r := []rune(s); len(r) > 80 {
		s = string(r[:80]) + "…"
	}
	return s
}
