import type { TimelineEntry } from './landmark'
import type { RailLensProps } from './RailLens'
import type { LensRow } from './scrubModel'
import { cleanup, render } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { pointerEvent } from '~/test-support/pointer'
import { makeTimelineEntry } from '../chatScrollRail.testkit'
import { formatLandmarkDay } from './landmarkTime'
import { RailLens } from './RailLens'
import * as styles from './RailLens.css'

afterEach(cleanup)

function localMs(year: number, month: number, day: number, hour: number, minute: number): number {
  return new Date(year, month - 1, day, hour, minute, 0, 0).getTime()
}

function makeEntry(seq: bigint, role: TimelineEntry['role'], atMs: number): TimelineEntry {
  return makeTimelineEntry(seq, role, atMs)
}

describe('RailLens', () => {
  const day1 = localMs(2026, 11, 26, 13, 2)
  const day1Later = localMs(2026, 11, 26, 13, 26)
  const day2 = localMs(2026, 11, 27, 9, 15)

  it('lists the rows of the state in order with one current row', () => {
    const e1 = makeEntry(10n, 'turn-waiting', day1)
    const e2 = makeEntry(20n, 'prompt', day1Later)
    const e3 = makeEntry(30n, 'turn-failed', day1Later + 60_000)

    const state: RailLensProps['state'] = {
      phase: 'hover',
      level: 0,
      rows: [
        {
          target: { kind: 'landmark', entry: e1 },
          current: false,
        },
        {
          target: { kind: 'landmark', entry: e2 },
          current: true,
        },
        {
          target: { kind: 'landmark', entry: e3 },
          current: false,
        },
      ],
    }

    const { getAllByTestId } = render(() => (
      <RailLens
        state={state}
        anchorPx={200}
        railHeightPx={400}
        labelFor={seq => seq === 20n
          ? 'Check **plain** text'
          : undefined}
        nowMs={day1Later}
        position={undefined}
      />
    ))

    const rows = getAllByTestId('chat-rail-lens-row')
    expect(rows).toHaveLength(3)
    expect(rows.map(r => r.dataset.seq)).toEqual(['10', '20', '30'])
    expect(rows.map(r => r.dataset.role)).toEqual(['turn-waiting', 'prompt', 'turn-failed'])
    expect(rows.filter(r => r.dataset.current === 'true')).toHaveLength(1)
    expect(rows[1]!.dataset.current).toBe('true')
    // Plain text, not Markdown.
    expect(rows[1]!.textContent).toContain('Check **plain** text')
    expect(rows[1]!.querySelector('strong')).toBeNull()
  })

  it('shows the resolved label, and falls back to the role label for unresolved or empty string', () => {
    const e1 = makeEntry(10n, 'prompt', day1)
    const e2 = makeEntry(20n, 'turn-waiting', day1Later)
    const e3 = makeEntry(30n, 'agent-error', day1Later)

    const state: RailLensProps['state'] = {
      phase: 'hover',
      level: 0,
      rows: [
        {
          target: { kind: 'landmark', entry: e1 },
          current: true,
        },
        {
          target: { kind: 'landmark', entry: e2 },
          current: false,
        },
        {
          target: { kind: 'landmark', entry: e3 },
          current: false,
        },
      ],
    }

    const labels = new Map<bigint, string>([
      [10n, 'Fix the build'],
      [20n, ''],
    ])

    const { getAllByTestId } = render(() => (
      <RailLens
        state={state}
        anchorPx={200}
        railHeightPx={400}
        labelFor={seq => labels.get(seq)}
        nowMs={day1Later}
        position={undefined}
      />
    ))

    const rows = getAllByTestId('chat-rail-lens-row')
    expect(rows[0]!.textContent).toContain('Fix the build')
    expect(rows[1]!.textContent).toContain('Agent finished')
    expect(rows[2]!.textContent).toContain('Agent error')
  })

  it('applies the two-line class to the current row and single-line styling to others', () => {
    const e1 = makeEntry(10n, 'prompt', day1)
    const e2 = makeEntry(20n, 'turn-waiting', day1Later)

    const state: RailLensProps['state'] = {
      phase: 'hover',
      level: 0,
      rows: [
        {
          target: { kind: 'landmark', entry: e1 },
          current: true,
        },
        {
          target: { kind: 'landmark', entry: e2 },
          current: false,
        },
      ],
    }

    const { getAllByTestId } = render(() => (
      <RailLens
        state={state}
        anchorPx={200}
        railHeightPx={400}
        labelFor={() => 'Long text'}
        nowMs={day1Later}
        position={undefined}
      />
    ))

    const rows = getAllByTestId('chat-rail-lens-row')
    expect(rows[0]!.classList.contains(styles.rowCurrent)).toBe(true)
    expect(rows[1]!.classList.contains(styles.rowCurrent)).toBe(false)
    expect(rows[0]!.querySelector(`.${styles.rowLabelCurrent}`)).not.toBeNull()
    expect(rows[1]!.querySelector(`.${styles.rowLabelCurrent}`)).toBeNull()
  })

  it('draws a date line before the first row of another local day', () => {
    const e1 = makeEntry(10n, 'prompt', day1)
    const e2 = makeEntry(20n, 'turn-waiting', day1Later)
    const e3 = makeEntry(30n, 'prompt', day2)

    const state: RailLensProps['state'] = {
      phase: 'hover',
      level: 0,
      rows: [
        {
          target: { kind: 'landmark', entry: e1 },
          current: false,
        },
        {
          target: { kind: 'landmark', entry: e2 },
          current: true,
        },
        {
          target: { kind: 'landmark', entry: e3 },
          current: false,
        },
      ],
    }

    const { getByTestId, getAllByTestId } = render(() => (
      <RailLens
        state={state}
        anchorPx={200}
        railHeightPx={400}
        labelFor={() => undefined}
        nowMs={day2}
        position={undefined}
      />
    ))

    const headers = getAllByTestId('chat-rail-lens-day')
    expect(headers).toHaveLength(1)
    expect(headers[0]!.textContent).toBe(formatLandmarkDay(day2))

    // Verify the date header appears directly before the day2 row (seq 30).
    const card = getByTestId('chat-rail-lens')
    const children = Array.from(card.children)
    const headerIdx = children.indexOf(headers[0]!)
    expect((children[headerIdx + 1] as HTMLElement).dataset.seq).toBe('30')
  })

  it('shows Stay here with no time for origin and formatted Row X of Y for position', () => {
    const state: RailLensProps['state'] = {
      phase: 'press',
      level: 0,
      rows: [
        {
          target: { kind: 'position', seq: 12345n },
          current: true,
        },
        {
          target: { kind: 'origin' },
          current: false,
        },
      ],
    }

    const { getAllByTestId } = render(() => (
      <RailLens
        state={state}
        anchorPx={200}
        railHeightPx={400}
        labelFor={() => undefined}
        nowMs={day1}
        position={{ row: 12345, total: 24262 }}
      />
    ))

    const rows = getAllByTestId('chat-rail-lens-row')
    expect(rows[0]!.dataset.role).toBe('position')
    expect(rows[0]!.dataset.seq).toBeUndefined()
    expect(rows[0]!.textContent).toContain('Row 12,345 of 24,262')

    expect(rows[1]!.dataset.role).toBe('origin')
    expect(rows[1]!.dataset.seq).toBeUndefined()
    expect(rows[1]!.textContent).toContain('Stay here')
    expect(rows[1]!.querySelector(`.${styles.rowTime}`)).toBeNull()
  })

  it('shows the hint only in phase press with text matching the scrub level', () => {
    const baseRow = {
      target: { kind: 'origin' as const },
      current: true,
    }

    const hoverRes = render(() => (
      <RailLens
        state={{
          phase: 'hover',
          level: 0,
          rows: [baseRow],
        }}
        anchorPx={200}
        railHeightPx={400}
        labelFor={() => undefined}
        nowMs={day1}
        position={undefined}
      />
    ))
    expect(hoverRes.queryByTestId('chat-rail-lens-hint')).toBeNull()
    hoverRes.unmount()

    const press0 = render(() => (
      <RailLens
        state={{
          phase: 'press',
          level: 0,
          rows: [baseRow],
        }}
        anchorPx={200}
        railHeightPx={400}
        labelFor={() => undefined}
        nowMs={day1}
        position={undefined}
      />
    ))
    expect(press0.getByTestId('chat-rail-lens-hint').textContent).toBe('Slide away from the rail for fine steps')
    press0.unmount()

    const press1 = render(() => (
      <RailLens
        state={{
          phase: 'press',
          level: 1,
          rows: [baseRow],
        }}
        anchorPx={200}
        railHeightPx={400}
        labelFor={() => undefined}
        nowMs={day1}
        position={undefined}
      />
    ))
    expect(press1.getByTestId('chat-rail-lens-hint').textContent).toBe('Fine steps')
  })

  function renderLensWithParentSpies(phase: 'hover' | 'press', rows: readonly LensRow[]) {
    const onSelectTarget = vi.fn()
    const onLensEnter = vi.fn()
    const onLensLeave = vi.fn()
    const onLensWheel = vi.fn()
    const parentClick = vi.fn()

    const view = render(() => (
      <div onClick={parentClick}>
        <RailLens
          state={{
            phase,
            level: 0,
            rows,
          }}
          anchorPx={200}
          railHeightPx={400}
          labelFor={() => undefined}
          nowMs={day1Later}
          position={undefined}
          onSelectTarget={onSelectTarget}
          onLensEnter={onLensEnter}
          onLensLeave={onLensLeave}
          onLensWheel={onLensWheel}
        />
      </div>
    ))

    return {
      ...view,
      onSelectTarget,
      onLensEnter,
      onLensLeave,
      onLensWheel,
      parentClick,
    }
  }

  it('applies interactive classes and click handling only in hover phase and skips origin rows', () => {
    const e1 = makeEntry(10n, 'prompt', day1)
    const e2 = makeEntry(20n, 'turn-waiting', day1Later)

    const hoverCtx = renderLensWithParentSpies('hover', [
      {
        target: { kind: 'landmark', entry: e1 },
        current: true,
      },
      {
        target: { kind: 'origin' },
        current: false,
      },
      {
        target: { kind: 'position', seq: 15n },
        current: false,
      },
      {
        target: { kind: 'landmark', entry: e2 },
        current: false,
      },
    ])

    expect(hoverCtx.getByTestId('chat-rail-lens').classList.contains(styles.lensCardInteractive)).toBe(true)
    expect(hoverCtx.queryByTestId('chat-rail-lens-hint')).toBeNull()
    const hoverRows = hoverCtx.getAllByTestId('chat-rail-lens-row')
    expect(hoverRows[0]!.classList.contains(styles.rowInteractive)).toBe(true)
    expect(hoverRows[1]!.classList.contains(styles.rowInteractive)).toBe(false)
    expect(hoverRows[2]!.classList.contains(styles.rowInteractive)).toBe(true)
    expect(hoverRows[3]!.classList.contains(styles.rowInteractive)).toBe(true)

    hoverRows[1]!.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))
    expect(hoverCtx.onSelectTarget).not.toHaveBeenCalled()

    hoverRows[2]!.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))
    expect(hoverCtx.onSelectTarget).toHaveBeenCalledTimes(1)
    expect(hoverCtx.onSelectTarget).toHaveBeenCalledWith({ kind: 'position', seq: 15n })
    hoverCtx.unmount()

    const pressCtx = renderLensWithParentSpies('press', [
      {
        target: { kind: 'landmark', entry: e1 },
        current: true,
      },
      {
        target: { kind: 'landmark', entry: e2 },
        current: false,
      },
    ])

    const pressCard = pressCtx.getByTestId('chat-rail-lens')
    const pressRows = pressCtx.getAllByTestId('chat-rail-lens-row')
    expect(pressCard.classList.contains(styles.lensCardInteractive)).toBe(false)
    expect(pressRows[0]!.classList.contains(styles.rowInteractive)).toBe(false)
    expect(pressRows[1]!.classList.contains(styles.rowInteractive)).toBe(false)

    pressRows[1]!.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))
    pressCard.dispatchEvent(new WheelEvent('wheel', { deltaY: 120, bubbles: true, cancelable: true }))
    pressCard.dispatchEvent(pointerEvent('pointerenter', { pointerType: 'mouse' }))
    pressCard.dispatchEvent(pointerEvent('pointerleave', { pointerType: 'mouse' }))

    expect(pressCtx.onSelectTarget).not.toHaveBeenCalled()
    expect(pressCtx.onLensEnter).not.toHaveBeenCalled()
    expect(pressCtx.onLensLeave).not.toHaveBeenCalled()
    expect(pressCtx.onLensWheel).not.toHaveBeenCalled()
    expect(pressCtx.parentClick).toHaveBeenCalledTimes(1)
  })

  it('invokes hover callbacks for mouse events and lets row clicks bubble to enclosing tiles', () => {
    const e1 = makeEntry(10n, 'prompt', day1)
    const e2 = makeEntry(20n, 'turn-waiting', day1Later)
    const ctx = renderLensWithParentSpies('hover', [
      {
        target: { kind: 'landmark', entry: e1 },
        current: true,
      },
      {
        target: { kind: 'landmark', entry: e2 },
        current: false,
      },
    ])

    const card = ctx.getByTestId('chat-rail-lens')
    const rows = ctx.getAllByTestId('chat-rail-lens-row')

    card.dispatchEvent(pointerEvent('pointerenter', { pointerType: 'touch' }))
    card.dispatchEvent(pointerEvent('pointerleave', { pointerType: 'touch' }))
    expect(ctx.onLensEnter).not.toHaveBeenCalled()
    expect(ctx.onLensLeave).not.toHaveBeenCalled()

    card.dispatchEvent(pointerEvent('pointerenter', { pointerType: 'mouse' }))
    card.dispatchEvent(pointerEvent('pointerleave', { pointerType: 'mouse' }))
    expect(ctx.onLensEnter).toHaveBeenCalledTimes(1)
    expect(ctx.onLensLeave).toHaveBeenCalledTimes(1)

    const wheelEv = new WheelEvent('wheel', { deltaY: 120, bubbles: true, cancelable: true })
    card.dispatchEvent(wheelEv)
    rows[1]!.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))

    expect(ctx.onLensWheel).toHaveBeenCalledTimes(1)
    expect(ctx.onLensWheel).toHaveBeenCalledWith(wheelEv)
    expect(ctx.onSelectTarget).toHaveBeenCalledTimes(1)
    expect(ctx.onSelectTarget).toHaveBeenCalledWith({ kind: 'landmark', entry: e2 })
    // Row clicks must bubble so enclosing split tiles can focus via delegated onClick.
    expect(ctx.parentClick).toHaveBeenCalledTimes(1)
  })
})
