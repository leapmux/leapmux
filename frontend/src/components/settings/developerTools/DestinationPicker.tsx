import type { SetupDestination } from '~/api/developerTools'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import Clock from 'lucide-solid/icons/clock'
import Laptop from 'lucide-solid/icons/laptop'
import Layers from 'lucide-solid/icons/layers'
import RefreshCw from 'lucide-solid/icons/refresh-cw'
import Server from 'lucide-solid/icons/server'
import { createEffect, createMemo, createSignal, For, Show } from 'solid-js'
import { DropdownMenu, DropdownMenuCheckableItem, DropdownMenuItemContent } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { Spinner } from '~/components/common/Spinner'
import { StatusDot } from '~/components/common/StatusDot'
import { statusDotDanger, statusDotMuted, statusDotSuccess } from '~/styles/statusDot.css'
import * as styles from './DeveloperTools.css'

function formatOs(os: string | undefined): string {
  switch (os?.toLowerCase()) {
    case 'darwin': return 'macOS'
    case 'linux': return 'Linux'
    case 'windows': return 'Windows'
    default: return os || 'Unknown'
  }
}

function destinationDot(d: SetupDestination): { class: string, label: string, status: string } {
  if (!d.online)
    return { class: statusDotMuted, label: 'Offline', status: 'offline' }
  if (d.error)
    return { class: statusDotDanger, label: 'Error', status: 'error' }
  if (!d.inventory)
    return { class: styles.statusDotWarning, label: 'Inspecting', status: 'inspecting' }
  return { class: statusDotSuccess, label: 'Online', status: 'online' }
}

function isPending(d: SetupDestination): boolean {
  return d.online && !d.inventory && !d.error
}

