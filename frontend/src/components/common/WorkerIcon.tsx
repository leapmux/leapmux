import type { LucideProps } from 'lucide-solid'
import type { Component } from 'solid-js'
import type { IconSizeName } from '~/components/common/Icon'
import type { LucideCatalogEntry, LucideSvgNode } from '~/generated/lucide-catalog'
import Server from 'lucide-solid/icons/server'
import { createEffect, createSignal, For, Match, splitProps, Switch } from 'solid-js'
import {
  WORKER_OS_ICON_DARWIN,
  WORKER_OS_ICON_FALLBACK,
  WORKER_OS_ICON_LINUX,
  WORKER_OS_ICON_WINDOWS,
} from '~/generated/contracts/worker-appearance'
import { WorkerColor } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { iconSize } from '~/styles/tokens'
import { workerColorSlug } from '~/styles/workerPalette'
import { Icon } from './Icon'
import { OsLinuxIcon, OsMacosIcon, OsWindowsIcon } from './OsIcons'
import { SvgIconFrame } from './SvgIconFrame'
import * as styles from './WorkerIcon.css'

export interface LoadedLucideCatalog {
  readonly catalog: readonly LucideCatalogEntry[]
  readonly nodes: ReadonlyMap<string, readonly LucideSvgNode[]>
}

let catalogPromise: Promise<LoadedLucideCatalog> | undefined
const [loadedNodes, setLoadedNodes] = createSignal<ReadonlyMap<string, readonly LucideSvgNode[]> | null>(null)
const [loadedCatalog, setLoadedCatalog] = createSignal<readonly LucideCatalogEntry[] | null>(null)

/**
 * Lazy-load the generated Lucide SVG catalog once per session. Multiple
 * simultaneous callers share the same promise and trigger a single reactive
 * update once resolved.
 */
export function loadLucideCatalog(): Promise<LoadedLucideCatalog> {
  if (!catalogPromise) {
    catalogPromise = import('~/generated/lucide-catalog').then((mod) => {
      const loaded: LoadedLucideCatalog = {
        catalog: mod.LUCIDE_ICON_CATALOG,
        nodes: mod.LUCIDE_ICON_NODES,
      }
      setLoadedNodes(() => loaded.nodes)
      setLoadedCatalog(() => loaded.catalog)
      return loaded
    })
  }
  return catalogPromise
}

/** Reactive snapshot of the loaded Lucide catalog, or null while loading. */
export function getLoadedLucideCatalog(): readonly LucideCatalogEntry[] | null {
  return loadedCatalog()
}

/** Map a Worker's OS (`linux`, `darwin`, `windows`) to its default prefixed icon ID. */
export function defaultIconForOs(os: string | undefined): string {
  switch (os?.trim().toLowerCase()) {
    case 'linux':
      return WORKER_OS_ICON_LINUX
    case 'darwin':
    case 'macos':
      return WORKER_OS_ICON_DARWIN
    case 'windows':
      return WORKER_OS_ICON_WINDOWS
    default:
      return WORKER_OS_ICON_FALLBACK
  }
}

/** Resolve an explicit or persisted Worker icon ID, falling back to the OS default. */
export function resolveWorkerIconId(icon: string | undefined, os: string | undefined): string {
  const trimmed = icon?.trim()
  if (trimmed)
    return trimmed
  return defaultIconForOs(os)
}

function isBuiltInIconId(iconId: string): boolean {
  return (
    iconId === WORKER_OS_ICON_LINUX
    || iconId === WORKER_OS_ICON_DARWIN
    || iconId === WORKER_OS_ICON_WINDOWS
    || iconId === WORKER_OS_ICON_FALLBACK
  )
}

