import type { ContextUsageInfo } from '~/models/agentSession'
import { cleanup, render } from '@solidjs/testing-library'
import { afterEach, describe, expect, it } from 'vitest'
import { computePercentage, contextSize, ContextUsageGrid, DEFAULT_CONTEXT_WINDOW, resolveContextWindow, statedContextWindow } from './ContextUsageGrid'

describe('context usage grid token math', () => {
  it('prefers provider-reported contextTokens when present', () => {
    expect(contextSize({
      inputTokens: 100,
      cacheCreationInputTokens: 10,
      cacheReadInputTokens: 20,
      outputTokens: 5,
      contextTokens: 1000,
    })).toBe(1000)
  })

  it('falls back to input/cache/output token components', () => {
    expect(contextSize({
      inputTokens: 100,
      cacheCreationInputTokens: 10,
      cacheReadInputTokens: 20,
      outputTokens: 5,
    })).toBe(135)
  })

  it('honours a reported zero instead of reading it as absent', () => {
    // A provider that reports an empty context says 0, not nothing. Testing
    // `contextTokens` for truthiness instead of for null would fall through to
    // the component sum here and report a used context that does not exist.
    expect(contextSize({
      inputTokens: 100,
      cacheCreationInputTokens: 10,
      cacheReadInputTokens: 20,
      outputTokens: 5,
      contextTokens: 0,
    })).toBe(0)
  })

  it('treats a missing outputTokens as zero rather than NaN', () => {
    expect(contextSize({
      inputTokens: 100,
      cacheCreationInputTokens: 0,
      cacheReadInputTokens: 0,
    })).toBe(100)
  })
})

describe('context window resolution', () => {
  const empty = { inputTokens: 0, cacheCreationInputTokens: 0, cacheReadInputTokens: 0 }

  it('prefers the window the usage data reports', () => {
    expect(resolveContextWindow({ ...empty, contextWindow: 500 }, 900)).toBe(500)
  })

  it('falls back to the model metadata when the usage reports none', () => {
    expect(resolveContextWindow(empty, 900)).toBe(900)
  })

  it('falls back to the default when neither is known', () => {
    expect(resolveContextWindow(empty)).toBe(DEFAULT_CONTEXT_WINDOW)
    expect(DEFAULT_CONTEXT_WINDOW).toBe(200_000)
  })

  it('states no window when only the default applies', () => {
    expect(statedContextWindow({ ...empty, contextWindow: 500 }, 900)).toBe(500)
    expect(statedContextWindow(empty, 900)).toBe(900)
    expect(statedContextWindow(empty)).toBeUndefined()
    expect(statedContextWindow({ ...empty, contextWindow: 0 }, 0)).toBeUndefined()
  })

  it('steps past a zero or negative window rather than dividing by it', () => {
    // computePercentage divides by this, so a 0 that reached the caller would
    // make every percentage Infinity and fill the whole meter.
    expect(resolveContextWindow({ ...empty, contextWindow: 0 }, 900)).toBe(900)
    expect(resolveContextWindow({ ...empty, contextWindow: -1 }, 900)).toBe(900)
    expect(resolveContextWindow({ ...empty, contextWindow: 0 }, 0)).toBe(DEFAULT_CONTEXT_WINDOW)
  })

  it('computes percentage from provider-reported contextTokens', () => {
    expect(computePercentage({
      inputTokens: 0,
      cacheCreationInputTokens: 0,
      cacheReadInputTokens: 0,
      outputTokens: 0,
      contextTokens: 50,
      contextWindow: 200,
    })).toBe(25)
  })

  it('prefers the window of the session to the window of the model', () => {
    // Claude Code reports the 1M window of the model in its result, also when the session compacts in a 400K window.
    expect(resolveContextWindow({ ...empty, contextWindow: 1_000_000 }, 1_000_000, { window: 400_000 })).toBe(400_000)
    expect(statedContextWindow(empty, undefined, { window: 400_000 })).toBe(400_000)
    expect(resolveContextWindow({ ...empty, contextWindow: 500 }, 900, {})).toBe(500)
  })
})

