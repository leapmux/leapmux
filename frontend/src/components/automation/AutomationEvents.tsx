import type { Component } from 'solid-js'
import type { EventDraft } from './automationForm'
import type { AvailableShells } from './CommandFields'
import type { AutomationForm } from './useAutomationForm'
import type { PreviewTime } from './useNextStart'
import type { AutomationCheck, AutomationCommandOutcome } from '~/generated/proto/leapmux/v1/automation_pb'
import type { GetMemoryTidyStatusResponse } from '~/generated/proto/leapmux/v1/memory_pb'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import Clock from 'lucide-solid/icons/clock'
import PenLine from 'lucide-solid/icons/pen-line'
import Terminal from 'lucide-solid/icons/terminal'
import Trash from 'lucide-solid/icons/trash'
import { createUniqueId, For, Match, Show, Switch } from 'solid-js'
import { ClippedText } from '~/components/common/ClippedText'
import { DropdownMenu, DropdownMenuItemContent } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { IconButton } from '~/components/common/IconButton'
import { PillGroup } from '~/components/common/PillGroup'
import { textLabel } from '~/components/common/textParts.css'
import { Tooltip } from '~/components/common/Tooltip'
import { AUTOMATION } from '~/generated/contracts/automations'
import { errorText } from '~/styles/shared.css'
import * as styles from './automation.css'
import { eventTitle, everyText } from './automationForm'
import { CheckEventFields } from './CheckEventFields'
import { TimeEventFields } from './TimeEventFields'
import { WebhookEventFields } from './WebhookEventFields'

/** What stands below the title of a closed event. */
function summary(event: EventDraft): string {
  if (event.kind === 'webhook')
    return 'Webhook'
  return event.kind === 'check'
    ? `Check · ${everyText(event.intervalSeconds)}`
    : `Time · ${event.zone}`
}

export interface AutomationEventsProps {
  form: AutomationForm
  /** The keys of the events whose fields show. */
  open: ReadonlySet<string>
  onOpen: (key: string) => void
  shells: AvailableShells
  place: string
  onTest: (check: Pick<AutomationCheck, 'command' | 'intervalSeconds' | 'shell'>, signal: AbortSignal) => Promise<AutomationCommandOutcome>
  /** The machine that runs the Automation. */
  workerId: string
  automationId?: string | undefined
  onPreview: PreviewTime
  tidiesMemory?: boolean | undefined
  tidyStatus?: GetMemoryTidyStatusResponse | undefined
}

