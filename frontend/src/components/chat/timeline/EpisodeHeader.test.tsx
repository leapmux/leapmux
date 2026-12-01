import type { EpisodeHeaderNavigation, EpisodeHeaderProps } from './EpisodeHeader'
import type { Episode } from './episodes'
import type { Landmark } from '~/stores/chatLandmarks'
import { cleanup, fireEvent, render } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { SHOW_DELAY_MS } from '~/components/common/Tooltip'
import { LandmarkKind, MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { WORKSPACE_KEYBINDINGS } from '~/lib/shortcuts/defaults'
import { shortcutHint } from '~/lib/shortcuts/display'
import { activateBindings, unbindAll } from '~/lib/shortcuts/keybindings'
import { EpisodeHeader, episodeTurnAt } from './EpisodeHeader'
import * as styles from './EpisodeHeader.css'
import { buildEpisodes } from './episodes'
import { timelineEntries } from './landmark'

afterEach(cleanup)

function localMs(year: number, month: number, day: number, hour: number, minute: number): number {
  return new Date(year, month - 1, day, hour, minute, 0, 0).getTime()
}

function lm(seq: number, kind: LandmarkKind, atMs = localMs(2026, 11, 26, 13, 2)): Landmark {
  return {
    seq: BigInt(seq),
    kind,
    atMs,
    completion: kind === LandmarkKind.TURN_END
      ? MessageCompletion.COMPLETE
      : MessageCompletion.UNSPECIFIED,
  }
}

function sampleEpisode(): Episode {
  const entries = timelineEntries([
    lm(10, LandmarkKind.USER_MESSAGE),
    lm(20, LandmarkKind.TURN_END),
    lm(30, LandmarkKind.TURN_END),
    lm(40, LandmarkKind.TURN_END),
  ], false)
  return buildEpisodes(entries, false)[0]!
}

describe('episodeTurnAt', () => {
  it('returns 1 before the first turn end', () => {
    const ep = sampleEpisode()
    expect(episodeTurnAt(ep, 10n)).toBe(1)
    expect(episodeTurnAt(ep, 20n)).toBe(1)
  })

  it('returns 3 between the second and the third turn end', () => {
    const ep = sampleEpisode()
    expect(episodeTurnAt(ep, 35n)).toBe(3)
    expect(episodeTurnAt(ep, 40n)).toBe(3)
  })

  it('returns the number of turns after the last turn end', () => {
    const ep = sampleEpisode()
    expect(episodeTurnAt(ep, 45n)).toBe(3)
  })

  it('returns undefined for an episode with no turn end', () => {
    const entries = timelineEntries([
      lm(10, LandmarkKind.USER_MESSAGE),
    ], true)
    const ep = buildEpisodes(entries, true)[0]!
    expect(episodeTurnAt(ep, 12n)).toBeUndefined()
  })
})

describe('EpisodeHeader', () => {
  const now = localMs(2026, 11, 26, 14, 2)

  function sampleNavigation(overrides: Partial<EpisodeHeaderNavigation> = {}): EpisodeHeaderNavigation {
    return {
      canGoBack: () => false,
      onBack: () => {},
      canStepPreviousPrompt: () => true,
      canStepNextPrompt: () => true,
      onStepPrompt: () => {},
      ...overrides,
    }
  }

  function renderEpisodeHeader(overrides: Partial<EpisodeHeaderProps> = {}) {
    return render(() => (
      <EpisodeHeader
        episode={sampleEpisode()}
        turn={1}
        atMs={now}
        nowMs={now}
        promptLabel="Test"
        outlineOpen={false}
        onToggleOutline={() => {}}
        returnPoint={undefined}
        onJumpToReturnPoint={() => {}}
        onDismissReturnPoint={() => {}}
        {...overrides}
      />
    ))
  }

  function expectShortcutTooltip(target: Element, label: string, commandId: string) {
    fireEvent.mouseEnter(target)
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    const tooltip = document.querySelector('[role="tooltip"]')
    expect(tooltip?.textContent).toBe(shortcutHint(label, commandId))
    expect(tooltip?.textContent).toMatch(/\(.*\)$/)
    fireEvent.mouseLeave(target)
    vi.advanceTimersByTime(200)
  }

  it('shows the first line of the prompt label, the turn, and the time', () => {
    const ep = sampleEpisode()
    const { getByTestId } = render(() => (
      <EpisodeHeader
        episode={ep}
        turn={2}
        atMs={now}
        nowMs={now}
        promptLabel={'First line prompt\nSecond line ignored'}
        outlineOpen={false}
        outlineId="outline-1"
        onToggleOutline={() => {}}
        returnPoint={undefined}
        onJumpToReturnPoint={() => {}}
        onDismissReturnPoint={() => {}}
      />
    ))

    const toggle = getByTestId('chat-episode-header-toggle')
    expect(toggle.textContent).toContain('First line prompt')
    expect(toggle.textContent).not.toContain('Second line ignored')
    expect(toggle.textContent).toContain('turn 2 of 3')
    expect(toggle.textContent).toContain('14:02')
    expect(toggle.getAttribute('aria-expanded')).toBe('false')
    expect(toggle.getAttribute('aria-controls')).toBe('outline-1')
  })

  it('omits the turn indicator for single-turn episodes', () => {
    const entries = timelineEntries([
      lm(10, LandmarkKind.USER_MESSAGE),
      lm(20, LandmarkKind.TURN_END),
    ], false)
    const singleTurnEpisode = buildEpisodes(entries, false)[0]!
    const { getByTestId } = render(() => (
      <EpisodeHeader
        episode={singleTurnEpisode}
        turn={1}
        atMs={now}
        nowMs={now}
        promptLabel="Single turn prompt"
        outlineOpen={false}
        onToggleOutline={() => {}}
        returnPoint={undefined}
        onJumpToReturnPoint={() => {}}
        onDismissReturnPoint={() => {}}
      />
    ))

    const toggle = getByTestId('chat-episode-header-toggle')
    expect(toggle.textContent).toContain('Single turn prompt')
    expect(toggle.textContent).toContain('14:02')
    expect(toggle.textContent).not.toContain('turn 1 of 1')
    expect(toggle.textContent).not.toContain('·')
  })

  it('omits the middot separator when the timestamp is absent on a multi-turn episode', () => {
    const ep = sampleEpisode()
    const { getByTestId } = render(() => (
      <EpisodeHeader
        episode={ep}
        turn={2}
        atMs={0}
        nowMs={now}
        promptLabel="Multi turn without time"
        outlineOpen={false}
        onToggleOutline={() => {}}
        returnPoint={undefined}
        onJumpToReturnPoint={() => {}}
        onDismissReturnPoint={() => {}}
      />
    ))

    const toggle = getByTestId('chat-episode-header-toggle')
    expect(toggle.textContent).toContain('turn 2 of 3')
    expect(toggle.textContent).not.toContain('·')
  })

  it('shows the prompt role label while unresolved and for an empty string', () => {
    const ep = sampleEpisode()
    for (const promptLabel of [undefined, '']) {
      const view = render(() => (
        <EpisodeHeader
          episode={ep}
          turn={1}
          atMs={now}
          nowMs={now}
          promptLabel={promptLabel}
          outlineOpen={false}
          onToggleOutline={() => {}}
          returnPoint={undefined}
          onJumpToReturnPoint={() => {}}
          onDismissReturnPoint={() => {}}
        />
      ))
      expect(view.getByTestId('chat-episode-header-toggle').textContent).toContain('Your message')
      view.unmount()
    }
  })

  it('shows Before the first prompt for an episode with no start', () => {
    const entries = timelineEntries([
      lm(5, LandmarkKind.TURN_END),
    ], false)
    const ep = buildEpisodes(entries, false)[0]!
    const { getByTestId } = render(() => (
      <EpisodeHeader
        episode={ep}
        turn={1}
        atMs={now}
        nowMs={now}
        promptLabel={undefined}
        outlineOpen={false}
        onToggleOutline={() => {}}
        returnPoint={undefined}
        onJumpToReturnPoint={() => {}}
        onDismissReturnPoint={() => {}}
      />
    ))
    expect(getByTestId('chat-episode-header-toggle').textContent).toContain('Before the first prompt')
  })

  it('calls onToggleOutline and reflects aria-expanded', () => {
    const ep = sampleEpisode()
    const onToggleOutline = vi.fn()
    const { getByTestId } = render(() => (
      <EpisodeHeader
        episode={ep}
        turn={1}
        atMs={now}
        nowMs={now}
        promptLabel="Test"
        outlineOpen={true}
        onToggleOutline={onToggleOutline}
        returnPoint={undefined}
        onJumpToReturnPoint={() => {}}
        onDismissReturnPoint={() => {}}
      />
    ))
    const toggle = getByTestId('chat-episode-header-toggle')
    expect(toggle.getAttribute('aria-expanded')).toBe('true')
    fireEvent.click(toggle)
    expect(onToggleOutline).toHaveBeenCalledTimes(1)
  })

  it('renders the return-point pill only when present and wires jump and dismiss handlers', () => {
    const ep = sampleEpisode()
    const onJump = vi.fn()
    const onDismiss = vi.fn()

    const without = render(() => (
      <EpisodeHeader
        episode={ep}
        turn={1}
        atMs={now}
        nowMs={now}
        promptLabel="Test"
        outlineOpen={false}
        onToggleOutline={() => {}}
        returnPoint={undefined}
        onJumpToReturnPoint={onJump}
        onDismissReturnPoint={onDismiss}
      />
    ))
    expect(without.queryByTestId('chat-read-marker-pill')).toBeNull()
    without.unmount()

    const withPill = render(() => (
      <EpisodeHeader
        episode={ep}
        turn={1}
        atMs={now}
        nowMs={now}
        promptLabel="Test"
        outlineOpen={false}
        onToggleOutline={() => {}}
        returnPoint={{
          seq: 20n,
          atMs: localMs(2026, 11, 26, 13, 2),
        }}
        onJumpToReturnPoint={onJump}
        onDismissReturnPoint={onDismiss}
      />
    ))
    const pill = withPill.getByTestId('chat-read-marker-pill')
    expect(pill.textContent).toContain('New since 13:02')
    fireEvent.click(pill)
    expect(onJump).toHaveBeenCalledTimes(1)

    const dismiss = withPill.getByTestId('chat-read-marker-dismiss')
    fireEvent.click(dismiss)
    expect(onDismiss).toHaveBeenCalledTimes(1)
  })

  it('hides only the timestamp on compact containers when both returnPoint and step buttons are shown', () => {
    const withBoth = renderEpisodeHeader({
      turn: 2,
      returnPoint: {
        seq: 10n,
        atMs: localMs(2026, 11, 26, 13, 2),
      },
      navigation: sampleNavigation(),
    })
    const toggle = withBoth.getByTestId('chat-episode-header-toggle')
    const compactHidden = toggle.querySelectorAll(`.${styles.metaCompactHidden}`)
    expect(compactHidden.length).toBeGreaterThan(0)
    // Turn progress must remain outside metaCompactHidden while timestamp carries it.
    expect(Array.from(compactHidden).map(el => el.textContent).join('')).not.toContain('turn 2 of 3')
    expect(toggle.textContent).toContain('turn 2 of 3')
    withBoth.unmount()

    const withoutStepButtons = renderEpisodeHeader({
      turn: 2,
      returnPoint: {
        seq: 10n,
        atMs: localMs(2026, 11, 26, 13, 2),
      },
    })
    expect(withoutStepButtons.getByTestId('chat-episode-header-toggle').querySelector(`.${styles.metaCompactHidden}`)).toBeNull()
  })

  it('renders [ ↩ | ↑ | ↓ ] when navigation is provided, reflects disabled/active states, and shows shortcut tooltips', () => {
    vi.useFakeTimers()
    try {
      activateBindings(WORKSPACE_KEYBINDINGS, 'workspace')
      const onStepPrompt = vi.fn()
      const onBack = vi.fn()

      const hidden = renderEpisodeHeader({
        navigation: undefined,
      })
      expect(hidden.queryByTestId('chat-episode-header-step-buttons')).toBeNull()
      hidden.unmount()

      const shown = renderEpisodeHeader({
        navigation: sampleNavigation({
          canGoBack: () => true,
          onBack,
          canStepPreviousPrompt: () => true,
          canStepNextPrompt: () => false,
          onStepPrompt,
        }),
      })

      const stepGroup = shown.getByTestId('chat-episode-header-step-buttons')
      const backBtn = shown.getByTestId('chat-episode-header-back') as HTMLButtonElement
      const prevBtn = shown.getByTestId('chat-episode-header-previous-prompt') as HTMLButtonElement
      const nextBtn = shown.getByTestId('chat-episode-header-next-prompt') as HTMLButtonElement
      expect(backBtn.disabled).toBe(false)
      expect(backBtn.classList.contains(styles.stepButtonBackActive)).toBe(true)
      expect(prevBtn.disabled).toBe(false)
      expect(nextBtn.disabled).toBe(true)
      // Disabled buttons must not inject offscreen duplicate tooltip text inside the pill group.
      expect(stepGroup.textContent).toBe('')
      expect(backBtn.getAttribute('aria-label')).toBe(shortcutHint('Go Back in Chat', 'chat.navigateBack'))
      expect(prevBtn.getAttribute('aria-label')).toBe(shortcutHint('Previous prompt', 'chat.previousPrompt'))
      expect(nextBtn.getAttribute('aria-label')).toBe(shortcutHint('Next prompt', 'chat.nextPrompt'))

      fireEvent.click(backBtn)
      expect(onBack).toHaveBeenCalledTimes(1)

      fireEvent.click(prevBtn)
      expect(onStepPrompt).toHaveBeenCalledTimes(1)
      expect(onStepPrompt).toHaveBeenCalledWith(-1)

      fireEvent.click(nextBtn)
      expect(onStepPrompt).toHaveBeenCalledTimes(1)

      expectShortcutTooltip(backBtn, 'Go Back in Chat', 'chat.navigateBack')
      expectShortcutTooltip(prevBtn, 'Previous prompt', 'chat.previousPrompt')
      // Disabled next button still opens its shortcut tooltip via the Tooltip hover wrapper.
      expectShortcutTooltip(nextBtn.parentElement!, 'Next prompt', 'chat.nextPrompt')
      shown.unmount()

      const backDisabled = renderEpisodeHeader({
        navigation: sampleNavigation({
          canGoBack: () => false,
          canStepPreviousPrompt: () => false,
          canStepNextPrompt: () => true,
          onBack,
          onStepPrompt,
        }),
      })
      const disabledBackBtn = backDisabled.getByTestId('chat-episode-header-back') as HTMLButtonElement
      const enabledNextBtn = backDisabled.getByTestId('chat-episode-header-next-prompt') as HTMLButtonElement
      expect(disabledBackBtn.disabled).toBe(true)
      expect(disabledBackBtn.classList.contains(styles.stepButtonBackActive)).toBe(false)
      expect(backDisabled.getByTestId('chat-episode-header-step-buttons').textContent).toBe('')

      fireEvent.click(enabledNextBtn)
      expect(onStepPrompt).toHaveBeenCalledTimes(2)
      expect(onStepPrompt).toHaveBeenLastCalledWith(1)
      backDisabled.unmount()
    }
    finally {
      cleanup()
      unbindAll('workspace')
      vi.useRealTimers()
    }
  })

  it('passes the toggle element to toggleRef on mount and clears it on unmount', () => {
    const toggleRef = vi.fn()
    const view = renderEpisodeHeader({ toggleRef })

    const toggle = view.getByTestId('chat-episode-header-toggle')
    expect(toggleRef).toHaveBeenCalledTimes(1)
    expect(toggleRef).toHaveBeenLastCalledWith(toggle)

    view.unmount()
    expect(toggleRef).toHaveBeenCalledTimes(2)
    expect(toggleRef).toHaveBeenLastCalledWith(undefined)
  })
})