describe('the automatic compaction threshold', () => {
  const reading = (contextTokens: number): ContextUsageInfo => ({
    inputTokens: 0,
    cacheCreationInputTokens: 0,
    cacheReadInputTokens: 0,
    contextTokens,
    contextWindow: 1_000_000,
  })

  it.each([
    {
      title: 'a 200K window',
      autoCompact: { window: 200_000, threshold: 167_000 },
      tokens: 167_000,
      percent: 100,
    },
    {
      title: 'the default window of a 1M model',
      autoCompact: { window: 400_000, threshold: 367_000 },
      tokens: 367_000,
      percent: 100,
    },
    {
      title: 'a 1M window',
      autoCompact: { window: 1_000_000, threshold: 967_000 },
      tokens: 967_000,
      percent: 100,
    },
    {
      title: 'half of the threshold',
      autoCompact: { window: 400_000, threshold: 367_000 },
      tokens: 183_500,
      percent: 50,
    },
    {
      title: 'a context past the threshold',
      autoCompact: { window: 400_000, threshold: 367_000 },
      tokens: 380_000,
      percent: 100,
    },
    {
      title: 'a window without a threshold',
      autoCompact: { window: 400_000 },
      tokens: 100_000,
      percent: 25,
    },
    {
      title: 'withdrawn limits',
      autoCompact: {},
      tokens: 100_000,
      percent: 10,
    },
  ])('measures $title', ({ autoCompact, tokens, percent }) => {
    expect(computePercentage(reading(tokens), undefined, autoCompact)).toBe(percent)
  })

  it('wins over a stated percentage, which is a share of the window', () => {
    expect(computePercentage({
      ...reading(183_500),
      usagePercent: 18,
    }, undefined, { window: 400_000, threshold: 367_000 })).toBe(50)
  })

  it('leaves a reading without a token count to its stated percentage', () => {
    expect(computePercentage({
      ...reading(0),
      usagePercent: 18,
    }, undefined, { window: 400_000, threshold: 367_000 })).toBe(18)
    expect(computePercentage(reading(0), undefined, { window: 400_000, threshold: 367_000 })).toBeNull()
  })
})

describe('a reading that states the fill', () => {
  const noTokens = { inputTokens: 0, cacheCreationInputTokens: 0, cacheReadInputTokens: 0 }

  it('takes the stated percentage', () => {
    expect(computePercentage({ ...noTokens, usagePercent: 3.5 })).toBe(3.5)
  })

  it('reads a stated zero as an empty context rather than as no reading', () => {
    expect(computePercentage({ ...noTokens, usagePercent: 0 })).toBe(0)
  })

  it('caps the percentage to the meter', () => {
    expect(computePercentage({ ...noTokens, usagePercent: 140 })).toBe(100)
    expect(computePercentage({ ...noTokens, usagePercent: -5 })).toBe(0)
  })

  it('prefers the stated percentage to the share that the token count gives', () => {
    // The provider knows the window that it measures against. The count can include tokens that the provider leaves out.
    expect(computePercentage({
      ...noTokens,
      contextTokens: 50,
      contextWindow: 200,
      usagePercent: 90,
    })).toBe(90)
  })

  it('prefers the stated percentage to a share of the default window', () => {
    // Qoder states the counts and the fill of a custom model, and no window. 12,000 tokens fill 6% of the default window.
    expect(computePercentage({
      ...noTokens,
      inputTokens: 12_000,
      outputTokens: 40,
      usagePercent: 9.375,
    })).toBe(9.375)
  })

  it('prefers a stated zero to the share that the token count gives', () => {
    expect(computePercentage({
      ...noTokens,
      contextTokens: 50,
      contextWindow: 200,
      usagePercent: 0,
    })).toBe(0)
  })

  it('takes the percentage when the stated token count is zero', () => {
    // A count of zero is no count to draw, so the percentage is the whole reading.
    expect(computePercentage({
      ...noTokens,
      contextTokens: 0,
      contextWindow: 200,
      usagePercent: 30,
    })).toBe(30)
  })

  it('reads a reading with neither a token count nor a percentage as no reading', () => {
    expect(computePercentage(noTokens)).toBeNull()
  })
})

afterEach(cleanup)

const INACTIVE = 'var(--context-grid-inactive)'
const WARNING = 'var(--context-grid-warning)'
const ACTIVE = 'currentColor'

/** Usage that reports `pct` of a 100-token window, with no provider buffer. */
function usageAt(pct: number): ContextUsageInfo {
  return {
    inputTokens: 0,
    cacheCreationInputTokens: 0,
    cacheReadInputTokens: 0,
    outputTokens: 0,
    contextTokens: pct,
    contextWindow: 100,
  }
}

/**
 * The meter as three rows of three, so a case can state a shape rather than a
 * list of nine colours: `.` unfilled, `#` filled, `!` filled and over the
 * warning threshold.
 *
 * Reading row-major, top row first, which is how `PipGrid` takes its fills --
 * so a case reads in the direction the pips are laid out, and the meter's own
 * bottom-up fill order shows as the bottom row filling first.
 */
