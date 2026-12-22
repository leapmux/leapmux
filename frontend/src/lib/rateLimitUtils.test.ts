import type { RateLimitInfo } from '~/models/agentSession'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { RATE_LIMIT_TYPE } from '~/generated/contracts/session-info'
import {
  formatCountdown,
  formatRateLimitMessage,
  formatRateLimitSummary,
  getResetsAt,
  pickUrgentRateLimit,
  rateLimitPopoverLabel,
  rateLimitStatusLabel,
  rateLimitSummaryParts,
  rateLimitTypeLabel,
} from './rateLimitUtils'

/** Unix seconds `secs` in the future, for a deterministically-positive countdown. */
const future = (secs: number): number => Math.floor(Date.now() / 1000) + secs

describe('rateLimitSummaryParts', () => {
  it.each<[RateLimitInfo, string[]]>([
    [{}, []],
    [
      { status: 'allowed', utilization: 0 },
      ['Allowed', '0% used'],
    ],
    [
      { status: 'allowed_warning', utilization: 0.805 },
      ['Warning', '81% used'],
    ],
    [
      { status: 'rejected', utilization: 1 },
      ['Exceeded'],
    ],
    [
      { status: 'allowed', isUsingOverage: true, resetsOn: '2026-11-25' },
      ['Allowed', 'overage'],
    ],
    [
      { status: '', resetsOn: '2026-11-25' },
      ['resets on 2026-11-25'],
    ],
    [
      { status: '', resetsOn: '2026-02-29' },
      [],
    ],
    [
      { resetsAt: 0, resetsOn: '2026-11-25' },
      [],
    ],
    [
      { resetsAt: 4_000_000_000 },
      [],
    ],
    // A spend window states its amounts instead of the used percent.
    [
      {
        status: 'allowed',
        utilization: 0.248,
        amountUsed: 12.4,
        amountLimit: 50,
        amountCurrency: 'USD',
      },
      ['Allowed', '$12.40 of $50.00 spent'],
    ],
    [
      {
        status: 'exceeded',
        amountUsed: 0,
        amountLimit: 0,
        amountCurrency: 'USD',
      },
      ['Exceeded', '$0.00 of $0.00 spent'],
    ],
    // A window without all three amount fields keeps the used percent.
    [
      {
        status: 'allowed',
        utilization: 0.25,
        amountUsed: 12.5,
        amountLimit: 50,
      },
      ['Allowed', '25% used'],
    ],
    // A unit that is not a well-formed currency code stays after each number.
    [
      {
        status: 'allowed',
        utilization: 0.5,
        amountUsed: 1,
        amountLimit: 2,
        amountCurrency: 'credits',
      },
      ['Allowed', '1 credits of 2 credits spent'],
    ],
  ])('builds static parts for %j', (info, expected) => {
    expect(rateLimitSummaryParts(info)).toEqual(expected)
  })
})

describe('calendar quota resets', () => {
  it('shows the native label and calendar date without a countdown', () => {
    const info = {
      label: 'Native Probe Plan — Credits',
      status: 'allowed',
      utilization: 0.255,
      resetsOn: '2026-11-25',
    }
    expect(formatRateLimitSummary(info)).toBe('Allowed, 26% used, resets on 2026-11-25')
    expect(formatRateLimitMessage(info)).toBe('Native Probe Plan — Credits: 26% used — resets on 2026-11-25')
  })

  it.each(['2000-02-29', '2024-02-29', '2026-11-25'])('retains the valid calendar date %s', (resetsOn) => {
    const info = { resetsOn, status: '' }
    expect(formatRateLimitSummary(info)).toBe(`resets on ${resetsOn}`)
  })

  it.each([
    '',
    '1900-02-29',
    '2026-02-29',
    '2026-04-31',
    '2026-00-01',
    '2026-01-00',
    '2026-13-01',
    ' 2026-11-25',
    '2026-11-25T00:00:00Z',
    '0000-01-01',
  ])('omits the invalid calendar date %s', (resetsOn) => {
    const info = { resetsOn, status: '' }
    expect(formatRateLimitSummary(info)).toBe('Unknown')
  })

  it('prefers a reset instant and keeps the normal reset separate from overage', () => {
    const info = {
      status: 'allowed',
      resetsOn: '2026-11-25',
      resetsAt: future(3600),
    }
    expect(formatRateLimitSummary(info)).toContain('resets in')
    expect(formatRateLimitSummary(info)).not.toContain('resets on')
    expect(formatRateLimitSummary({ ...info, resetsAt: 0 })).not.toContain('resets on')
    expect(formatRateLimitSummary({ ...info, isUsingOverage: true })).toBe('Allowed, overage')
  })
})