/** The events of an Automation. One of them shows its fields, and the others show their title. */
export const AutomationEvents: Component<AutomationEventsProps> = (props) => {
  const labelId = createUniqueId()
  const events = () => props.form.state.events
  const isFull = () => events().length >= AUTOMATION.eventsMax
  const add = (kind: EventDraft['kind']) => props.onOpen(props.form.addEvent(kind))

  const Event: Component<{ event: EventDraft }> = (row) => {
    const titleFaultId = createUniqueId()
    // oxlint-disable-next-line solid/reactivity -- The key of an event never changes.
    const key = row.event.key
    const isCheck = () => row.event.kind === 'check'
    const faultAt = (name: string) => props.form.faultAt(`${key}.${name}`)
    const isOpen = () => props.open.has(key)
    // A title of its own never disappears, so the word for the kind only stands for a missing one.
    const title = () => eventTitle(row.event) || (isCheck() ? 'Check' : 'Time')
    return (
      <div class={styles.event} role="group" aria-label={title()} data-testid={`automation-event-${row.event.kind}`}>
        <div class={styles.eventHeader}>
          <Icon icon={isCheck() ? Terminal : Clock} size="sm" />
          <Show when={isOpen()} fallback={<ClippedText text={title()} class={styles.eventTitle} />}>
            <input
              type="text"
              class={styles.eventTitleField}
              aria-label="Title"
              value={row.event.title}
              placeholder={isCheck() ? 'Title of the problem' : title()}
              data-needs-text={isCheck()}
              aria-invalid={faultAt('title') !== undefined}
              aria-describedby={faultAt('title') === undefined ? undefined : titleFaultId}
              onInput={e => props.form.editEvent(key, { title: e.currentTarget.value })}
            />
          </Show>
          <div class={styles.eventActions}>
            <Show when={!isOpen()}>
              <IconButton icon={PenLine} size="sm" title="Edit Event" aria-label="Edit Event" onClick={() => props.onOpen(key)} />
            </Show>
            <IconButton icon={Trash} size="sm" title="Remove Event" aria-label="Remove Event" onClick={() => props.form.removeEvent(key)} />
          </div>
        </div>
        <Show when={faultAt('title')}>
          {text => <div id={titleFaultId} role="alert" class={errorText}>{text()}</div>}
        </Show>
        <Show when={props.form.faultAt(key)}>
          {text => <div role="alert" tabIndex={-1} data-fault class={errorText}>{text()}</div>}
        </Show>
        <Show when={isOpen()} fallback={<p class={styles.note}>{summary(row.event)}</p>}>
          <PillGroup<EventDraft['kind']>
            label="Event type"
            options={[
              { key: 'time', label: 'Time' },
              { key: 'check', label: 'Check' },
              { key: 'webhook', label: 'Webhook' },
            ]}
            selectedKey={row.event.kind}
            onSelect={kind => props.form.changeEventKind(key, kind)}
            small
          />
          <Switch>
            <Match when={row.event.kind === 'webhook' && row.event}>
              {event => (
                <WebhookEventFields
                  value={event()}
                  faultAt={faultAt}
                  workerId={props.workerId}
                  automationId={props.automationId ?? ''}
                  eventId={key}
                  onChange={patch => props.form.editEvent(key, patch)}
                />
              )}
            </Match>
            <Match when={row.event.kind === 'time' && row.event}>
              {event => (
                <TimeEventFields
                  value={event()}
                  faultAt={faultAt}
                  onChange={patch => props.form.editEvent(key, patch)}
                  workerId={props.workerId}
                  onPreview={props.onPreview}
                  tidiesMemory={props.tidiesMemory}
                  tidyStatus={props.tidyStatus}
                />
              )}
            </Match>
            <Match when={row.event.kind === 'check' && row.event}>
              {event => (
                <CheckEventFields
                  value={event()}
                  faultAt={faultAt}
                  onChange={patch => props.form.editEvent(key, patch)}
                  shells={props.shells}
                  place={props.place}
                  onTest={signal => props.onTest(event(), signal)}
                />
              )}
            </Match>
          </Switch>
        </Show>
      </div>
    )
  }

  return (
    <div class={styles.group} role="group" aria-labelledby={labelId}>
      <div id={labelId} class={textLabel}>Starts on</div>
      <For each={events()}>{event => <Event event={event} />}</For>
      <div>
        <DropdownMenu
          aria-label="Add Event"
          data-testid="automation-add-event-menu"
          class={styles.addEventMenu}
          trigger={trigger => (
            <Tooltip text={isFull() ? `An Automation has at most ${AUTOMATION.eventsMax} events.` : undefined}>
              <button type="button" class="outline small" disabled={isFull()} data-testid="automation-add-event" {...trigger}>
                Add Event
                <Icon icon={ChevronDown} size="xs" />
              </button>
            </Tooltip>
          )}
        >
          <button type="button" role="menuitem" onClick={() => add('time')}>
            <Icon icon={Clock} size="sm" />
            <DropdownMenuItemContent label="Time" detail="A day, a time, or cron" />
          </button>
          <button type="button" role="menuitem" onClick={() => add('check')}>
            <Icon icon={Terminal} size="sm" />
            <DropdownMenuItemContent label="Check" detail="A command of yours" />
          </button>
          <button type="button" role="menuitem" onClick={() => add('webhook')}>
            <DropdownMenuItemContent label="Webhook" detail="An external event" />
          </button>
        </DropdownMenu>
      </div>
      <Show when={props.form.faultAt('events')}>
        {text => <div role="alert" tabIndex={-1} data-fault class={errorText}>{text()}</div>}
      </Show>
      <Show when={events().length > 1}>
        <p class={styles.note}>Each event starts its own run.</p>
      </Show>
    </div>
  )
}
