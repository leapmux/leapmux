import type { Component } from 'solid-js'
import type { LucideCatalogEntry } from '~/generated/lucide-catalog'
import Check from 'lucide-solid/icons/check'
import RotateCcw from 'lucide-solid/icons/rotate-ccw'
import Search from 'lucide-solid/icons/search'
import Shuffle from 'lucide-solid/icons/shuffle'
import X from 'lucide-solid/icons/x'
import { createEffect, createMemo, createSignal, For, on, onCleanup, onMount, Show, untrack } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { Dialog } from '~/components/common/Dialog'
import { CheckoutRef, WorkerRef } from '~/components/common/EntityRef'
import { Icon } from '~/components/common/Icon'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { PillGroup } from '~/components/common/PillGroup'
import { Tooltip } from '~/components/common/Tooltip'
import { workerBrands } from '~/components/common/workerBrands'
import { defaultIconForOs, getLoadedLucideCatalog, loadLucideCatalog, WorkerIcon } from '~/components/common/WorkerIcon'
import {
  WORKER_COLOR_LABEL,
  WORKER_COLORS_ORDERED,
  WORKER_COLORS_RANDOM_ELIGIBLE,
  WORKER_ICON_PREFIX_OS,
  WORKER_ICON_PREFIX_PLATFORM,
  WORKER_OS_ICON_DARWIN,
  WORKER_OS_ICON_LINUX,
  WORKER_OS_ICON_WINDOWS,
} from '~/generated/contracts/worker-appearance'
import { WorkerColor } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { createRevealed } from '~/hooks/createRevealed'
import { useDialogSubmit } from '~/hooks/useDialogSubmit'
import { nextRovingValue } from '~/lib/rovingFocus'
import { matchesWords, searchWords } from '~/lib/wordSearch'
import { syncRemoteWorkerAppearance } from '~/lib/workerAppearance'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { workerColorSlug } from '~/styles/workerPalette'
import * as styles from './WorkerAppearanceDialog.css'

type IconCategory = 'suggested' | 'os-devices' | 'server-cloud' | 'all'

interface PickerIconItem {
  readonly id: string
  readonly label: string
  readonly searchText: string
}

const MAX_VISIBLE_ICONS = 200

const OS_ITEMS: readonly PickerIconItem[] = [
  { id: WORKER_OS_ICON_LINUX, label: 'Linux', searchText: 'linux tux penguin os' },
  { id: WORKER_OS_ICON_DARWIN, label: 'macOS', searchText: 'macos mac apple darwin osx os' },
  { id: WORKER_OS_ICON_WINDOWS, label: 'Windows', searchText: 'windows win win32 microsoft os' },
]

const brands = Object.entries(workerBrands).map(([id, brand]) => ({
  id,
  label: brand.label,
  searchText: `${id} ${brand.aliases}`,
  suggested: 'suggested' in brand && brand.suggested,
}))
const builtInItems = [...OS_ITEMS, ...brands]
const suggestedItems = [...OS_ITEMS, ...brands.filter(item => item.suggested)]
const deviceItems = builtInItems.filter(item => item.id.startsWith(WORKER_ICON_PREFIX_OS))
const platformItems = brands.filter(item => item.id.startsWith(WORKER_ICON_PREFIX_PLATFORM))

const SUGGESTED_LUCIDE_NAMES = [
  'server',
  'laptop',
  'monitor',
  'cpu',
  'gpu',
  'terminal',
  'cloud',
  'container',
  'boxes',
  'rocket',
  'flame',
  'zap',
  'database',
  'hard-drive',
  'globe',
  'house',
  'building-complex',
  'shield',
  'wrench',
  'flask-conical',
  'bot',
  'brain',
  'pc-case',
  'circuit-board',
  'network',
  'sparkles',
  'gamepad-2',
  'anchor',
  'compass',
] as const