describe('rateLimitStatusLabel', () => {
  it.each([
    ['allowed', 'Allowed'],
    ['allowed_warning', 'Warning'],
    ['exceeded', 'Exceeded'],
    ['rejected', 'Exceeded'],
    ['toString', 'Exceeded'],
    ['constructor', 'Exceeded'],
    ['', undefined],
    [undefined, undefined],
  ])('labels status %s', (status, expected) => {
    expect(rateLimitStatusLabel(status)).toBe(expected)
  })
})

const UNKNOWN_TYPE_PREFIX_RE = /^Rate limit \(unknown_type\):/

describe('rateLimitTypeLabel', () => {
  it.each([
    [RATE_LIMIT_TYPE.FiveHour, '5-hour'],
    [RATE_LIMIT_TYPE.SevenDay, '7-day'],
    [RATE_LIMIT_TYPE.OneMonth, 'Monthly'],
  ])('labels the standard type %s', (rateLimitType, label) => {
    expect(rateLimitTypeLabel(rateLimitType)).toBe(label)
  })

  it.each([undefined, '', '3_month', 'toString'])('returns undefined for the type %s, which is not standard', (rateLimitType) => {
    expect(rateLimitTypeLabel(rateLimitType)).toBeUndefined()
  })
})

describe('rateLimitPopoverLabel', () => {
  it.each([
    [RATE_LIMIT_TYPE.FiveHour, '5-hour rate limit'],
    [RATE_LIMIT_TYPE.SevenDay, '7-day rate limit'],
    [RATE_LIMIT_TYPE.OneMonth, 'Monthly rate limit'],
  ])('labels the standard type %s', (rateLimitType, label) => {
    expect(rateLimitPopoverLabel(rateLimitType)).toBe(label)
  })

  it.each([
    undefined,
    '',
    '3_month',
    'constructor',
  ])('returns undefined for the type %s, which is not standard', (rateLimitType) => {
    expect(rateLimitPopoverLabel(rateLimitType)).toBeUndefined()
  })
})

describe('formatCountdown', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2025-06-01T00:00:00Z'))
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('returns null when remaining time is zero or negative', () => {
    const past = Math.floor(Date.now() / 1000) - 100
    expect(formatCountdown(past)).toBeNull()
  })

  it('returns null when remaining time is exactly now', () => {
    const now = Math.floor(Date.now() / 1000)
    expect(formatCountdown(now)).toBeNull()
  })

  it('formats hours and minutes when days is 0', () => {
    const nowSec = Math.floor(Date.now() / 1000)
    // 3 hours and 25 minutes from now
    const resetsAt = nowSec + 3 * 3600 + 25 * 60
    expect(formatCountdown(resetsAt)).toBe('3:25')
  })

  it('pads minutes to two digits', () => {
    const nowSec = Math.floor(Date.now() / 1000)
    // 1 hour and 5 minutes from now
    const resetsAt = nowSec + 3600 + 5 * 60
    expect(formatCountdown(resetsAt)).toBe('1:05')
  })

  it('formats days, hours, and minutes when days > 0', () => {
    const nowSec = Math.floor(Date.now() / 1000)
    // 2 days, 5 hours, 30 minutes from now
    const resetsAt = nowSec + 2 * 86400 + 5 * 3600 + 30 * 60
    expect(formatCountdown(resetsAt)).toBe('2:05:30')
  })

  it('shows 0:xx for less than an hour', () => {
    const nowSec = Math.floor(Date.now() / 1000)
    const resetsAt = nowSec + 45 * 60
    expect(formatCountdown(resetsAt)).toBe('0:45')
  })
})

