import type { Component } from 'solid-js'
import type { AutomationRef } from './automationShell'
import type { AutomationEventState } from '~/generated/proto/leapmux/v1/automation_pb'
import Pencil from 'lucide-solid/icons/pencil'
import Play from 'lucide-solid/icons/play'
import RotateCcwClock from 'lucide-solid/icons/rotate-ccw-clock'
import Zap from 'lucide-solid/icons/zap'
import { createMemo, createSignal, For, Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import { LauncherFooter } from '~/components/shell/LauncherFooter'
import * as launcher from '~/components/shell/TabLauncher.css'
import { startRangeText } from '~/lib/automationSchedule'
import { showHiddenCharacters } from '~/lib/hiddenCharacters'
import { runNow } from './automationActions'
import * as styles from './automationEmptyState.css'
import { startText } from './automationForm'
import { editAutomation, openAutomationDialog } from './automationShell'
import { automationClock, eventStartText, isPaused, nextEvent } from './automationState'
import { useAutomationRunAvailability } from './useAutomationRunAvailability'

function schedule(event: AutomationEventState): string {
  const text = eventStartText(event)
  if (event.kind.case !== 'time')
    return `${event.title || 'Check'} · ${text}`
  const { timeZone, randomDelaySeconds } = event.kind.value
  return [text, timeZone, randomDelaySeconds && startText(randomDelaySeconds)].filter(Boolean).join(' · ')
}

export const AutomationEmptyState: Component<{ automation: AutomationRef, isOnline: boolean }> = (props) => {
  const { level, unavailable, runReason } = useAutomationRunAvailability(props)
  const [starting, setStarting] = createSignal(false)
  const start = async () => {
    if (starting() || runReason())
      return
    setStarting(true)
    try {
      await runNow(props.automation)
    }
    finally {
      setStarting(false)
    }
  }

  automationClock.subscribe()
  const next = createMemo(() => {
    const automation = level()
    if (unavailable() || !automation || isPaused(automation))
      return undefined
    automationClock.tick()
    return nextEvent(automation, new Date())
  })
  const nextText = () => {
    const due = next()
    if (due) {
      const zone = Intl.DateTimeFormat().resolvedOptions().timeZone
      return `${startRangeText(due.at, due.at, zone)} · ${zone}`
    }
    const automation = level()
    if (!automation)
      return 'Loading…'
    return isPaused(automation) ? 'Paused' : 'Not scheduled'
  }

  return (
    <div class={launcher.panel} data-testid="automation-empty">
      <div class={launcher.footerAlignedContent} data-testid="automation-summary">
        <header>
          <div class={styles.label}>
            <Icon icon={Zap} size="sm" />
            Automation
          </div>
          <h1 class={launcher.heading}>{showHiddenCharacters(props.automation.name)}</h1>
        </header>
        <dl class={styles.details}>
          <Show when={level() || !unavailable()}>
            <dt class={styles.term}>Schedule</dt>
            <dd class={styles.value}>
              <For each={level()?.events} fallback={level() ? 'Manual only' : 'Loading…'}>
                {event => <div>{showHiddenCharacters(schedule(event))}</div>}
              </For>
            </dd>
          </Show>
          <dt class={styles.term}>{unavailable() ? 'Status' : next()?.event.kind.case === 'check' ? 'Next check' : 'Next run'}</dt>
          <dd class={styles.value}>{unavailable() ?? nextText()}</dd>
        </dl>
        <div class={styles.actions}>
          <Tooltip text={runReason()} showWhen="always">
            <button type="button" disabled={starting() || !!runReason()} onClick={() => void start()}>
              <Icon icon={Play} size="sm" />
              Run Now
            </button>
          </Tooltip>
          <button type="button" class="outline" onClick={() => openAutomationDialog({ kind: 'runs', automation: props.automation })}>
            <Icon icon={RotateCcwClock} size="sm" />
            Show Runs…
          </button>
          <Tooltip text={unavailable()} showWhen="always">
            <button type="button" class="outline" disabled={!!unavailable()} onClick={() => editAutomation(props.automation)}>
              <Icon icon={Pencil} size="sm" />
              Edit…
            </button>
          </Tooltip>
        </div>
      </div>
      <LauncherFooter showLinks />
    </div>
  )
}