function meterOf(container: HTMLElement): string {
  const glyphs: Record<string, string> = { [INACTIVE]: '.', [ACTIVE]: '#', [WARNING]: '!' }
  const rows = [
    ...container.querySelectorAll('rect'),
  ].map((rect) => {
    const fill = rect.getAttribute('fill') ?? ''
    const glyph = glyphs[fill]
    if (!glyph)
      throw new Error(`unexpected pip fill ${fill}`)
    return glyph
  })
  return [
    rows.slice(0, 3),
    rows.slice(3, 6),
    rows.slice(6, 9),
  ].map(r => r.join('')).join('/')
}

describe('ContextUsageGrid rendering', () => {
  it('falls back to the info icon when there is no usage yet', () => {
    const { container } = render(() => <ContextUsageGrid size={12} />)
    expect(container.querySelectorAll('rect')).toHaveLength(0)
    expect(container.querySelector('svg.lucide-info')).not.toBeNull()
  })

  it('falls back to the info icon when the context is empty', () => {
    const { container } = render(() => <ContextUsageGrid size={12} contextUsage={usageAt(0)} />)
    expect(container.querySelectorAll('rect')).toHaveLength(0)
  })

  it('draws a reading that states the fill alone', () => {
    const { container } = render(() => (
      <ContextUsageGrid
        size={12}
        contextUsage={{
          inputTokens: 0,
          cacheCreationInputTokens: 0,
          cacheReadInputTokens: 0,
          usagePercent: 35,
        }}
      />
    ))
    expect(meterOf(container)).toBe('.../#../###')
  })

  it('draws an empty meter, not the info icon, for a stated zero percentage', () => {
    // A zero token count is no reading, but a stated 0% is a real reading of an
    // empty context, so the meter shows and states it.
    const { container, getByLabelText } = render(() => (
      <ContextUsageGrid
        size={12}
        contextUsage={{
          inputTokens: 0,
          cacheCreationInputTokens: 0,
          cacheReadInputTokens: 0,
          usagePercent: 0,
        }}
      />
    ))
    expect(meterOf(container)).toBe('.../.../...')
    expect(container.querySelector('svg.lucide-info')).toBeNull()
    expect(getByLabelText('Context: 0%')).toBeTruthy()
  })

  it('fills bottom-left first, so the meter grows upwards', () => {
    // 35% -> ceil(3.5) = 4 pips: the whole bottom row, then the leftmost pip of
    // the middle row. The fills reach PipGrid row-major, so this pins the
    // mapping from fill order to position.
    const { container } = render(() => <ContextUsageGrid size={12} contextUsage={usageAt(35)} />)
    expect(meterOf(container)).toBe('.../#../###')
  })

  it('fills one pip at the bottom left for a barely used context', () => {
    const { container } = render(() => <ContextUsageGrid size={12} contextUsage={usageAt(1)} />)
    expect(meterOf(container)).toBe('.../.../#..')
  })

  it('fills the bottom two rows at 60%', () => {
    const { container } = render(() => <ContextUsageGrid size={12} contextUsage={usageAt(60)} />)
    expect(meterOf(container)).toBe('.../###/###')
  })

  it('fills every pip from 81% up, while staying in the normal colour', () => {
    const { container } = render(() => <ContextUsageGrid size={12} contextUsage={usageAt(81)} />)
    expect(meterOf(container)).toBe('###/###/###')
  })

  it('switches to the warning colour at 91%', () => {
    const { container } = render(() => <ContextUsageGrid size={12} contextUsage={usageAt(91)} />)
    expect(meterOf(container)).toBe('!!!/!!!/!!!')
  })

  it('stays in the normal colour just below the warning threshold', () => {
    const { container } = render(() => <ContextUsageGrid size={12} contextUsage={usageAt(90)} />)
    expect(meterOf(container)).toBe('###/###/###')
  })

  it('caps a context past its window at nine warning pips', () => {
    const { container } = render(() => <ContextUsageGrid size={12} contextUsage={usageAt(400)} />)
    expect(meterOf(container)).toBe('!!!/!!!/!!!')
  })

  it('renders at the size it is given, under a test id the e2e suite can find', () => {
    const { container } = render(() => <ContextUsageGrid size={12} contextUsage={usageAt(50)} />)
    const svg = container.querySelector('[data-testid="context-usage-grid"]')!
    expect(svg.getAttribute('width')).toBe('12')
    expect(svg.getAttribute('height')).toBe('12')
  })

  it('reports the rounded percentage as its accessible name', () => {
    const { getByLabelText } = render(() => <ContextUsageGrid size={12} contextUsage={usageAt(35)} />)
    expect(getByLabelText('Context: 35%')).toBeTruthy()
  })
})