describe('getResetsAt', () => {
  it('returns resetsAt when not using overage', () => {
    const info: RateLimitInfo = { resetsAt: 12345, overageResetsAt: 99999, isUsingOverage: false }
    expect(getResetsAt(info)).toBe(12345)
  })

  it('returns overageResetsAt when using overage', () => {
    const info: RateLimitInfo = { resetsAt: 12345, overageResetsAt: 99999, isUsingOverage: true }
    expect(getResetsAt(info)).toBe(99999)
  })

  it('returns undefined when resetsAt not set', () => {
    const info: RateLimitInfo = {}
    expect(getResetsAt(info)).toBeUndefined()
  })
})

describe('pickUrgentRateLimit', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2025-06-01T00:00:00Z'))
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('returns null when no rate limits exist', () => {
    expect(pickUrgentRateLimit({})).toBeNull()
  })

  it('orders an epoch-zero reset before a future reset of equal severity', () => {
    const picked = pickUrgentRateLimit({
      future: {
        status: 'allowed_warning',
        resetsAt: future(3600),
        rateLimitType: 'seven_day',
      },
      epoch: { status: 'allowed_warning', resetsAt: 0, rateLimitType: 'five_hour' },
    })
    expect(picked?.info.rateLimitType).toBe('five_hour')
    expect(picked?.countdown).toBeNull()
  })

  it('returns null when every tier is allowed', () => {
    expect(pickUrgentRateLimit({
      five_hour: {
        status: 'allowed',
        utilization: 0.2,
        resetsAt: future(3600),
      },
    })).toBeNull()
  })

  it('picks a warning rate limit', () => {
    const resetsAt = Math.floor(Date.now() / 1000) + 3600
    const rateLimits: Record<string, RateLimitInfo> = {
      five_hour: { status: 'allowed_warning', resetsAt, rateLimitType: 'five_hour' },
    }
    const result = pickUrgentRateLimit(rateLimits)
    expect(result).not.toBeNull()
    expect(result!.info.rateLimitType).toBe('five_hour')
    expect(result!.countdown).toBe('1:00')
  })

  it('prefers an exceeded tier over a warning tier', () => {
    const picked = pickUrgentRateLimit({
      seven_day: {
        status: 'allowed_warning',
        rateLimitType: 'seven_day',
        resetsAt: future(3600),
      },
      five_hour: {
        status: 'exceeded',
        rateLimitType: 'five_hour',
        resetsAt: future(7200),
      },
    })
    expect(picked?.info.rateLimitType).toBe('five_hour')
  })

  it('prefers exceeded over warning (exceeded in the later-declared tier)', () => {
    const nowSec = Math.floor(Date.now() / 1000)
    const rateLimits: Record<string, RateLimitInfo> = {
      five_hour: { status: 'allowed_warning', resetsAt: nowSec + 1800, rateLimitType: 'five_hour' },
      seven_day: { status: 'exceeded', resetsAt: nowSec + 7200, rateLimitType: 'seven_day' },
    }
    const result = pickUrgentRateLimit(rateLimits)
    expect(result).not.toBeNull()
    expect(result!.info.rateLimitType).toBe('seven_day')
  })

  it('among equal severity, prefers the sooner reset', () => {
    const picked = pickUrgentRateLimit({
      a: {
        status: 'allowed_warning',
        rateLimitType: 'a',
        resetsAt: future(7200),
      },
      b: {
        status: 'allowed_warning',
        rateLimitType: 'b',
        resetsAt: future(600),
      },
    })
    expect(picked?.info.rateLimitType).toBe('b')
  })

  it('picks the one with least remaining time when same severity (sooner in the earlier-declared tier)', () => {
    const nowSec = Math.floor(Date.now() / 1000)
    const rateLimits: Record<string, RateLimitInfo> = {
      five_hour: { status: 'allowed_warning', resetsAt: nowSec + 1800, rateLimitType: 'five_hour' },
      seven_day: { status: 'allowed_warning', resetsAt: nowSec + 7200, rateLimitType: 'seven_day' },
    }
    const result = pickUrgentRateLimit(rateLimits)
    expect(result).not.toBeNull()
    expect(result!.info.rateLimitType).toBe('five_hour')
  })

  it('uses overageResetsAt for its countdown when isUsingOverage is true', () => {
    const nowSec = Math.floor(Date.now() / 1000)
    const rateLimits: Record<string, RateLimitInfo> = {
      five_hour: {
        status: 'exceeded',
        resetsAt: nowSec - 100,
        overageResetsAt: nowSec + 3600,
        isUsingOverage: true,
        rateLimitType: 'five_hour',
      },
    }
    const result = pickUrgentRateLimit(rateLimits)
    expect(result).not.toBeNull()
    expect(result!.countdown).toBe('1:00')
  })

  it('treats a Claude "rejected" status as a blocked (highest-severity) tier', () => {
    const picked = pickUrgentRateLimit({
      seven_day: {
        status: 'rejected',
        rateLimitType: 'seven_day',
        resetsAt: future(3600),
      },
    })
    expect(picked?.info.rateLimitType).toBe('seven_day')
  })

  it('keeps a non-window account block urgent without a reset timer', () => {
    const picked = pickUrgentRateLimit({
      account_block: { status: 'exceeded', rateLimitType: 'workspace_owner_credits_depleted' },
    })

    expect(picked?.info.rateLimitType).toBe('workspace_owner_credits_depleted')
    expect(picked?.countdown).toBeNull()
  })
})

