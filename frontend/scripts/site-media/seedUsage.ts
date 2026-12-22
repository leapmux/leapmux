import { execFileSync } from 'node:child_process'
import { existsSync } from 'node:fs'
import { join } from 'node:path'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'

// Proto enum ordinals from proto/leapmux/v1/usage.proto (pinned by enum_column_numbering_test.go).
const SOURCE_ORIGIN_LEAPMUX_LIVE = 1
const COST_SOURCE_UNPRICED = 5
const PRIMITIVE_ROLLING_WINDOW = 1
const PRIMITIVE_CREDIT_BALANCE = 2
const STATUS_ALLOWED = 1
const STATUS_ALLOWED_WARNING = 2
const PROVENANCE_PASSIVE_STREAM = 1
const SCAN_CONSENT_DECLINED = 3

// All 15 AgentProvider proto ordinals (matching enum_column_numbering_test.go).
const ALL_PROVIDER_ORDINALS = [
  1,
  2,
  4,
  6,
  8,
  10,
  13,
  14,
  15,
  16,
  24,
  27,
  28,
  30,
  31,
] as const

function sqlText(value: string): string {
  return `'${value.replaceAll('\'', '\'\'')}'`
}

function isoMillis(date: Date): string {
  return date.toISOString()
}

function isoHourBucket(date: Date): string {
  const truncated = new Date(Date.UTC(
    date.getUTCFullYear(),
    date.getUTCMonth(),
    date.getUTCDate(),
    date.getUTCHours(),
    0,
    0,
    0,
  ))
  return truncated.toISOString().replace('.000Z', 'Z')
}

interface RollupSpec {
  provider: number
  accountId: string
  modelId: string
  workingDir: string
  workspaceHint: string
  uncachedInput: number
  cacheRead: number
  cacheWrite: number
  output: number
  reasoning: number
  turns: number
  zeroCacheTurns: number
}

interface SeedWorkerTarget {
  dbPath: string
  role: 'local' | 'gpu'
  workingDir: string
  workspaceHint: string
}