export function DestinationPicker(props: {
  choices: SetupDestination[]
  selected: string[]
  disabled?: boolean
  discovering?: boolean
  hasHistoryAlert?: boolean
  onChange: (ids: string[]) => void
  onRefresh?: () => void
  onHistory?: () => void
}) {
  const [multiSelect, setMultiSelect] = createSignal(false)
  const selectedChoices = createMemo(() => props.choices.filter(d => props.selected.includes(d.route)))
  const eligible = createMemo(() => props.choices.filter(d => d.inventory && !d.error).map(d => d.route))
  const selectedRoutes = createMemo(() => selectedChoices().map(d => d.route))
  const all = createMemo(() => eligible().length > 0 && eligible().every(id => selectedRoutes().includes(id)))
  const desktopPending = createMemo(() => props.choices.some(d => !d.workerId && !d.inventory && !d.error))

  createEffect(() => {
    if (props.choices.length <= 1) {
      setMultiSelect(false)
      return
    }
    const count = selectedChoices().length
    if (count > 1 || (count === 0 && !desktopPending()))
      setMultiSelect(true)
  })

  const [bulk, setBulk] = createSignal<HTMLInputElement | undefined>(undefined)
  createEffect(() => {
    const el = bulk()
    if (!el)
      return
    const routes = selectedRoutes()
    el.indeterminate = !all() && eligible().some(id => routes.includes(id))
  })

  const singleSelected = () => (selectedChoices().length === 1
    ? selectedChoices()[0]
    : undefined)
  const loneChoice = () => (props.choices.length === 1
    ? props.choices[0]
    : undefined)

  const headerIcon = () => {
    if (selectedChoices().length > 1)
      return Layers
    const target = singleSelected() ?? loneChoice()
    return target && !target.workerId
      ? Laptop
      : Server
  }

  const identityContent = () => {
    const selected = singleSelected()
    if (selected) {
      const dot = destinationDot(selected)
      return (
        <>
          <Icon icon={headerIcon()} size="sm" aria-hidden="true" />
          <StatusDot class={dot.class} label={dot.label} status={dot.status} />
          <span>{selected.label}</span>
          <Show when={selected.online} fallback={<span class="badge outline">Offline</span>}>
            <Show when={selected.inventory?.os}>
              {os => <span class="badge outline">{formatOs(os())}</span>}
            </Show>
          </Show>
        </>
      )
    }
    if (selectedChoices().length > 1) {
      return (
        <>
          <Icon icon={Layers} size="sm" aria-hidden="true" />
          <span>{`${selectedChoices().length} machines selected`}</span>
        </>
      )
    }
    if (props.choices.length === 0) {
      return (
        <>
          <Icon icon={Server} size="sm" aria-hidden="true" />
          <span>No machines connected</span>
        </>
      )
    }
    const lone = loneChoice()
    if (lone) {
      const dot = destinationDot(lone)
      return (
        <>
          <Icon icon={headerIcon()} size="sm" aria-hidden="true" />
          <StatusDot class={dot.class} label={dot.label} status={dot.status} />
          <span>
            {isPending(lone)
              ? 'Inspecting machine…'
              : lone.label}
          </span>
        </>
      )
    }
    return (
      <>
        <Icon icon={Layers} size="sm" aria-hidden="true" />
        <span>Select machines</span>
      </>
    )
  }

  return (
    <section class={styles.machineBar} role="region" aria-label="Machines">
      <div class={styles.machineBarHeader}>
        <Show
          when={props.choices.length > 1}
          fallback={(
            <div
              class={styles.machineIdentity}
              data-selected-route={singleSelected()?.route}
            >
              {identityContent()}
              <Show when={!singleSelected() && loneChoice()}>
                {lone => (
                  <Show when={!isPending(lone())}>
                    <button
                      type="button"
                      class="outline"
                      disabled={props.disabled || isPending(lone())}
                      onClick={() => props.onChange([lone().route])}
                    >
                      Select
                    </button>
                  </Show>
                )}
              </Show>
            </div>
          )}
        >
          <DropdownMenu
            aria-label="Choose machine"
            trigger={triggerProps => (
              <button
                {...triggerProps}
                type="button"
                class={styles.machineIdentityTrigger}
                disabled={props.disabled}
                data-selected-route={singleSelected()?.route}
              >
                <span class={styles.machineIdentity}>{identityContent()}</span>
                <Icon icon={ChevronDown} size="xs" class={styles.machineChevron} aria-hidden="true" />
              </button>
            )}
          >
            <For each={props.choices}>
              {d => (
                <DropdownMenuCheckableItem
                  kind="radio"
                  label={d.label}
                  checked={selectedChoices().length === 1 && selectedChoices()[0]?.route === d.route}
                  disabled={props.disabled || isPending(d)}
                  detail={() => (
                    <span>
                      {d.online
                        ? (d.inventory?.os
                            ? formatOs(d.inventory.os)
                            : (d.error ? 'Error' : 'Inspecting…'))
                        : 'Offline'}
                    </span>
                  )}
                  onSelect={() => {
                    setMultiSelect(false)
                    props.onChange([d.route])
                  }}
                />
              )}
            </For>
            <hr />
            <button
              type="button"
              role="menuitem"
              disabled={props.disabled}
              onClick={() => setMultiSelect(true)}
            >
              <DropdownMenuItemContent label="Select multiple machines…" />
            </button>
          </DropdownMenu>
        </Show>

        <div class={styles.machineActions}>
          <Show when={multiSelect() && props.choices.length > 1}>
            <button
              type="button"
              class="outline"
              disabled={props.disabled || selectedChoices().length !== 1}
              onClick={() => setMultiSelect(false)}
            >
              Done
            </button>
          </Show>
          <Show when={props.onRefresh}>
            {onRefresh => (
              <button
                type="button"
                class="outline"
                disabled={props.disabled}
                onClick={() => onRefresh()()}
              >
                <Show
                  when={props.disabled || props.discovering}
                  fallback={<Icon icon={RefreshCw} size="xs" aria-hidden="true" />}
                >
                  <Spinner size="xs" />
                </Show>
                {' '}
                Refresh
              </button>
            )}
          </Show>
          <Show when={props.onHistory}>
            {onHistory => (
              <button
                type="button"
                class="outline"
                disabled={props.disabled}
                onClick={() => onHistory()()}
              >
                <Icon icon={Clock} size="xs" aria-hidden="true" />
                {' '}
                History
                <Show when={props.hasHistoryAlert}>
                  {' '}
                  <span class={styles.warningDot} aria-hidden="true" data-testid="history-warning-dot" />
                </Show>
              </button>
            )}
          </Show>
        </div>
      </div>

      <Show when={multiSelect() && props.choices.length > 1}>
        <div class={styles.machineMultiList}>
          <label class={styles.choice}>
            <input
              ref={setBulk}
              type="checkbox"
              checked={all()}
              disabled={props.disabled || eligible().length === 0}
              onChange={(e) => {
                const current = selectedRoutes()
                props.onChange(e.currentTarget.checked
                  ? [
                      ...new Set([
                        ...current,
                        ...eligible(),
                      ]),
                    ]
                  : current.filter(id => !eligible().includes(id)))
              }}
            />
            Select all available
          </label>
          <For each={props.choices}>
            {(d) => {
              const dot = () => destinationDot(d)
              return (
                <label class={styles.choice}>
                  <input
                    type="checkbox"
                    data-testid={`setup-destination-${d.route}`}
                    checked={props.selected.includes(d.route)}
                    disabled={props.disabled || isPending(d)}
                    onChange={(e) => {
                      const current = selectedRoutes()
                      props.onChange(e.currentTarget.checked
                        ? [
                            ...new Set([...current, d.route]),
                          ]
                        : current.filter(id => id !== d.route))
                    }}
                  />
                  <span>{d.label}</span>
                  <StatusDot class={dot().class} label={dot().label} status={dot().status} />
                  <Show when={d.workerId && d.inventory}><code class={styles.metadata}>{d.workerId}</code></Show>
                  <span class={styles.metadata}>
                    {d.online
                      ? (d.inventory?.os
                          ? formatOs(d.inventory.os)
                          : 'Unknown')
                      : 'Offline'}
                  </span>
                  <Show when={d.error}><span>{d.error}</span></Show>
                </label>
              )
            }}
          </For>
        </div>
      </Show>
    </section>
  )
}