describe('formatRateLimitMessage', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2025-06-01T00:00:00Z'))
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('returns generic message for empty info', () => {
    expect(formatRateLimitMessage({})).toBe('Rate limit update')
  })

  it('includes type label for known types', () => {
    const msg = formatRateLimitMessage({ rateLimitType: 'five_hour', utilization: 0.5 })
    expect(msg).toContain('5-hour')
  })

  it('states the amounts of a spend window instead of its used percent', () => {
    expect(formatRateLimitMessage({
      label: 'Monthly Budget',
      utilization: 0.9,
      amountUsed: 45,
      amountLimit: 50,
      amountCurrency: 'USD',
    }))
      .toBe('Monthly Budget: $45.00 of $50.00 spent')
  })

  it('labels a monthly window', () => {
    expect(formatRateLimitMessage({ rateLimitType: RATE_LIMIT_TYPE.OneMonth, utilization: 0.3 })).toBe('Monthly rate limit: 30% used')
  })

  it('includes raw type in parentheses for unknown types', () => {
    const msg = formatRateLimitMessage({ rateLimitType: 'unknown_type', utilization: 0.5 })
    expect(msg).toMatch(UNKNOWN_TYPE_PREFIX_RE)
  })

  // Two producers feed `rateLimitType` unconstrained wire text. A bare index answered
  // `Object.prototype.toString` -- a truthy value, so the generic prefix never ran and
  // the label rendered as that function's source text.
  it.each([
    'toString',
    'constructor',
    'valueOf',
    'hasOwnProperty',
  ])(
    'uses the generic prefix for the type %s, which names an Object.prototype member',
    (rateLimitType) => {
      const msg = formatRateLimitMessage({ rateLimitType, utilization: 0.5 })
      expect(msg).toBe(`Rate limit (${rateLimitType}): 50% used`)
    },
  )

  it('includes utilization as percentage', () => {
    const msg = formatRateLimitMessage({ utilization: 0.82 })
    expect(msg).toContain('82% used')
  })

  it('includes "reached" for exceeded status', () => {
    const msg = formatRateLimitMessage({ status: 'exceeded', rateLimitType: 'five_hour' })
    expect(msg).toContain('reached')
  })

  it('does not include "reached" for allowed_warning status', () => {
    const msg = formatRateLimitMessage({ status: 'allowed_warning', utilization: 0.8 })
    expect(msg).not.toContain('reached')
  })

  it('includes overage info when applicable', () => {
    const msg = formatRateLimitMessage({ isUsingOverage: true, utilization: 0.5 })
    expect(msg).toContain('overage')
  })

  it('includes reset countdown when resetsAt is set', () => {
    const nowSec = Math.floor(Date.now() / 1000)
    const msg = formatRateLimitMessage({ resetsAt: nowSec + 3600 + 30 * 60, utilization: 0.5 })
    expect(msg).toContain('resets in 1:30')
  })

  it('uses overageResetsAt for the reset countdown when isUsingOverage is true', () => {
    const nowSec = Math.floor(Date.now() / 1000)
    const msg = formatRateLimitMessage({
      isUsingOverage: true,
      resetsAt: nowSec - 100,
      overageResetsAt: nowSec + 7200,
      utilization: 0.5,
    })
    expect(msg).toContain('resets in 2:00')
  })
})

