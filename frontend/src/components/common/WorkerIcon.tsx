import type { LucideIcon } from 'lucide-solid'
import type { Accessor, Component } from 'solid-js'
import type { IconSizeName } from '~/components/common/Icon'
import type { LucideCatalogEntry } from '~/generated/lucide-catalog'
import Server from 'lucide-solid/icons/server'
import { createMemo, createSignal } from 'solid-js'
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
import { workerBrands } from './workerBrands'
import * as styles from './WorkerIcon.css'

type Catalog = readonly LucideCatalogEntry[]

async function importCatalog(): Promise<Catalog> {
  return (await import('~/generated/lucide-catalog')).LUCIDE_ICON_CATALOG
}

const lazyIcons = new Map<string, Accessor<LucideIcon>>()
let catalogLoader = importCatalog
let catalogPromise: Promise<Catalog> | undefined
const [loadedCatalog, setLoadedCatalog] = createSignal<{
  entries: Catalog
  byId: ReadonlyMap<string, LucideCatalogEntry>
} | null>(null)

export function getLoadedLucideCatalog(): Catalog | null {
  return loadedCatalog()?.entries ?? null
}

/** Search and icon rendering share an index. Each entry imports its own icon. */
export function loadLucideCatalog(): Promise<Catalog> {
  if (!catalogPromise) {
    const pending = catalogLoader().then((catalog) => {
      if (catalogPromise === pending)
        setLoadedCatalog({ entries: catalog, byId: new Map(catalog.map(entry => [entry.id, entry])) })
      return catalog
    }).catch((err: unknown) => {
      if (catalogPromise === pending)
        catalogPromise = undefined
      throw err
    })
    catalogPromise = pending
  }
  return catalogPromise
}

export function setLucideCatalogLoaderForTests(loader = importCatalog): void {
  catalogLoader = loader
  catalogPromise = undefined
  setLoadedCatalog(null)
  lazyIcons.clear()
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

// The automatic OS icons and the fallback are always available.
const builtInIcons = new Map<string, LucideIcon>([
  [WORKER_OS_ICON_LINUX, OsLinuxIcon],
  [WORKER_OS_ICON_DARWIN, OsMacosIcon],
  [WORKER_OS_ICON_WINDOWS, OsWindowsIcon],
  [WORKER_OS_ICON_FALLBACK, Server],
])

const brands = new Map(Object.entries(workerBrands))

async function loadBrand(load: () => Promise<{ default: string }>): Promise<LucideIcon> {
  const { default: path } = await load()
  return props => (
    <SvgIconFrame {...props}>
      <path d={path} />
    </SvgIconFrame>
  )
}

/** Preload an assigned icon or share its signal with every mounted copy. */
export function preloadWorkerIcon(id: string): LucideIcon {
  const builtin = builtInIcons.get(id)
  if (builtin)
    return builtin
  const cached = lazyIcons.get(id)
  if (cached)
    return cached()

  const brand = brands.get(id)
  let pending: Promise<LucideIcon>
  if (brand) {
    pending = loadBrand(brand.load)
  }
  else {
    if (!id.startsWith(WORKER_ICON_PREFIX_LUCIDE))
      return Server
    const catalog = loadedCatalog()
    if (!catalog) {
      // Mounted icons react to the index. A preload can precede the first mount.
      void loadLucideCatalog().then(() => preloadWorkerIcon(id)).catch(() => {})
      return Server
    }
    const entry = catalog.byId.get(id)
    if (!entry)
      return Server
    pending = entry.load().then(mod => mod.default)
  }

  const icon = createIconSignal(id, pending)
  lazyIcons.set(id, icon)
  return icon()
}

function createIconSignal(id: string, pending: Promise<LucideIcon>): Accessor<LucideIcon> {
  const [icon, setIcon] = createSignal<LucideIcon>(Server)
  void pending.then(component => setIcon(() => component)).catch(() => {
    // Keep the server fallback and let the next request retry.
    if (lazyIcons.get(id) === icon)
      lazyIcons.delete(id)
  })
  return icon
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

  const colorSlug = () => workerColorSlug(color())

  const combinedClass = () => [
    styles.icon,
    styles.colorClass[colorSlug()],
    props.class,
  ].filter(Boolean).join(' ')

  const a11yProps = () => (props.label
    ? { 'role': 'img' as const, 'aria-label': props.label }
    : {})

  const iconComponent = createMemo(() => preloadWorkerIcon(iconId()))
  const testIdProps = () => ({
    'data-testid': props['data-testid'] ?? 'worker-icon',
    'data-worker-icon': iconId(),
    'data-worker-color': colorSlug(),
    'data-worker-icon-ready': iconComponent() !== Server || iconId() === WORKER_OS_ICON_FALLBACK,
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