function buildWorkerSeedSQL(target: SeedWorkerTarget, now: Date): string {
  const statements: string[] = ['BEGIN TRANSACTION;']
  const nowStr = sqlText(isoMillis(now))

  // Canonical accounts shared across Local and gpu-devbox so Limits demonstrates
  // cross-Worker deduplication cleanly.
  const accounts = [
    {
      id: 'acct-claude-acme',
      provider: AgentProvider.CLAUDE_CODE,
      identityKey: 'claude:org:acme:acct:dev',
      displayLabel: 'Acme Core',
      emailRedacted: 'd***@acme.dev',
      planTier: 'Max 5x',
      authMode: 'oauth',
      orgName: 'Acme',
    },
    {
      id: 'acct-opencode-core',
      provider: AgentProvider.OPENCODE,
      identityKey: 'opencode:workspace:core',
      displayLabel: 'Core Team',
      emailRedacted: 'd***@acme.dev',
      planTier: 'Team',
      authMode: 'oauth',
      orgName: 'Acme',
    },
  ]

  for (const acct of accounts) {
    statements.push(
      `INSERT INTO usage_accounts (id, agent_provider, identity_key, display_label, email_redacted, plan_tier, auth_mode, org_name, updated_at)
       VALUES (${sqlText(acct.id)}, ${acct.provider}, ${sqlText(acct.identityKey)}, ${sqlText(acct.displayLabel)}, ${sqlText(acct.emailRedacted)}, ${sqlText(acct.planTier)}, ${sqlText(acct.authMode)}, ${sqlText(acct.orgName)}, ${nowStr})
       ON CONFLICT (agent_provider, identity_key) DO UPDATE SET
         display_label = excluded.display_label,
         email_redacted = excluded.email_redacted,
         plan_tier = excluded.plan_tier,
         auth_mode = excluded.auth_mode,
         org_name = excluded.org_name,
         updated_at = excluded.updated_at;`,
    )
  }

  // Rolling quota windows + Codex credit balance.
  // Claude (5h 74%), Codex (5h 62%, populated by the live Codex turn), and
  // OpenCode (wk 54%) populate the 3 visible tightest meters in the Usage sidebar
  // section, plus secondary windows and Codex credits for the Quick Popover and Limits tab.
  const futureIso = (offsetSecs: number) => sqlText(isoMillis(new Date(now.getTime() + offsetSecs * 1000)))

  const quotas = [
    {
      provider: AgentProvider.CLAUDE_CODE,
      accountId: 'acct-claude-acme',
      bucketKey: 'five_hour',
      primitive: PRIMITIVE_ROLLING_WINDOW,
      label: '5-hour window',
      rateLimitType: 'five_hour',
      utilization: '0.74',
      remainingMicros: 'NULL',
      currency: '',
      status: STATUS_ALLOWED_WARNING,
      resetsAt: futureIso(1 * 3600 + 45 * 60),
      windowSecs: 5 * 3600,
    },
    {
      provider: AgentProvider.CLAUDE_CODE,
      accountId: 'acct-claude-acme',
      bucketKey: 'seven_day',
      primitive: PRIMITIVE_ROLLING_WINDOW,
      label: '7-day window',
      rateLimitType: 'seven_day',
      utilization: '0.41',
      remainingMicros: 'NULL',
      currency: '',
      status: STATUS_ALLOWED,
      resetsAt: futureIso(4 * 86400 + 6 * 3600),
      windowSecs: 7 * 86400,
    },
    {
      provider: AgentProvider.CODEX,
      accountId: '',
      bucketKey: 'primary:credits',
      primitive: PRIMITIVE_CREDIT_BALANCE,
      label: 'Credits',
      rateLimitType: '',
      utilization: 'NULL',
      remainingMicros: '18500000',
      currency: 'USD',
      status: STATUS_ALLOWED,
      resetsAt: 'NULL',
      windowSecs: 0,
    },
    {
      provider: AgentProvider.OPENCODE,
      accountId: 'acct-opencode-core',
      bucketKey: 'five_hour',
      primitive: PRIMITIVE_ROLLING_WINDOW,
      label: '5-hour window',
      rateLimitType: 'five_hour',
      utilization: '0.32',
      remainingMicros: 'NULL',
      currency: '',
      status: STATUS_ALLOWED,
      resetsAt: futureIso(2 * 3600 + 20 * 60),
      windowSecs: 5 * 3600,
    },
    {
      provider: AgentProvider.OPENCODE,
      accountId: 'acct-opencode-core',
      bucketKey: 'seven_day',
      primitive: PRIMITIVE_ROLLING_WINDOW,
      label: '7-day window',
      rateLimitType: 'seven_day',
      utilization: '0.54',
      remainingMicros: 'NULL',
      currency: '',
      status: STATUS_ALLOWED,
      resetsAt: futureIso(3 * 86400 + 2 * 3600),
      windowSecs: 7 * 86400,
    },
  ]

  for (const q of quotas) {
    statements.push(
      `INSERT INTO usage_quota_snapshots (
         agent_provider, account_id, bucket_key, primitive_kind, label, rate_limit_type,
         utilization, amount_used_micros, amount_limit_micros, amount_remaining_micros,
         amount_currency, status, resets_at, resets_on, is_using_overage, is_unlimited,
         source_provenance, window_duration_secs, banked_resets, observed_at
       )
       VALUES (
         ${q.provider}, ${sqlText(q.accountId)}, ${sqlText(q.bucketKey)}, ${q.primitive},
         ${sqlText(q.label)}, ${sqlText(q.rateLimitType)}, ${q.utilization}, 0, 0, ${q.remainingMicros},
         ${sqlText(q.currency)}, ${q.status}, ${q.resetsAt}, '', 0, 0,
         ${PROVENANCE_PASSIVE_STREAM}, ${q.windowSecs}, 0, ${nowStr}
       )
       ON CONFLICT (agent_provider, account_id, bucket_key) DO UPDATE SET
         label = excluded.label,
         utilization = excluded.utilization,
         amount_remaining_micros = excluded.amount_remaining_micros,
         status = excluded.status,
         resets_at = excluded.resets_at,
         observed_at = excluded.observed_at;`,
    )
  }

  // Mark the seeded providers fresh in usage_quota_refresh_state so opening Usage
  // serves the seeded quotas from the 5-minute cache instead of cold-polling local CLIs.
  for (const provider of [
    AgentProvider.CLAUDE_CODE,
    AgentProvider.CODEX,
    AgentProvider.OPENCODE,
    AgentProvider.ANTIGRAVITY_CLI,
  ]) {
    statements.push(
      `INSERT INTO usage_quota_refresh_state (agent_provider, last_fetched_at, retry_after, consecutive_failures, last_error, updated_at)
       VALUES (${provider}, ${nowStr}, NULL, 0, '', ${nowStr})
       ON CONFLICT (agent_provider) DO UPDATE SET
         last_fetched_at = excluded.last_fetched_at,
         retry_after = NULL,
         consecutive_failures = 0,
         last_error = '',
         updated_at = excluded.updated_at;`,
    )
  }

  // Mark all providers as explicitly decided (LeapMux Only) so the first-open
  // local CLI history scan consent banner does not crowd documentation screenshots.
  for (const provider of ALL_PROVIDER_ORDINALS) {
    statements.push(
      `INSERT INTO usage_provider_scan_prefs (agent_provider, consent, last_scanned_at, last_error, updated_at)
       VALUES (${provider}, ${SCAN_CONSENT_DECLINED}, NULL, '', ${nowStr})
       ON CONFLICT (agent_provider) DO UPDATE SET
         consent = excluded.consent,
         updated_at = excluded.updated_at;`,
    )
  }

  // Multi-day historical usage rollups (days 1..60 ago) so Overview's 30-day daily chart,
  // prior-period delta, model/worker breakdown, and 8-week activity heatmap look realistic.
  const insertRollup = (hourDate: Date, spec: RollupSpec) => {
    const bucket = isoHourBucket(hourDate)
    statements.push(
      `INSERT INTO usage_hourly_rollups (
         utc_hour_bucket, agent_provider, account_id, model_id, serving_model_id,
         working_dir, workspace_hint, source_origin, cost_source,
         uncached_input_tokens, cache_read_tokens, cache_write_tokens,
         non_reasoning_output_tokens, reasoning_tokens, cost_usd_micros,
         turn_count, subagent_tokens, overage_tokens, zero_cache_turns,
         credits_amount_micros, credits_unit
       )
       VALUES (
         ${sqlText(bucket)}, ${spec.provider}, ${sqlText(spec.accountId)}, ${sqlText(spec.modelId)}, ${sqlText(spec.modelId)},
         ${sqlText(spec.workingDir)}, ${sqlText(spec.workspaceHint)}, ${SOURCE_ORIGIN_LEAPMUX_LIVE}, ${COST_SOURCE_UNPRICED},
         ${spec.uncachedInput}, ${spec.cacheRead}, ${spec.cacheWrite},
         ${spec.output}, ${spec.reasoning}, 0,
         ${spec.turns}, 0, 0, ${spec.zeroCacheTurns}, 0, ''
       )
       ON CONFLICT (utc_hour_bucket, agent_provider, account_id, model_id, serving_model_id, working_dir, source_origin, cost_source)
       DO UPDATE SET
         uncached_input_tokens = usage_hourly_rollups.uncached_input_tokens + excluded.uncached_input_tokens,
         cache_read_tokens = usage_hourly_rollups.cache_read_tokens + excluded.cache_read_tokens,
         cache_write_tokens = usage_hourly_rollups.cache_write_tokens + excluded.cache_write_tokens,
         non_reasoning_output_tokens = usage_hourly_rollups.non_reasoning_output_tokens + excluded.non_reasoning_output_tokens,
         reasoning_tokens = usage_hourly_rollups.reasoning_tokens + excluded.reasoning_tokens,
         turn_count = usage_hourly_rollups.turn_count + excluded.turn_count,
         zero_cache_turns = usage_hourly_rollups.zero_cache_turns + excluded.zero_cache_turns;`,
    )
  }

  for (let daysAgo = 1; daysAgo <= 60; daysAgo++) {
    const dayDate = new Date(now.getTime() - daysAgo * 86400 * 1000)
    const dow = dayDate.getUTCDay() // 0 = Sun, 6 = Sat
    const isWeekend = dow === 0 || dow === 6
    // Skip a few days so the 30-day chart and 8-week heatmap have natural breathing room.
    if (dow === 0 && daysAgo % 14 === 0)
      continue
    if (target.role === 'gpu' && (isWeekend || daysAgo % 3 === 0))
      continue

    // Deterministic daily intensity wave (modestly higher in the recent 30 days for realistic period delta).
    const recentBoost = daysAgo <= 30
      ? 1.14
      : 0.96
    const wave = 0.72 + 0.55 * Math.abs(Math.sin(daysAgo * 0.73 + (target.role === 'gpu'
      ? 1.4
      : 0.2)))
    const scale = (isWeekend ? 0.32 : 1.0) * recentBoost * wave

    const atHour = (hourUtc: number) => new Date(Date.UTC(
      dayDate.getUTCFullYear(),
      dayDate.getUTCMonth(),
      dayDate.getUTCDate(),
      hourUtc,
      15,
      0,
      0,
    ))

    if (target.role === 'local') {
      // Claude Code (Sonnet on most days, Opus on heavier architecture days).
      // Heavy multi-agent coding workflows routinely exceed 1B+ tokens/day (~90%+ cache reads).
      const useOpus = !isWeekend && daysAgo % 4 === 1
      insertRollup(atHour(10), {
        provider: AgentProvider.CLAUDE_CODE,
        accountId: 'acct-claude-acme',
        modelId: useOpus ? 'claude-opus-4-6' : 'claude-sonnet-4-6',
        workingDir: target.workingDir,
        workspaceHint: target.workspaceHint,
        uncachedInput: Math.round(7_400_000 * scale),
        cacheRead: Math.round(445_000_000 * scale),
        cacheWrite: Math.round(28_000_000 * scale),
        output: Math.round(5_200_000 * scale),
        reasoning: useOpus
          ? Math.round(4_400_000 * scale)
          : Math.round(1_800_000 * scale),
        turns: Math.max(12, Math.round(185 * scale)),
        zeroCacheTurns: 0,
      })

      // Codex (gpt-5.4-codex).
      insertRollup(atHour(14), {
        provider: AgentProvider.CODEX,
        accountId: '',
        modelId: 'gpt-5.4-codex',
        workingDir: target.workingDir,
        workspaceHint: target.workspaceHint,
        uncachedInput: Math.round(8_600_000 * scale),
        cacheRead: Math.round(320_000_000 * scale),
        cacheWrite: 0,
        output: Math.round(3_800_000 * scale),
        reasoning: Math.round(5_600_000 * scale),
        turns: Math.max(10, Math.round(138 * scale)),
        zeroCacheTurns: 0,
      })

      // OpenCode on weekdays (claude-sonnet-4-6).
      if (!isWeekend && daysAgo % 2 === 0) {
        insertRollup(atHour(16), {
          provider: AgentProvider.OPENCODE,
          accountId: 'acct-opencode-core',
          modelId: 'claude-sonnet-4-6',
          workingDir: target.workingDir,
          workspaceHint: target.workspaceHint,
          uncachedInput: Math.round(3_800_000 * scale),
          cacheRead: Math.round(205_000_000 * scale),
          cacheWrite: Math.round(12_500_000 * scale),
          output: Math.round(2_400_000 * scale),
          reasoning: Math.round(950_000 * scale),
          turns: Math.max(8, Math.round(88 * scale)),
          zeroCacheTurns: 0,
        })
      }

      // Antigravity CLI (gemini-2.5-pro) on alternating days.
      if (daysAgo % 3 !== 2) {
        insertRollup(atHour(19), {
          provider: AgentProvider.ANTIGRAVITY_CLI,
          accountId: '',
          modelId: 'gemini-2.5-pro',
          workingDir: target.workingDir,
          workspaceHint: target.workspaceHint,
          uncachedInput: Math.round(4_100_000 * scale),
          cacheRead: Math.round(155_000_000 * scale),
          cacheWrite: 0,
          output: Math.round(2_100_000 * scale),
          reasoning: Math.round(2_800_000 * scale),
          turns: Math.max(6, Math.round(68 * scale)),
          zeroCacheTurns: 0,
        })
      }
    }
    else {
      // gpu-devbox remote Worker runs heavier Claude Opus and Codex training/eval turns.
      insertRollup(atHour(13), {
        provider: AgentProvider.CLAUDE_CODE,
        accountId: 'acct-claude-acme',
        modelId: 'claude-opus-4-6',
        workingDir: target.workingDir,
        workspaceHint: target.workspaceHint,
        uncachedInput: Math.round(4_600_000 * scale),
        cacheRead: Math.round(255_000_000 * scale),
        cacheWrite: Math.round(15_000_000 * scale),
        output: Math.round(3_100_000 * scale),
        reasoning: Math.round(3_400_000 * scale),
        turns: Math.max(8, Math.round(98 * scale)),
        zeroCacheTurns: 0,
      })
      insertRollup(atHour(17), {
        provider: AgentProvider.OPENCODE,
        accountId: 'acct-opencode-core',
        modelId: 'gpt-5.4-codex',
        workingDir: target.workingDir,
        workspaceHint: target.workspaceHint,
        uncachedInput: Math.round(3_900_000 * scale),
        cacheRead: Math.round(165_000_000 * scale),
        cacheWrite: 0,
        output: Math.round(2_000_000 * scale),
        reasoning: Math.round(2_900_000 * scale),
        turns: Math.max(6, Math.round(72 * scale)),
        zeroCacheTurns: 0,
      })
    }
  }

  // Seed a few recent multi-turn sessions in usage_events on the Local Worker so
  // the Sessions tab shows a realistic multi-provider list below today's live turns.
  if (target.role === 'local') {
    const pastSessions = [
      {
        sessionId: 'oauth-pkce-audit',
        provider: AgentProvider.CLAUDE_CODE,
        accountId: 'acct-claude-acme',
        modelId: 'claude-opus-4-6',
        hoursAgo: 18,
        turns: [
          {
            uncached: 42_000,
            cacheRead: 1_240_000,
            cacheWrite: 118_000,
            output: 18_400,
            reasoning: 12_800,
            latency: 4120,
          },
          {
            uncached: 31_000,
            cacheRead: 1_680_000,
            cacheWrite: 64_000,
            output: 24_100,
            reasoning: 16_200,
            latency: 4680,
          },
          {
            uncached: 26_000,
            cacheRead: 1_920_000,
            cacheWrite: 48_000,
            output: 19_600,
            reasoning: 11_400,
            latency: 3940,
          },
        ],
      },
      {
        sessionId: 'sqlite-wal-migration',
        provider: AgentProvider.OPENCODE,
        accountId: 'acct-opencode-core',
        modelId: 'claude-sonnet-4-6',
        hoursAgo: 26,
        turns: [
          {
            uncached: 36_000,
            cacheRead: 980_000,
            cacheWrite: 84_000,
            output: 14_200,
            reasoning: 5_400,
            latency: 2940,
          },
          {
            uncached: 28_000,
            cacheRead: 1_310_000,
            cacheWrite: 42_000,
            output: 16_800,
            reasoning: 6_100,
            latency: 2410,
          },
        ],
      },
      {
        sessionId: 'webhook-nonce-check',
        provider: AgentProvider.CODEX,
        accountId: '',
        modelId: 'gpt-5.4-codex',
        hoursAgo: 42,
        turns: [
          {
            uncached: 54_000,
            cacheRead: 1_450_000,
            cacheWrite: 0,
            output: 15_600,
            reasoning: 26_400,
            latency: 3890,
          },
          {
            uncached: 38_000,
            cacheRead: 1_840_000,
            cacheWrite: 0,
            output: 19_200,
            reasoning: 29_800,
            latency: 4210,
          },
        ],
      },
    ]

    for (const sess of pastSessions) {
      for (const [idx, turn] of sess.turns.entries()) {
        const occurredAt = new Date(now.getTime() - (sess.hoursAgo * 3600 - idx * 180) * 1000)
        const id = `${sess.sessionId}-t${idx + 1}`
        const accountExpr = sess.accountId
          ? sqlText(sess.accountId)
          : 'NULL'
        statements.push(
          `INSERT INTO usage_events (
             id, agent_provider, dedup_key, source_origin, agent_id, agent_session_id,
             parent_session_id, subagent_role, account_id, model_id, serving_model_id,
             working_dir, workspace_hint, occurred_at,
             uncached_input_tokens, cache_read_tokens, cache_write_tokens,
             non_reasoning_output_tokens, reasoning_tokens,
             cost_usd_micros, cost_source, credits_amount_micros, credits_unit,
             latency_ms, ttft_ms, is_overage
           )
           VALUES (
             ${sqlText(id)}, ${sess.provider}, ${sqlText(id)}, ${SOURCE_ORIGIN_LEAPMUX_LIVE},
             '', ${sqlText(sess.sessionId)}, '', '', ${accountExpr},
             ${sqlText(sess.modelId)}, ${sqlText(sess.modelId)},
             ${sqlText(target.workingDir)}, ${sqlText(target.workspaceHint)}, ${sqlText(isoMillis(occurredAt))},
             ${turn.uncached}, ${turn.cacheRead}, ${turn.cacheWrite},
             ${turn.output}, ${turn.reasoning},
             0, ${COST_SOURCE_UNPRICED}, 0, '',
             ${turn.latency}, 420, 0
           )
           ON CONFLICT (agent_provider, dedup_key) DO NOTHING;`,
        )
      }
    }
  }

  statements.push('COMMIT;')
  return statements.join('\n')
}

export function seedSiteMediaUsageData(options: {
  localDataDir: string
  gpuDataDir: string
  localRepoDir: string
  gpuRepoDir: string
}): void {
  const now = new Date()
  const targets: SeedWorkerTarget[] = [
    {
      dbPath: join(options.localDataDir, 'worker', 'worker.db'),
      role: 'local',
      workingDir: options.localRepoDir,
      workspaceHint: 'payments-api',
    },
    {
      dbPath: join(options.gpuDataDir, 'worker.db'),
      role: 'gpu',
      workingDir: options.gpuRepoDir,
      workspaceHint: 'ml-service',
    },
  ]

  for (const target of targets) {
    if (!existsSync(target.dbPath)) {
      throw new Error(`Expected Worker SQLite database before seeding site media usage: ${target.dbPath}`)
    }
    const sql = buildWorkerSeedSQL(target, now)
    execFileSync('sqlite3', ['-cmd', '.timeout 5000', target.dbPath], {
      input: sql,
      encoding: 'utf8',
    })
  }
}