describe('formatRateLimitSummary', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2025-06-01T00:00:00Z'))
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('renders allowed with reset time', () => {
    const nowSec = Math.floor(Date.now() / 1000)
    const info: RateLimitInfo = { status: 'allowed', resetsAt: nowSec + 4 * 3600 + 59 * 60 }
    expect(formatRateLimitSummary(info)).toBe('Allowed, resets in 4:59')
  })

  it('renders allowed without reset time', () => {
    const info: RateLimitInfo = { status: 'allowed' }
    expect(formatRateLimitSummary(info)).toBe('Allowed')
  })

  it('summarizes an allowed tier with utilization', () => {
    expect(formatRateLimitSummary({ status: 'allowed', utilization: 0.5 })).toBe('Allowed, 50% used')
  })

  it('renders warning with utilization and reset time', () => {
    const nowSec = Math.floor(Date.now() / 1000)
    const info: RateLimitInfo = { status: 'allowed_warning', utilization: 0.8, resetsAt: nowSec + 3 * 3600 + 22 * 60 }
    expect(formatRateLimitSummary(info)).toBe('Warning, 80% used, resets in 3:22')
  })

  it('renders exceeded without utilization', () => {
    const nowSec = Math.floor(Date.now() / 1000)
    const info: RateLimitInfo = { status: 'exceeded', utilization: 1.0, resetsAt: nowSec + 3600 + 45 * 60 }
    expect(formatRateLimitSummary(info)).toBe('Exceeded, resets in 1:45')
  })

  it('renders exceeded with overage', () => {
    const nowSec = Math.floor(Date.now() / 1000)
    const info: RateLimitInfo = {
      status: 'exceeded',
      utilization: 1.0,
      isUsingOverage: true,
      overageResetsAt: nowSec + 2 * 3600 + 15 * 60,
    }
    expect(formatRateLimitSummary(info)).toBe('Exceeded, overage, resets in 2:15')
  })

  it('renders utilization only when status is missing', () => {
    const nowSec = Math.floor(Date.now() / 1000)
    const info: RateLimitInfo = { utilization: 0.5, resetsAt: nowSec + 3600 }
    expect(formatRateLimitSummary(info)).toBe('50% used, resets in 1:00')
  })

  it('returns Unknown for empty info', () => {
    const info: RateLimitInfo = {}
    expect(formatRateLimitSummary(info)).toBe('Unknown')
  })

  it('treats a Claude "rejected" status as a blocked (exceeded) summary', () => {
    expect(formatRateLimitSummary({ status: 'rejected', utilization: 1 })).toContain('Exceeded')
  })
})
