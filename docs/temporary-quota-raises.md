# Temporary quota raises

Research for [#3](https://github.com/saltbo/midwatch/issues/3), checked 2026-12-22. The live observations used the existing `internal/quota.Read` path, with Claude Code `2.1.354` and Codex CLI `0.179.0`. Only field names and types are recorded here. Values in examples are illustrative.

## What Midwatch asks and keeps

`internal/quota.Read` starts Claude with `--input-format stream-json --output-format stream-json --verbose`, sends `get_usage`, and selects the control response whose `request_id` is `usage`. It starts `codex app-server`, performs `initialize`, then sends `account/rateLimits/read` and selects the response with `id: "usage"`.

Claude's decoder keeps `response.response.subscription_type` as `Account.Plan`, and these four fields as two `Account.Windows` entries:

```text
response.response.rate_limits.five_hour.utilization   number
response.response.rate_limits.five_hour.resets_at     string
response.response.rate_limits.seven_day.utilization   number
response.response.rate_limits.seven_day.resets_at     string
```

Codex's decoder keeps `result.rateLimits.planType` as `Account.Plan`. For `primary` and `secondary` it keeps all three fields, converting the duration to the window name and the Unix reset to an RFC3339 timestamp:

```text
result.rateLimits.primary|secondary.usedPercent        number
result.rateLimits.primary|secondary.windowDurationMins integer
result.rateLimits.primary|secondary.resetsAt           integer
```

`internal/engine/quota.go` persists only those plan, utilization, window-name and reset fields. `shifts` compares the plan, utilization and reset time. It has no representation for an absolute allowance, a multiplier, a promotion, or a provider-supplied reason.

## Claude

**Result: could not be determined for the account read.** Anthropic's [Holiday 2026 usage promotion](https://support.claude.com/en/articles/19096155-holiday-2026-usage-promotion) was running when this reading was taken. It says eligible accounts' use counts half as much toward the five-hour and weekly limits from 2026-12-21 11:00 PT to 2027-01-03 16:00 PT, and eligibility depends on the personal account or organization being created before the stated cutoff. The `get_usage` response contains no account-created or organization-created timestamp, so this account's eligibility cannot be established without naming the account or consulting another account surface. The result is therefore not direct evidence about an eligible account.

The public `@anthropic-ai/claude-agent-sdk` `0.3.348` declaration for Claude Code `2.1.348` provides a published client schema. `SDKControlGetUsageRequest` is `{subtype: 'get_usage', skip_behaviors?: boolean}`. `SDKControlGetUsageResponse` declares `session`, `subscription_type: string | null`, `rate_limits_available: boolean`, and `rate_limits` containing the five-hour, seven-day, per-model windows, `model_scoped`, and `extra_usage`. `SDKUsageReport` declares the `limits[]` rows separately. Neither declaration has a promotion flag, multiplier, absolute included allowance, or promotion expiry. [Agent SDK TypeScript reference](https://code.claude.com/docs/en/agent-sdk/typescript) and [npm package 0.3.348](https://www.npmjs.com/package/@anthropic-ai/claude-agent-sdk/v/0.3.348)

### Observed raw response

The response wrapper was `{type: string, response: object}`. The response object was `{request_id: string, subtype: string, response: object}`. The inner response had this complete field inventory. `object`, `array`, `string`, `number`, `integer`, `boolean` and `null` are types, and `?` means the SDK declares the field optional. A field marked `null (observed)` was null in this reading, not proven impossible in another state.

```text
session: object {
  model_usage: object, total_api_duration_ms: number,
  total_cost_usd: number, total_duration_ms: number,
  total_lines_added: number, total_lines_removed: number
}
subscription_type: string
rate_limits_available: boolean
rate_limits: object {
  five_hour|seven_day|seven_day_oauth_apps|seven_day_opus|seven_day_sonnet:
    object|null {limit_dollars: null (observed), locked_reason: null (observed),
      remaining_dollars: null (observed), resets_at: string,
      used_dollars: null (observed), utilization: number,
      utilization_precise: number}
  model_scoped: array {
    display_name: string, resets_at: string, utilization: number,
    utilization_precise: number
  }
  limits: array {
    group: string, is_active: boolean, kind: string, percent: number,
    percent_precise: number, resets_at: string, scope: object|null,
    scope_key: string, severity: string
  }
  limits[].scope: object|null {
    model: object|null {display_name: string, id: null (observed)},
    surface: null (observed)
  }
  seven_day_breakdown: object {
    as_of: string, rows: array {
      display_name: string, key: string, percent: number,
      percent_of_limit: number
    }, window_started_at: string
  }
  weekly_scoped_shares: array {
    allowance_percent_of_weekly: number, limit_index: number,
    used_percent_of_weekly: number
  }
  extra_usage: object {
    credits_can_pay: string, credits_ever_enabled: boolean, currency: string,
    daily: null (observed), decimal_places: number,
    disabled_reason: string, is_enabled: boolean, monthly_limit: null (observed),
    spend_limit_reached: boolean, used_credits: number,
    user_disabled: boolean, utilization: null (observed), weekly: null (observed)
  }
  meter: object {critical: number, show_from: number, warning: number}
  spend: object {
    auto_reload: null (observed), balance: null (observed),
    can_purchase_credits: boolean, can_toggle: boolean, cap: null (observed),
    disabled_reason: string, disclaimer: string, enabled: boolean,
    limit: null (observed), newest_in_app_pack: null (observed), percent: number,
    severity: string, spent: object {credits: null (observed),
      money: object {amount_minor: number, currency: string, exponent: number}},
    used: object {amount_minor: number, currency: string, exponent: number}
  }
  indicator: null (observed), member_dashboard_available: boolean,
  message_limit: null (observed), usage_credits_settings_path: null (observed),
  usage_scopes: null (observed)
  server-defined nullable keys, all null (observed): amber_cistern,
  amber_cistern_offer, amber_gauge, amber_ladder, brass_thimble,
  cedar_ember, cinder_cove, copper_kite, granite_teacup, harbor_lantern,
  iguana_necktie, juniper_tide, maple_sundial, nimbus_quill,
  omelette_promotional, pace, promo_credits, seven_day_cowork,
  starry_waterfall, tangelo, wattle_ember
}
behaviors: object {
  day|week: object {
    agents: array {name: string, pct: number},
    behaviors: array {count: number, key: string, pct: number},
    fix: object {keys: array, messages: array},
    mcp_servers: array {name: string, pct: number},
    models: array {name: string, pct: number}, plugins: array,
    recommendations: array {detail: string, key: string, pct: number,
      title: string}, request_count: number, session_count: number,
    skills: array {name: string, pct: number}
  }
  session_usage: object {bucket_ms: number, sessions: array {
    session_id: string, usage: array [integer, integer]
  }}
}
```

The SDK declarations cover the session totals, subscription type, availability flag, five-hour and seven-day windows, three named per-model windows, `model_scoped`, `extra_usage`, and `limits[]` row fields. They do not declare `indicator`, `scope_key`, the `scope.model.id` member, or the server-defined codename keys such as `omelette_promotional` and `promo_credits`. In the reading taken during the promotion, those codenames were null and no multiplier or absolute allowance appeared. That is evidence only about this account whose eligibility is unknown. If the account is later shown to be eligible, the same observation becomes direct evidence that `get_usage` does not mark this promotion.

If a future documented field states a temporary allowance, `quota.claude` should preserve that field with its expiry or reset boundary. `shifts` could compare the old and new effective allowance and announce an increase only when the provider says it is temporary. It should not infer that from an undocumented codename or from a missing field.

## Codex

**Result: no direct temporary-raise field was found in the published schema.** The current public schema describes windows, plan, credits, spend controls, reset credits, and an optional `rateLimitUpsell` JSON value. It does not define a multiplier, an absolute included-usage limit, a promotion flag, or a validity interval for a raise. The live response had `rateLimitUpsell: null` and no reset-credit rows.

### Observed raw response

The response was `{id: string, result: object}`. `result` returned this complete inventory:

```text
accountId: string (value omitted)
ordinaryUsageAllowed: boolean
rateLimitResetCredits: object {availableCount: integer, credits: array}
rateLimitUpsell: null (observed)
rateLimits: RateLimitSnapshot
rateLimitsByLimitId: object {<limit id>: RateLimitSnapshot}

RateLimitSnapshot: object {
  credits: object {balance: string, hasCredits: boolean, unlimited: boolean},
  individualLimit: null (observed), limitId: string,
  limitName: null (observed), normalModelSlug: null (observed),
  planType: string, primary: RateLimitWindow, secondary: RateLimitWindow,
  rateLimitReachedType: null (observed), spendControlReached: boolean
}
RateLimitWindow: object {
  resetsAt: integer, usedPercent: integer, windowDurationMins: integer
}
```

The published schema also allows nullable `rateLimitsByLimitId` buckets, nullable windows and nullable `RateLimitSnapshot` members. When reset-credit details are present, each `RateLimitResetCredit` has `id: string`, `grantedAt: integer`, `expiresAt: integer|null`, `resetType: string`, `status: string`, `title: string|null`, and `description: string|null`. [Codex `GetAccountRateLimitsResponse` schema](https://github.com/openai/codex/blob/main/codex-rs/app-server-protocol/schema/json/v2/GetAccountRateLimitsResponse.json) and [Codex app-server protocol](https://github.com/openai/codex/blob/main/codex-rs/app-server-protocol/src/protocol/v2/account.rs)

The schema says `rateLimitUpsell` is an optional backend-owned banner whose nested keys retain a backend `snake_case` contract. That is an eligibility or messaging surface, not a typed statement that the included window was doubled. `RateLimitResetCredit` records a granted reset credit; consuming it is different from raising the normal allowance. If Codex later documents a field containing the effective allowance and its expiry, the decoder should retain it alongside each bucket in `rateLimitsByLimitId`. `shifts` could then compare that effective allowance, keyed by limit id and window duration, and announce a temporary increase when the expiry is still in the future.

## Estimate if no provider field exists

The smallest estimate would require two new kinds of stored history. First, keep a history of quota readings instead of overwriting the single `Account` row per provider. Second, store provider token counts for each session and sum the sessions between two readings. For a stable window, the candidate metric is:

```text
estimated tokens per percentage point =
  session tokens between readings / (new used percent - old used percent)
```

An abrupt, sustained change in that metric could suggest a changed effective allowance. The estimate is disturbed by the owner's own use, model changes, prompt-cache weighting, server-side token accounting, concurrent sessions, rounding, and reset or plan changes. It would report a guess rather than a provider fact.

The recommendation is **not worth building now**. Reconsider only if a provider publishes no usable marker and the owner explicitly accepts a probabilistic notice plus the required quota-reading history, session-token capture, schema migration, and false-positive behavior.