const OS_DEVICE_LUCIDE_NAMES = [
  'laptop',
  'laptop-minimal',
  'monitor',
  'monitor-smartphone',
  'pc-case',
  'smartphone',
  'tablet',
  'tv',
  'watch',
  'keyboard',
  'mouse',
  'headphones',
  'cpu',
  'microchip',
  'circuit-board',
  'hard-drive',
  'memory-stick',
  'usb',
  'battery-charging',
  'gamepad-2',
  'printer',
  'webcam',
] as const

const SERVER_CLOUD_LUCIDE_NAMES = [
  'server',
  'server-cog',
  'server-nas',
  'cloud',
  'cloud-cog',
  'container',
  'boxes',
  'box',
  'database',
  'hard-drive',
  'network',
  'globe',
  'wifi',
  'radio',
  'terminal',
  'square-terminal',
  'shield',
  'lock',
  'key-round',
  'rocket',
  'flame',
  'zap',
  'activity',
  'gauge',
  'building',
  'building-complex',
  'house',
  'warehouse',
  'factory',
  'wrench',
  'hammer',
  'flask-conical',
  'bot',
  'brain',
] as const

const CATEGORY_OPTIONS = [
  { key: 'suggested' as const, label: 'Suggested' },
  { key: 'os-devices' as const, label: 'OS & Devices' },
  { key: 'server-cloud' as const, label: 'Server & Cloud' },
  { key: 'all' as const, label: 'All Icons' },
] as const

function formatLucideLabel(name: string): string {
  return name
    .split('-')
    .map(part => (part
      ? part[0]!.toUpperCase() + part.slice(1)
      : ''))
    .join(' ')
}

interface IndexedLucideCatalog {
  readonly byName: ReadonlyMap<string, PickerIconItem>
  readonly allItems: readonly PickerIconItem[]
}

const indexedCatalogCache = new WeakMap<readonly LucideCatalogEntry[], IndexedLucideCatalog>()

function getIndexedLucideCatalog(entries: readonly LucideCatalogEntry[] | null): IndexedLucideCatalog | null {
  if (!entries)
    return null
  const cached = indexedCatalogCache.get(entries)
  if (cached)
    return cached
  const byName = new Map<string, PickerIconItem>()
  const lucideItems: PickerIconItem[] = []
  for (const entry of entries) {
    const item: PickerIconItem = {
      id: entry.id,
      label: formatLucideLabel(entry.name),
      searchText: `${entry.name} ${entry.name.replaceAll('-', ' ')} ${entry.aliases}`,
    }
    byName.set(entry.name, item)
    lucideItems.push(item)
  }
  const built: IndexedLucideCatalog = {
    byName,
    allItems: [...builtInItems, ...lucideItems],
  }
  indexedCatalogCache.set(entries, built)
  return built
}

export interface WorkerAppearanceDialogProps {
  workerId: string
  workerName: string
  online: boolean
  onClose: () => void
}

