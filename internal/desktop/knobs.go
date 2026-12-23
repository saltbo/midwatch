package desktop

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
)

// knob is one setting as people read it.
type knob struct {
	key, name, hint string
	show            func(v any) string
}

// knobs are the settings in the order they are shown. A setting is named here
// and nowhere else, so that every page calls it the same.
func (a *App) knobs() []knob {
	count := func(v any) string { return written(v) }
	minutes := func(v any) string {
		if n, ok := v.(float64); ok && n == math.Trunc(n) {
			return fmt.Sprintf(a.t("%d min", "%d 分钟"), int(n))
		}
		return written(v)
	}
	models := func(v any) string {
		list, ok := v.(string)
		if !ok || list == "" {
			return written(v)
		}
		var out []string
		for _, m := range strings.Split(list, ",") {
			out = append(out, model(strings.TrimSpace(m)))
		}
		return strings.Join(out, a.t(", else ", "，没额度时用 "))
	}
	return []knob{
		{"seats", a.t("Seats", "席位"), a.t("How many jobs are done at once.", "同时做几件事。"), count},
		{"low_water", a.t("Low water", "补货线"), a.t("With fewer jobs than this in the queue, the captain is woken to plan more.", "排队的任务少于这个数，就叫舰长来安排。"), count},
		{"ripen", a.t("Results wait", "结果攒多久"), a.t("How long a finished job waits for others before the captain looks.", "做完的任务最多等多久，跟别的一起交给舰长看。"), minutes},
		{"cycle", a.t("Rounds", "定期巡视"), a.t("The captain is woken this often in any case.", "再安静，隔这么久舰长也会起来看一遍。"), minutes},
		{"poll", a.t("Checks outside", "查看外部动静"), a.t("How often connected services are looked at for news.", "隔多久去连接的服务上看一次有没有新消息。"), minutes},
		{"chat", a.t("Captain, in the chat", "舰长（跟你对话）"), "", models},
		{"office", a.t("Captain, at its mail", "舰长（处理信箱）"), "", models},
		{"crew", a.t("Crew", "船员"), a.t("For jobs the captain names no model for.", "舰长没指定模型时用。"), models},
		{"secretary", a.t("Secretary", "秘书"), a.t("Decides only whether to wake the captain now.", "只判断要不要现在叫醒舰长。"), models},
	}
}

// written is a value that has no better way to be read.
func written(v any) string {
	if v == nil || v == "" {
		return "—"
	}
	return fmt.Sprint(v)
}

// values are settings by their keys, as a change has them.
func values(v any) (out map[string]any) {
	b, err := json.Marshal(v)
	if err == nil {
		err = json.Unmarshal(b, &out)
	}
	if err != nil {
		return nil
	}
	return out
}

// settingsChanged tells of a change of settings: those with a name in the
// order of the Numbers page, then any other by its key.
func (a *App) settingsChanged(patch map[string]any) string {
	rest := maps.Clone(patch)
	var parts []string
	for _, k := range a.knobs() {
		if v, ok := rest[k.key]; ok {
			parts = append(parts, k.name+" = "+k.show(v))
			delete(rest, k.key)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(rest)) {
		parts = append(parts, key+" = "+written(rest[key]))
	}
	return a.t("Settings: ", "设置：") + strings.Join(parts, a.t("; ", "；"))
}
