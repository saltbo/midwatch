# Temporary quota raises

Research for [#3](https://github.com/saltbo/midwatch/issues/3), checked 2026-12-22. The live observations used the existing `internal/quota.Read` path, with Claude Code `2.1.354` and Codex CLI `0.179.0`. Only field names and types are recorded here. Values in examples are illustrative.

## What Midwatch asks and keeps

`internal/quota.Read` starts Claude with `--input-format stream-json --output-format stream-json --verbose`, sends `get_usage`, and selects the control response whose `request_id` is `usage`. It starts `codex app-server`, performs `initialize`, then sends `account/rateLimits/read` and selects the response with `id: "usage"`.

Claude's decoder keeps `response.response.subscription_type` as `Account.Plan`, and these four fields as two `Account.Windows` entries:

```text
response.response.rate_limits.five_hour.utilization  float
response.response.rate_limits.five_hour.resets_at   string
response.response.rate_limits.seven_day.utilization  float
response.response.rate_limits.seven_day.resets_at   string
```

Codex's decoder keeps `result.rateLimits.planType` as `Account.Plan`. For `primary` and `secondary` it keeps all three fields, converting the duration to the window name and the Unix reset to an RFC3339 timestamp:

```text
result.rateLimits.primary|secondary.usedPercent         number
result.rateLimits.primary|secondary.windowDurationMins  integer
result.rateLimits.primary|secondary.resetsAt            integer
```

`internal/engine/quota.go` persists only those plan, utilization, window-name and reset fields. `shifts` compares the plan, utilization and reset time. It has no representation for an absolute allowance, a multiplier, a promotion, or a provider-supplied reason.

## Claude

**Result: could not be determined.** The live response has no documented promotion or multiplier field, and the `get_usage` control response is not a public stable schema. Claude Code is distributed as a closed binary, so its handler and the server contract cannot be inspected as published source.

### Observed raw response

The response wrapper was `type`, `response`, where `response` had `request_id`, `subtype`, and `response`. The inner response had these fields:

```text
behaviors
  day|week: agents[{name, pct}], behaviors[{count, key, pct}],
    fix{keys, messages}, mcp_servers[{name, pct}], models[{name, pct}],
    plugins, recommendations[{detail, key, pct, title}], request_count,
    session_count, skills[{name, pct}]
  session_usage{bucket_ms, sessions[{session_id, usage[[integer, integer]]}]}
rate_limits
  five_hour|seven_day{limit_dollars, locked_reason, remaining_dollars,
    resets_at, used_dollars, utilization, utilization_precise}
  limits[{group, is_active, kind, percent, percent_precise, resets_at,
    scope, severity}]
  model_scoped[{display_name, resets_at, utilization, utilization_precise}]
  seven_day_breakdown{as_of, rows[{display_name, key, percent,
    percent_of_limit}], window_started_at}
  weekly_scoped_shares[{allowance_percent_of_weekly, limit_index,
    used_percent_of_weekly}]
  extra_usage{credits_can_pay, credits_ever_enabled, currency, daily,
    decimal_places, disabled_reason, is_enabled, monthly_limit,
    spend_limit_reached, used_credits, user_disabled, utilization, weekly}
  meter{critical, show_from, warning}
  spend{auto_reload, balance, can_purchase_credits, can_toggle, cap,
    disabled_reason, disclaimer, enabled, limit, newest_in_app_pack,
    percent, severity, spent{credits, money{amount_minor, currency,
    exponent}}, used{amount_minor, currency, exponent}}
  member_dashboard_available, message_limit, rate_limits_available,
  usage_credits_settings_path, usage_scopes
  plus nullable server-defined keys: amber_cistern, amber_cistern_offer,
    amber_gauge, amber_ladder, brass_thimble, cedar_ember, cinder_cove,
    copper_kite, granite_teacup, harbor_lantern, iguana_necktie,
    juniper_tide, maple_sundial, nimbus_quill, omelette_promotional,
    pace, promo_credits, seven_day_cowork, seven_day_oauth_apps,
    seven_day_omelette, seven_day_opus, seven_day_sonnet, starry_waterfall,
    tangelo, wattle_ember
session{model_usage, total_api_duration_ms, total_cost_usd, total_duration_ms,
  total_lines_added, total_lines_removed}
subscription_type
```

In this reading the server-defined keys were `null`; that records one account state, not a guarantee that a key cannot become an object during a promotion. The response did contain no absolute limit, multiplier, promotion status, or documented meaning for those names. The `limits` rows and `weekly_scoped_shares` expose percentages and scopes, not the allowance behind them. The Claude Code status-line documentation likewise documents only `rate_limits.five_hour|seven_day.used_percentage` and `resets_at`, plus an optional spend limit. [Claude Code status-line fields](https://code.claude.com/docs/en/statusline#available-data)

If a future documented field states a temporary allowance, `quota.claude` should preserve that field with its expiry or reset boundary. `shifts` could compare the old and new effective allowance and announce an increase only when the provider says it is temporary. It should not infer that from an undocumented codename or from a missing field.

## Codex

**Result: no direct temporary-raise field was found in the published schema.** The current public schema describes windows, plan, credits, spend controls, reset credits, and an optional `rateLimitUpsell` JSON value. It does not define a multiplier, an absolute included-usage limit, a promotion flag, or a validity interval for a raise. The live response had `rateLimitUpsell: null` and no reset-credit rows.

### Observed raw response

The response was `{id, result}`. `result` returned:

```text
accountId
ordinaryUsageAllowed
rateLimitResetCredits{availableCount, credits[]}
rateLimitUpsell
rateLimits
  credits{balance, hasCredits, unlimited}
  individualLimit
  limitId, limitName, normalModelSlug, planType
  primary|secondary{resetsAt, usedPercent, windowDurationMins}
  rateLimitReachedType, spendControlReached
rateLimitsByLimitId{<limit id>: same rate-limit snapshot as rateLimits}
```

The published schema says `rateLimitUpsell` is an optional backend-owned banner whose nested keys retain a backend `snake_case` contract. That is an eligibility or messaging surface, not a typed statement that the included window was doubled. The schema's `RateLimitResetCredit` records a granted reset credit with `id`, `grantedAt`, `expiresAt`, `resetType`, `status`, `title`, and `description`; consuming a reset credit is different from raising the normal allowance. [Codex `GetAccountRateLimitsResponse` schema](https://github.com/openai/codex/blob/main/codex-rs/app-server-protocol/schema/json/v2/GetAccountRateLimitsResponse.json) and [Codex app-server protocol](https://github.com/openai/codex/blob/main/codex-rs/app-server-protocol/src/protocol/v2/account.rs)

If Codex later documents a field containing the effective allowance and its expiry, the decoder should retain it alongside each bucket in `rateLimitsByLimitId`. `shifts` could then compare that effective allowance, keyed by limit id and window duration, and announce a temporary increase when the expiry is still in the future.

## Estimate if no provider field exists

The smallest estimate would use two successive stored window readings. For a window, calculate the utilization increase divided by elapsed time, then compare it with the token counts of Midwatch sessions that ran in that interval. A candidate signal is an abrupt change in estimated tokens per one percentage point, sustained over more than one reading, while the reset boundary and plan stay stable.

That estimate is badly confounded by the owner's own use, model changes, prompt-cache weighting, server-side token accounting, concurrent sessions, rounding, and the fact that Midwatch currently stores session lifecycle data but no provider token counts. Adding useful token counts would therefore require runtime and storage work before the estimate could be evaluated. It would also report a guess rather than a provider fact. This is not worth building for #3 unless a provider first exposes no usable field and the owner accepts a probabilistic notice.
