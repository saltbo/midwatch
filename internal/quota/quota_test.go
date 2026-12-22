package quota

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDecode(t *testing.T) {
	a, err := claude([]byte(`{"type":"control_response","response":{"subtype":"success","request_id":"usage","response":{"subscription_type":"max","rate_limits":{"five_hour":{"utilization":18,"resets_at":"2026-12-22T20:10:00+00:00"},"seven_day":{"utilization":66,"resets_at":"2026-12-26T16:00:00+00:00"}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if w, ok := a.Window("7d"); !ok || w.Used != 66 || w.Resets != "2026-12-26T16:00:00Z" {
		t.Errorf("claude 7d = %+v", w)
	}
	a, err = codex([]byte(`{"id":"usage","result":{"rateLimits":{"primary":{"usedPercent":0,"windowDurationMins":300,"resetsAt":1797974970},"secondary":{"usedPercent":64,"windowDurationMins":10080,"resetsAt":1798346996},"planType":"plus"},"rateLimitResetCredits":{"availableCount":2,"credits":[{"status":"available","expiresAt":1798346996},{"status":"available","expiresAt":1797974970}]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if w, ok := a.Window("7d"); !ok || w.Used != 64 || a.Plan != "plus" || a.Cards != 2 || a.CardExpires != "2026-12-22T21:29:30Z" {
		t.Errorf("codex = %+v", a)
	}
	if _, err := codex([]byte(`{"id":"usage","error":{"message":"not signed in"}}`)); err == nil {
		t.Error("no error for a refusal")
	}
}

func TestUseCard(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "codex")
	script := `#!/bin/sh
while read -r line; do
case $line in
  *consume*'"idempotencyKey":"none"'*) echo '{"id":"usage","result":{"outcome":"noCredit"}}' ;;
  *consume*'"idempotencyKey":"k1"'*) echo '{"id":"usage","result":{"outcome":"reset"}}' ;;
esac
done
`
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := UseCard(t.Context(), "codex", bin, "k1"); err != nil {
		t.Error(err)
	}
	if err := UseCard(t.Context(), "codex", bin, "none"); err == nil {
		t.Error("no error without a card")
	}
}

// TestLive reads the accounts signed in here: MIDWATCH_LIVE=quota go test ./internal/quota -run Live
func TestLive(t *testing.T) {
	if !strings.Contains(os.Getenv("MIDWATCH_LIVE"), "quota") {
		t.Skip("set MIDWATCH_LIVE=quota")
	}
	for _, p := range []string{"claude", "codex"} {
		t.Run(p, func(t *testing.T) {
			t.Parallel()
			a, err := Read(t.Context(), p, p)
			if err != nil || len(a.Windows) == 0 {
				t.Fatalf("%+v, %v", a, err)
			}
			t.Logf("%+v", a)
		})
	}
}
