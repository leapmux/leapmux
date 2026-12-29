import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import {
  QueryUsageOverviewResponseSchema,
  UsageCostSource,
  UsageHourlyBucketSchema,
  UsageSessionSummarySchema,
  UsageSourceOrigin,
  UsageTokenBucketsSchema,
} from '~/generated/proto/leapmux/v1/usage_pb'
import { mergeUsageOverviews } from '~/lib/usageAggregation'
import {
  exportUsageOverviewToCsv,
  exportUsageSessionsToCsv,
  exportUsageToJson,
  formatCsv,
  formatCsvCell,
  neutralizeCsvFormula,
} from '~/lib/usageExport'

/** Require the column of the folder in the header line. `workspace` is the word for a group of tabs. */
function expectFolderColumn(csv: string) {
  const columns = csv.split('\r\n', 1)[0]!.split(',')
  expect(columns).toContain('folder')
  expect(columns).not.toContain('workspace')
}

describe('neutralizeCsvFormula and formatCsvCell', () => {
  it('prefixes spreadsheet formula starters =, +, -, and @ with a single quote', () => {
    expect(neutralizeCsvFormula('=CMD("calc")')).toBe('\'=CMD("calc")')
    expect(neutralizeCsvFormula('+1+2')).toBe('\'+1+2')
    expect(neutralizeCsvFormula('-2')).toBe('\'-2')
    expect(neutralizeCsvFormula('@SUM(A1:A2)')).toBe('\'@SUM(A1:A2)')
    expect(neutralizeCsvFormula('normal text')).toBe('normal text')
  })

  it('escapes commas, double quotes, and newlines per RFC 4180 after formula neutralization', () => {
    expect(formatCsvCell('hello, world')).toBe('"hello, world"')
    expect(formatCsvCell('say "hi"')).toBe('"say ""hi"""')
    expect(formatCsvCell('line1\nline2')).toBe('"line1\nline2"')
    expect(formatCsvCell('=CMD("calc")')).toBe('"\'=CMD(""calc"")"')
    expect(formatCsvCell(null)).toBe('')
    expect(formatCsvCell(undefined)).toBe('')
    expect(formatCsvCell(42n)).toBe('42')
  })

  it('joins headers and rows with CRLF endings', () => {
    const csv = formatCsv(['name', 'formula', 'notes'], [
      ['Alice, Bob', '=SUM(A1)', 'Line 1\nLine 2'],
      ['Charlie', '+1', 'She said "ok"'],
      ['Dana', '-2', '@SUM(B1)'],
    ])
    expect(csv).toBe(
      'name,formula,notes\r\n'
      + '"Alice, Bob",\'=SUM(A1),"Line 1\nLine 2"\r\n'
      + 'Charlie,\'+1,"She said ""ok"""\r\n'
      + 'Dana,\'-2,\'@SUM(B1)\r\n',
    )
  })
})

describe('exportUsageOverviewToCsv', () => {
  it('exports merged overview rows with formula-safe fields and optional PII redaction', () => {
    const overview = mergeUsageOverviews([
      {
        workerId: 'w-1',
        workerName: '=imac',
        online: true,
        response: create(QueryUsageOverviewResponseSchema, {
          buckets: [
            create(UsageHourlyBucketSchema, {
              utcHourBucket: '2026-12-21T12:00:00Z',
              agentProvider: AgentProvider.CLAUDE_CODE,
              accountId: 'acc-1',
              modelId: 'claude-opus-4-6',
              workspaceHint: '@my-org, "prod"\nrepo',
              sourceOrigin: UsageSourceOrigin.LEAPMUX_LIVE,
              tokens: create(UsageTokenBucketsSchema, {
                uncachedInputTokens: 100n,
                cacheReadTokens: 200n,
                cacheWriteTokens: 50n,
                nonReasoningOutputTokens: 25n,
                reasoningTokens: 10n,
              }),
              totalTokens: 385n,
              pricedTokens: 385n,
              costUsdMicros: 1_500_000n,
              costSource: UsageCostSource.CATALOG_ESTIMATE,
              turnCount: 3n,
              subagentTokens: 0n,
              overageTokens: 120n,
              zeroCacheTurns: 0n,
              cacheSavingsUsdMicros: 500_000n,
              creditsAmountMicros: 0n,
              creditsUnit: '',
            }),
          ],
        }),
      },
    ])

    const csv = exportUsageOverviewToCsv(overview)
    expect(csv.endsWith('\r\n')).toBe(true)
    expect(csv).toContain('\'=imac')
    expect(csv).toContain('"\'@my-org, ""prod""\nrepo"')
    expect(csv).toContain('1.500000')
    expect(csv).toContain('catalog_estimate')
    expect(csv).toContain(',overage_tokens,')
    expect(csv).toContain(',120,0\r\n')
    expectFolderColumn(csv)

    const redacted = exportUsageOverviewToCsv(overview, { redactPii: true })
    expect(redacted).not.toContain('@my-org')
    expect(redacted).toContain('[redacted]')
  })
})