export const WorkerAppearanceDialog: Component<WorkerAppearanceDialogProps> = (props) => {
  const initialAppearance = untrack(() => workerInfoStore.getAppearance(props.workerId))
  const workerOs = () => workerInfoStore.getOs(props.workerId)
  const osDefaultIcon = () => defaultIconForOs(workerOs())

  const [selectedIcon, setSelectedIcon] = createSignal<string>(
    initialAppearance?.icon || osDefaultIcon(),
  )
  const [selectedColor, setSelectedColor] = createSignal<WorkerColor>(
    initialAppearance?.color ?? WorkerColor.BLUE,
  )
  const [category, setCategory] = createSignal<IconCategory>('suggested')
  const [query, setQuery] = createSignal('')
  const [catalogError, setCatalogError] = createSignal(false)

  let searchInputRef: HTMLInputElement | undefined
  let iconScroll!: HTMLDivElement
  let iconGridRef!: HTMLDivElement
  const swatchRefs = new Map<WorkerColor, HTMLButtonElement>()
  const tileRefs = new Map<string, HTMLButtonElement>()

  const submit = useDialogSubmit({ fallback: 'Failed to update Worker appearance' })

  const requestCatalog = () => {
    setCatalogError(false)
    void loadLucideCatalog().catch(() => {
      setCatalogError(true)
    })
  }

  onMount(() => {
    if (getLoadedLucideCatalog() === null)
      requestCatalog()
  })

  const catalogLoaded = () => getLoadedLucideCatalog() !== null
  const indexedCatalog = createMemo(() => getIndexedLucideCatalog(getLoadedLucideCatalog()))
  const allItems = (): readonly PickerIconItem[] => indexedCatalog()?.allItems ?? builtInItems

  const categoryItems = createMemo<readonly PickerIconItem[]>(() => {
    const map = indexedCatalog()?.byName
    const pick = (names: readonly string[]): PickerIconItem[] => {
      if (!map)
        return []
      const out: PickerIconItem[] = []
      for (const name of names) {
        const item = map.get(name)
        if (item)
          out.push(item)
      }
      return out
    }
    switch (category()) {
      case 'suggested':
        return [...suggestedItems, ...pick(SUGGESTED_LUCIDE_NAMES)]
      case 'os-devices':
        return [...deviceItems, ...pick(OS_DEVICE_LUCIDE_NAMES)]
      case 'server-cloud':
        return [...platformItems, ...pick(SERVER_CLOUD_LUCIDE_NAMES)]
      case 'all':
        return allItems()
    }
  })

  const matchingItems = createMemo<readonly PickerIconItem[]>(() => {
    const words = searchWords(query())
    if (words.length === 0)
      return categoryItems()
    // Search every pack even when a category is selected.
    return allItems().filter(item => matchesWords(words, item.label, item.searchText))
  })

  const visibleItems = createMemo(() => matchingItems().slice(0, MAX_VISIBLE_ICONS))
  const truncatedCount = () => Math.max(0, matchingItems().length - visibleItems().length)

  createEffect(on([category, query], () => {
    iconScroll.scrollTop = 0
  }))

  const handleRandomColor = () => {
    const pool = WORKER_COLORS_RANDOM_ELIGIBLE.filter(c => c !== selectedColor())
    const choices = pool.length > 0
      ? pool
      : WORKER_COLORS_RANDOM_ELIGIBLE
    const next = choices[Math.floor(Math.random() * choices.length)]!
    setSelectedColor(next)
  }

  const handleResetOsDefault = () => {
    setSelectedIcon(osDefaultIcon())
  }

  const handleSwatchKeyDown = (event: KeyboardEvent) => {
    const next = nextRovingValue(WORKER_COLORS_ORDERED, selectedColor(), event)
    if (next === undefined)
      return
    event.preventDefault()
    setSelectedColor(next.value)
    swatchRefs.get(next.value)?.focus()
  }

  const handleGridKeyDown = (event: KeyboardEvent, index: number) => {
    const items = visibleItems()
    if (items.length === 0)
      return
    // CSS resolves auto-fill into one track per column.
    const columns = () => getComputedStyle(iconGridRef).gridTemplateColumns.trim().split(/\s+/).length
    let nextIndex: number
    switch (event.key) {
      case 'ArrowRight':
        nextIndex = Math.min(items.length - 1, index + 1)
        break
      case 'ArrowLeft':
        nextIndex = Math.max(0, index - 1)
        break
      case 'ArrowDown':
        nextIndex = Math.min(items.length - 1, index + columns())
        break
      case 'ArrowUp':
        nextIndex = Math.max(0, index - columns())
        break
      case 'Home':
        nextIndex = 0
        break
      case 'End':
        nextIndex = items.length - 1
        break
      default:
        return
    }
    if (nextIndex === index || nextIndex < 0)
      return
    event.preventDefault()
    const target = items[nextIndex]
    if (!target)
      return
    setSelectedIcon(target.id)
    tileRefs.get(target.id)?.focus()
  }

  const handleSubmit = submit.formHandler(
    () => submit.pending() || !props.online,
    async () => {
      await syncRemoteWorkerAppearance({
        workerId: props.workerId,
        icon: selectedIcon(),
        color: selectedColor(),
        online: props.online,
      })
      props.onClose()
    },
  )

  return (
    <Dialog
      title="Customize Worker"
      busy={submit.pending()}
      onClose={props.onClose}
      initialFocus={() => searchInputRef}
      data-testid="worker-appearance-dialog"
    >
      <form onSubmit={handleSubmit}>
        <section class={styles.form}>
          <div class={styles.previewCard} data-testid="worker-appearance-preview">
            <div class={styles.previewIdentity}>
              <WorkerRef
                workerId={props.workerId}
                icon={selectedIcon()}
                color={selectedColor()}
                label={props.workerName}
                size="md"
                labelClass={styles.previewWorkerName}
              />
              <span class={styles.previewSampleRow}>
                <CheckoutRef
                  kind="worktree"
                  workerId={props.workerId}
                  workerIconOverride={selectedIcon()}
                  workerColorOverride={selectedColor()}
                  label="feature/auth"
                  size="xs"
                  showWorker
                />
              </span>
            </div>
            <button
              type="button"
              class={`outline small ${styles.inlineButton}`}
              disabled={submit.pending() || selectedIcon() === osDefaultIcon()}
              onClick={handleResetOsDefault}
              data-testid="worker-appearance-reset-os"
            >
              <Icon icon={RotateCcw} size="xs" />
              Reset to OS Default
            </button>
          </div>

          <div class={styles.section}>
            <div class={styles.sectionHeader}>
              <span class={styles.sectionLabel}>Color</span>
              <button
                type="button"
                class={`outline small ${styles.inlineButton}`}
                disabled={submit.pending()}
                onClick={handleRandomColor}
                data-testid="worker-appearance-random-color"
              >
                <Icon icon={Shuffle} size="xs" />
                Random
              </button>
            </div>
            <div
              class={styles.swatchRow}
              role="radiogroup"
              aria-label="Worker color"
              onKeyDown={handleSwatchKeyDown}
            >
              <For each={WORKER_COLORS_ORDERED}>
                {(color) => {
                  const slug = workerColorSlug(color)
                  const label = WORKER_COLOR_LABEL[color]
                  const isSelected = () => selectedColor() === color
                  return (
                    <Tooltip text={label} showWhen="always">
                      <button
                        ref={(el) => {
                          swatchRefs.set(color, el)
                          onCleanup(() => {
                            if (swatchRefs.get(color) === el)
                              swatchRefs.delete(color)
                          })
                        }}
                        type="button"
                        role="radio"
                        aria-checked={isSelected()}
                        aria-label={label}
                        tabIndex={isSelected()
                          ? 0
                          : -1}
                        disabled={submit.pending()}
                        class={`${styles.swatch} ${styles.swatchBg[slug]}`}
                        data-testid={`worker-color-swatch-${slug}`}
                        onClick={() => setSelectedColor(color)}
                      >
                        <Show when={isSelected()}>
                          <Icon icon={Check} size="xs" />
                        </Show>
                      </button>
                    </Tooltip>
                  )
                }}
              </For>
            </div>
          </div>

          <div class={styles.section}>
            <div class={styles.sectionHeader}>
              <span class={styles.sectionLabel}>Icon</span>
              <div class={styles.categories} style={{ visibility: query().trim() ? 'hidden' : undefined }}>
                <PillGroup
                  label="Icon category"
                  options={CATEGORY_OPTIONS}
                  selectedKey={category()}
                  onSelect={setCategory}
                  small
                  subtle
                  disabled={submit.pending()}
                />
              </div>
            </div>

            <div class={styles.iconBrowser}>
              <div class={styles.searchWrap}>
                <Icon icon={Search} size="xs" class={styles.searchIcon} />
                <input
                  ref={(el) => { searchInputRef = el }}
                  type="search"
                  class={styles.searchInput}
                  placeholder="Search icons…"
                  aria-label="Search icons"
                  value={query()}
                  disabled={submit.pending()}
                  data-testid="worker-icon-search"
                  onInput={e => setQuery(e.currentTarget.value)}
                />
                <Show when={query().length > 0}>
                  <IconButton
                    icon={X}
                    iconSize="xs"
                    size="md"
                    class={styles.clearButton}
                    title="Clear Search"
                    state={submit.pending()
                      ? IconButtonState.Disabled
                      : IconButtonState.Enabled}
                    onClick={() => {
                      setQuery('')
                      searchInputRef?.focus()
                    }}
                  />
                </Show>
              </div>

              <div ref={iconScroll} class={styles.iconGridScroll}>
                <Show
                  when={visibleItems().length > 0}
                  fallback={(
                    <div class={styles.emptyState} data-testid="worker-icon-empty">
                      <Show
                        when={catalogError()}
                        fallback={catalogLoaded()
                          ? 'No icons match your search.'
                          : 'Loading icons…'}
                      >
                        <span>Failed to load icon catalog.</span>
                        {' '}
                        <button
                          type="button"
                          class="outline small"
                          onClick={requestCatalog}
                          data-testid="worker-icon-retry"
                        >
                          Retry
                        </button>
                      </Show>
                    </div>
                  )}
                >
                  <div
                    ref={iconGridRef}
                    class={styles.iconGrid}
                    role="radiogroup"
                    aria-label="Worker icon"
                  >
                    <For each={visibleItems()}>
                      {(item, index) => {
                        const { observe, revealed } = createRevealed({ waitForViewport: true })
                        const isSelected = () => selectedIcon() === item.id
                        return (
                          <Tooltip text={item.label} showWhen="always">
                            <button
                              ref={(el) => {
                                observe(el)
                                tileRefs.set(item.id, el)
                                onCleanup(() => {
                                  if (tileRefs.get(item.id) === el)
                                    tileRefs.delete(item.id)
                                })
                              }}
                              type="button"
                              role="radio"
                              aria-checked={isSelected()}
                              aria-label={item.label}
                              tabIndex={isSelected() || (index() === 0 && !visibleItems().some(i => i.id === selectedIcon()))
                                ? 0
                                : -1}
                              disabled={submit.pending()}
                              class={styles.iconTile}
                              data-testid={`worker-icon-option-${item.id}`}
                              onClick={() => setSelectedIcon(item.id)}
                              onKeyDown={e => handleGridKeyDown(e, index())}
                            >
                              <Show when={revealed()}>
                                <WorkerIcon icon={item.id} color={selectedColor()} size="md" />
                              </Show>
                            </button>
                          </Tooltip>
                        )
                      }}
                    </For>
                  </div>
                  <Show when={truncatedCount() > 0}>
                    <div class={styles.gridHint} data-testid="worker-icon-truncated">
                      {`Showing first ${MAX_VISIBLE_ICONS} of ${matchingItems().length} icons — type to narrow search.`}
                    </div>
                  </Show>
                </Show>
              </div>
            </div>
          </div>

          <Show when={submit.error()}>
            {err => (
              <p class={styles.errorText} role="alert" data-testid="worker-appearance-error">
                {err()}
              </p>
            )}
          </Show>
        </section>
        <footer class={actionsFooter}>
          <button
            type="button"
            class="outline"
            disabled={submit.pending()}
            onClick={() => props.onClose()}
          >
            Cancel
          </button>
          <button
            type="submit"
            disabled={submit.pending() || !props.online}
            data-testid="worker-appearance-save"
          >
            Save
          </button>
        </footer>
      </form>
    </Dialog>
  )
}