function DynamicLucideSvg(props: LucideProps & { nodes: readonly LucideSvgNode[] }) {
  const [local, rest] = splitProps(props, ['nodes'])
  return (
    <SvgIconFrame {...rest}>
      <For each={local.nodes}>
        {([tag, attrs]) => (
          <Switch>
            <Match when={tag === 'path'}>
              <path {...attrs} />
            </Match>
            <Match when={tag === 'circle'}>
              <circle {...attrs} />
            </Match>
            <Match when={tag === 'rect'}>
              <rect {...attrs} />
            </Match>
            <Match when={tag === 'line'}>
              <line {...attrs} />
            </Match>
            <Match when={tag === 'polyline'}>
              <polyline {...attrs} />
            </Match>
            <Match when={tag === 'polygon'}>
              <polygon {...attrs} />
            </Match>
            <Match when={tag === 'ellipse'}>
              <ellipse {...attrs} />
            </Match>
          </Switch>
        )}
      </For>
    </SvgIconFrame>
  )
}

export interface WorkerIconProps {
  /** Worker ID to read appearance and OS reactively from `workerInfoStore`. */
  'workerId'?: string | undefined
  /** Explicit icon ID override (`os:linux`, `lucide:rocket`, ...). */
  'icon'?: string
  /** Explicit theme palette color override. */
  'color'?: WorkerColor
  /** Explicit OS override when `workerId` is absent or uncached. */
  'os'?: string
  'size': IconSizeName
  'class'?: string
  /**
   * Accessible name for standalone icons. Omit for decorative icons beside a
   * visible Worker name so the SVG stays `aria-hidden="true"`.
   */
  'label'?: string
  'data-testid'?: string
}

export const WorkerIcon: Component<WorkerIconProps> = (props) => {
  const appearance = () => (props.workerId
    ? workerInfoStore.getAppearance(props.workerId)
    : null)
  const resolvedOs = () => props.os ?? (props.workerId
    ? workerInfoStore.getOs(props.workerId)
    : undefined)
  const iconId = () => resolveWorkerIconId(props.icon ?? appearance()?.icon, resolvedOs())
  const color = () => props.color ?? appearance()?.color ?? WorkerColor.NEUTRAL

  // Trigger the lazy Lucide catalog load on demand whenever a non-built-in
  // `lucide:*` icon is requested.
  createEffect(() => {
    const id = iconId()
    if (!isBuiltInIconId(id) && id.startsWith('lucide:') && loadedNodes() === null)
      void loadLucideCatalog()
  })

  const colorStyleClass = () => {
    const slug = workerColorSlug(color()) as keyof typeof styles.colorClass
    return styles.colorClass[slug] ?? styles.colorClass.neutral
  }

  const combinedClass = () => [
    styles.icon,
    colorStyleClass(),
    props.class,
  ].filter(Boolean).join(' ')

  const a11yProps = () => (props.label
    ? { 'role': 'img' as const, 'aria-label': props.label }
    : {})

  const testIdProps = () => ({
    'data-testid': props['data-testid'] ?? 'worker-icon',
    'data-worker-icon': iconId(),
    'data-worker-color': workerColorSlug(color()),
  })

  const px = () => iconSize[props.size]
  const dynamicNodes = () => loadedNodes()?.get(iconId())

  return (
    <Switch
      fallback={(
        <Icon
          icon={Server}
          size={props.size}
          class={combinedClass()}
          {...a11yProps()}
          {...testIdProps()}
        />
      )}
    >
      <Match when={iconId() === WORKER_OS_ICON_LINUX}>
        <Icon
          icon={OsLinuxIcon}
          size={props.size}
          class={combinedClass()}
          {...a11yProps()}
          {...testIdProps()}
        />
      </Match>
      <Match when={iconId() === WORKER_OS_ICON_DARWIN}>
        <Icon
          icon={OsMacosIcon}
          size={props.size}
          class={combinedClass()}
          {...a11yProps()}
          {...testIdProps()}
        />
      </Match>
      <Match when={iconId() === WORKER_OS_ICON_WINDOWS}>
        <Icon
          icon={OsWindowsIcon}
          size={props.size}
          class={combinedClass()}
          {...a11yProps()}
          {...testIdProps()}
        />
      </Match>
      <Match when={dynamicNodes()}>
        {nodes => (
          <DynamicLucideSvg
            nodes={nodes()}
            size={px()}
            class={combinedClass()}
            style={{ 'flex-shrink': '0', 'min-width': `${px()}px`, 'min-height': `${px()}px` }}
            {...a11yProps()}
            {...testIdProps()}
          />
        )}
      </Match>
    </Switch>
  )
}
