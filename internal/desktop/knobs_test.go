package desktop

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/saltbo/midwatch/internal/api"
	"github.com/saltbo/midwatch/internal/engine"
	"github.com/saltbo/midwatch/internal/store"
)

// Whoever adds a setting names it in knobs, which every page reads.
func TestEverySettingHasAName(t *testing.T) {
	a := New(&core{}, "en")
	named := map[string]bool{}
	for _, k := range a.knobs() {
		named[k.key] = true
	}
	for f := range reflect.TypeFor[engine.Settings]().Fields() {
		if key := f.Tag.Get("json"); !named[key] {
			t.Errorf("%s has no name in knobs", key)
		}
		delete(named, f.Tag.Get("json"))
	}
	if len(named) > 0 {
		t.Errorf("knobs that are no settings: %v", named)
	}
}

func TestChanged(t *testing.T) {
	settings := func(patch map[string]any) api.Change { return api.Change{Type: "core/settings", Patch: patch} }
	page := func(id int64) api.Change {
		return api.Change{Entry: store.Entry{ObjectID: id}, Type: "core/handbook", Key: "crew"}
	}
	titles := map[int64]string{1: "怎么带船员", 3: ""}
	for _, c := range []struct {
		change api.Change
		en, zh string
	}{
		{settings(map[string]any{"low_water": 4.0}), "Settings: Low water = 4", "设置：补货线 = 4"},
		{settings(map[string]any{"poll": 5.0, "secretary": "codex/gpt-6-luna@low", "cycle": 60.0, "seats": 2.0}),
			"Settings: Seats = 2; Rounds = 60 min; Checks outside = 5 min; Secretary = Codex · gpt-6-luna · low",
			"设置：席位 = 2；定期巡视 = 60 分钟；查看外部动静 = 5 分钟；秘书 = Codex · gpt-6-luna · low"},
		{settings(map[string]any{"crew": "codex/gpt-6.2-sol@high, claude/claude-opus-5-6"}),
			"Settings: Crew = Codex · gpt-6.2-sol · high, else Claude · claude-opus-5-6",
			"设置：船员 = Codex · gpt-6.2-sol · high，没额度时用 Claude · claude-opus-5-6"},
		{settings(map[string]any{"zeal": "much", "beta": true, "seats": 1.0}),
			"Settings: Seats = 1; beta = true; zeal = much", "设置：席位 = 1；beta = true；zeal = much"},
		{settings(map[string]any{"seats": "many", "ripen": nil, "cycle": 1.5, "chat": 7.0, "crew": "", "office": "none"}),
			"Settings: Seats = many; Results wait = —; Rounds = 1.5; Captain, in the chat = 7; Captain, at its mail = none; Crew = —",
			"设置：席位 = many；结果攒多久 = —；定期巡视 = 1.5；舰长（跟你对话） = 7；舰长（处理信箱） = none；船员 = —"},
		{page(1), "Handbook: 怎么带船员", "手册：怎么带船员"},
		{page(2), "Handbook: crew", "手册：crew"},
		{page(3), "Handbook: crew", "手册：crew"},
	} {
		for lang, want := range map[string]string{"en": c.en, "zh": c.zh} {
			if got := New(&core{}, lang).changed(c.change, titles); got != want {
				t.Errorf("%s: got %q, want %q", lang, got, want)
			}
		}
	}
}

func TestChangesPage(t *testing.T) {
	for _, c := range []struct {
		lang, changes, numbers string
		changed, set           []string
	}{
		{"zh", "改动记录", "参数", []string{"设置：席位 = 3", "手册：怎么做一件事", "设置：补货线 = 4；结果攒多久 = 30 分钟；船员 = Codex", "手册：crew"}, []string{"补货线", "查看外部动静", "3 分钟", "240 分钟"}},
		{"en", "Changes", "Numbers", []string{"Settings: Seats = 3", "Handbook: 怎么做一件事", "Settings: Low water = 4; Results wait = 30 min", "Handbook: crew"}, []string{"Low water", "Checks outside", "3 min", "240 min"}},
	} {
		a, _, tt := open(t, scene())
		a.Lang.Set(c.lang)
		a.Open("book/1")
		tt.Advance(time.Second)
		has := func(wants []string) {
			t.Helper()
			all := strings.Join(tt.Texts(), "|")
			for _, want := range wants {
				if !strings.Contains(all, want) {
					t.Errorf("it does not show %q: %q", want, tt.Texts())
				}
			}
		}
		click(t, tt, c.changes)
		has(c.changed)
		shoot(t, tt, "changes-"+c.lang)
		click(t, tt, c.numbers)
		has(c.set)
		shoot(t, tt, "numbers-"+c.lang)
	}
}
