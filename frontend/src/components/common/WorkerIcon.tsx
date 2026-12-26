import type { LucideIcon, LucideProps } from 'lucide-solid'
import type { Component, JSX } from 'solid-js'
import type { IconSizeName } from '~/components/common/Icon'
import type { LucideCatalogEntry, LucideSvgNode } from '~/generated/lucide-catalog'
import Server from 'lucide-solid/icons/server'
import { createEffect, createMemo, createSignal, splitProps } from 'solid-js'
import {
  WORKER_ICON_PREFIX_LUCIDE,
  WORKER_OS_ICON_DARWIN,
  WORKER_OS_ICON_FALLBACK,
  WORKER_OS_ICON_LINUX,
  WORKER_OS_ICON_WINDOWS,
} from '~/generated/contracts/worker-appearance'
import { WorkerColor } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { workerInfoStore } from '~/stores/workerInfo.store'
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
const [loadedCatalog, setLoadedCatalog] = createSignal<LoadedLucideCatalog | null>(null)

let catalogLoader: () => Promise<LoadedLucideCatalog> = () =>
  import('~/generated/lucide-catalog').then(mod => ({
    catalog: mod.LUCIDE_ICON_CATALOG,
    nodes: mod.LUCIDE_ICON_NODES,
  }))

/**
 * Lazy-load the generated Lucide SVG catalog once per session. Multiple
 * simultaneous callers share the same promise and trigger a single reactive
 * update once resolved. A failed load clears the cached promise so a retry
 * can succeed.
 */
export function loadLucideCatalog(): Promise<LoadedLucideCatalog> {
  if (!catalogPromise) {
    const pending = catalogLoader()
      .then((loaded) => {
        setLoadedCatalog(() => loaded)
        return loaded
      })
      .catch((err: unknown) => {
        if (catalogPromise === pending)
          catalogPromise = undefined
        throw err
      })
    catalogPromise = pending
  }
  return catalogPromise
}

/** Test-only hook to reset or override the lazy Lucide catalog loader. */
export function setLucideCatalogLoaderForTests(loader?: () => Promise<LoadedLucideCatalog>): void {
  catalogPromise = undefined
  setLoadedCatalog(null)
  catalogLoader = loader ?? (() =>
    import('~/generated/lucide-catalog').then(mod => ({
      catalog: mod.LUCIDE_ICON_CATALOG,
      nodes: mod.LUCIDE_ICON_NODES,
    })))
}

/** Reactive snapshot of the loaded Lucide catalog, or null while loading. */
export function getLoadedLucideCatalog(): readonly LucideCatalogEntry[] | null {
  return loadedCatalog()?.catalog ?? null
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

const BUILTIN_OS_ICONS: Readonly<Record<string, LucideIcon>> = {
  [WORKER_OS_ICON_LINUX]: OsLinuxIcon,
  [WORKER_OS_ICON_DARWIN]: OsMacosIcon,
  [WORKER_OS_ICON_WINDOWS]: OsWindowsIcon,
}

function renderSvgNode([tag, attrs]: LucideSvgNode): JSX.Element {
  switch (tag) {
    case 'path':
      return <path {...attrs} />
    case 'circle':
      return <circle {...attrs} />
    case 'rect':
      return <rect {...attrs} />
    case 'line':
      return <line {...attrs} />
    case 'polyline':
      return <polyline {...attrs} />
    case 'polygon':
      return <polygon {...attrs} />
    case 'ellipse':
      return <ellipse {...attrs} />
    default:
      return null
  }
}

function DynamicLucideSvg(props: LucideProps & { nodes: readonly LucideSvgNode[] }) {
  const [local, rest] = splitProps(props, ['nodes'])
  return (
    <SvgIconFrame {...rest}>
      {local.nodes.map(renderSvgNode)}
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
  const iconId = createMemo(() => {
    const explicit = (props.icon ?? appearance()?.icon)?.trim()
    if (explicit)
      return explicit
    const os = props.os ?? (props.workerId
      ? workerInfoStore.getOs(props.workerId)
      : undefined)
    return defaultIconForOs(os)
  })
  const color = createMemo(() => props.color ?? appearance()?.color ?? WorkerColor.NEUTRAL)

  // Trigger the lazy Lucide catalog load on demand whenever a non-built-in
  // `lucide:*` icon is requested.
  createEffect(() => {
    const id = iconId()
    if (!isBuiltInIconId(id) && id.startsWith(WORKER_ICON_PREFIX_LUCIDE) && loadedCatalog() === null)
      void loadLucideCatalog().catch(() => {})
  })

  const colorSlug = () => workerColorSlug(color())

  const combinedClass = () => [
    styles.icon,
    styles.colorClass[colorSlug()],
    props.class,
  ].filter(Boolean).join(' ')

  const a11yProps = () => (props.label
    ? { 'role': 'img' as const, 'aria-label': props.label }
    : {})

  const testIdProps = () => ({
    'data-testid': props['data-testid'] ?? 'worker-icon',
    'data-worker-icon': iconId(),
    'data-worker-color': colorSlug(),
  })

  const iconComponent = createMemo<LucideIcon>(() => {
    const id = iconId()
    const builtin = BUILTIN_OS_ICONS[id]
    if (builtin)
      return builtin
    const staticNodes = loadedCatalog()?.nodes.get(id)
    if (staticNodes)
      return (iconProps: LucideProps) => <DynamicLucideSvg nodes={staticNodes} {...iconProps} />
    return Server
  })

  return (
    <Icon
      icon={iconComponent()}
      size={props.size}
      class={combinedClass()}
      {...a11yProps()}
      {...testIdProps()}
    />
  )
}