describe('exportUsageSessionsToCsv and exportUsageToJson', () => {
  it('exports session summaries to RFC 4180 CSV and serializes BigInts cleanly in JSON', () => {
    const session = create(UsageSessionSummarySchema, {
      agentSessionId: 'sess-1',
      agentId: 'ag-1',
      agentProvider: AgentProvider.ANTIGRAVITY_CLI,
      sourceOrigin: UsageSourceOrigin.LEAPMUX_LIVE,
      title: '-2 dangerous title, "quoted"',
      primaryModelId: 'gemini-4-neon',
      primaryModelEfforts: ['high', 'low'],
      workspaceHint: 'core-app',
      isLiveTab: true,
      turnCount: 4n,
      subagentCount: 1n,
      tokens: create(UsageTokenBucketsSchema, {
        uncachedInputTokens: 500n,
        cacheReadTokens: 1000n,
        cacheWriteTokens: 0n,
        nonReasoningOutputTokens: 250n,
        reasoningTokens: 50n,
      }),
      costUsdMicros: 750_000n,
      costSource: UsageCostSource.PROVIDER_REPORTED,
      overageTokens: 450n,
      firstOccurredAt: '2026-12-21T10:00:00Z',
      lastOccurredAt: '2026-12-21T10:30:00Z',
    })

    const csv = exportUsageSessionsToCsv([
      { workerId: 'w-1', workerName: 'imac', session },
    ])
    expect(csv).toContain('"\'-2 dangerous title, ""quoted"""')
    expect(csv).toContain('0.750000')
    expect(csv).toContain('gemini-4-neon,"high, low"')
    expect(csv).toContain(',overage_tokens,')
    expect(csv).toContain(',50,450,0.750000,')
    expectFolderColumn(csv)

    const json = exportUsageToJson({
      totalTokens: 1800n,
      hugeTokens: 9007199254740995n,
      filter: { scope: 'all', label: '=SUM(1,2)' },
    })
    const parsed = JSON.parse(json) as {
      totalTokens: number
      hugeTokens: string
      filter: { scope: string, label: string }
    }
    expect(parsed.totalTokens).toBe(1800)
    expect(parsed.hugeTokens).toBe('9007199254740995')
    expect(parsed.filter).toEqual({ scope: 'all', label: '=SUM(1,2)' })
  })

  it('redacts workspace hints and handles empty or unpriced session exports cleanly', () => {
    const emptyCsv = exportUsageSessionsToCsv([])
    expect(emptyCsv.endsWith('\r\n')).toBe(true)
    expect(emptyCsv.trimEnd().split('\r\n')).toHaveLength(1)

    const unpricedSession = create(UsageSessionSummarySchema, {
      agentSessionId: 'sess-unpriced',
      agentProvider: AgentProvider.CLAUDE_CODE,
      sourceOrigin: UsageSourceOrigin.NATIVE_SCAN,
      title: 'Private Repo Task',
      primaryModelId: 'custom-unpriced-model',
      workspaceHint: '/Users/alice/secret-client',
      isLiveTab: false,
      turnCount: 1n,
      costUsdMicros: 0n,
      costSource: UsageCostSource.UNPRICED,
    })

    const redacted = exportUsageSessionsToCsv([
      { workerId: 'w-1', workerName: 'imac', session: unpricedSession },
    ], { redactPii: true })
    expect(redacted).not.toContain('secret-client')
    expect(redacted).toContain('[redacted]')
    expect(redacted).toContain(',,unpriced,')
  })

  it('neutralizes leading whitespace/control formula prefixes and redacts PII in JSON exports', () => {
    // ALTITUDE-8: leading spaces, tabs, CR, and LF before formula prefixes or bare leading tab/CR.
    expect(neutralizeCsvFormula('  =CMD()')).toBe('\'  =CMD()')
    expect(neutralizeCsvFormula('\t+1')).toBe('\'\t+1')
    expect(neutralizeCsvFormula('\r-2')).toBe('\'\r-2')
    expect(neutralizeCsvFormula('\n@SUM(A1)')).toBe('\'\n@SUM(A1)')
    expect(neutralizeCsvFormula('\tplain')).toBe('\'\tplain')

    // SCAN-25: exportUsageToJson redacts account, workspace, and session PII without mutating input.
    const original = {
      redactPii: true,
      overview: {
        accounts: [
          {
            displayLabel: 'Alice Work',
            emailRedacted: 'a***@example.com',
            effectiveIdentityKey: 'claude:org_1:acct_1',
            identityKeys: ['claude:org_1:acct_1'],
            accountIds: ['acc-1'],
            orgName: 'Secret Corp',
          },
        ],
        byWorkspace: [
          {
            key: 'secret-repo',
            filterValue: 'secret-repo',
            label: 'secret-repo',
            totalTokens: 100n,
          },
          {
            key: 'Unassigned',
            filterValue: '',
            label: 'Unassigned',
            isUnassigned: true,
            totalTokens: 50n,
          },
        ],
      },
      sessions: [
        {
          workerId: 'w-1',
          session: {
            agentSessionId: 'sess-secret-1',
            title: 'Fix payroll bug',
            workingDir: '/Users/alice/payroll',
            workspaceHint: 'payroll',
          },
        },
      ],
    }

    const json = exportUsageToJson(original, { redactPii: true })
    expect(json).not.toContain('Alice Work')
    expect(json).not.toContain('a***@example.com')
    expect(json).not.toContain('Secret Corp')
    expect(json).not.toContain('secret-repo')
    expect(json).not.toContain('payroll')
    expect(json).not.toContain('sess-secret-1')
    expect(json).toContain('[redacted folder]')
    expect(json).toContain('Unassigned')
    // Original object remains unmutated.
    expect(original.sessions[0]?.session.title).toBe('Fix payroll bug')
  })
})
