import type { LucideProps } from 'lucide-solid'
import { SvgIconFrame } from './SvgIconFrame'

/**
 * Custom 24x24 stroke icons for operating systems (`os:linux`, `os:macos`,
 * `os:windows`) drawn in Lucide's visual grammar (2px stroke, rounded caps and
 * joins) via `SvgIconFrame`.
 */

export function OsLinuxIcon(props: LucideProps) {
  return (
    <SvgIconFrame {...props}>
      <path d="M12 3a4.8 4.8 0 0 1 4.8 4.8c0 1.1.1 1.9.5 2.8.5 1.1.7 2.3.7 3.8 0 3.2-2.4 5.4-6 5.4s-6-2.2-6-5.4c0-1.5.2-2.7.7-3.8.4-.9.5-1.7.5-2.8A4.8 4.8 0 0 1 12 3Z" />
      <path d="M7.1 10.3C5.2 11.4 4 13.4 4 15.7" />
      <path d="M16.9 10.3c1.9 1.1 3.1 3.1 3.1 5.4" />
      <path d="M9.6 7.4h.01" />
      <path d="M14.4 7.4h.01" />
      <path d="M10.4 10.6 12 12l1.6-1.4" />
      <path d="M6.5 20.7h3.5" />
      <path d="M14 20.7h3.5" />
    </SvgIconFrame>
  )
}

export function OsMacosIcon(props: LucideProps) {
  return (
    <SvgIconFrame {...props}>
      <path d="M12 6.5c.3-1.8 1.5-3.2 3.2-3.5" />
      <path d="M17.8 10.2c-1.1.8-1.8 2-1.8 3.3 0 1.5.9 2.8 2.2 3.4-.5 1.5-1.4 3.1-2.8 3.9-.9.5-1.6.2-2.4-.1-.7-.3-1.3-.3-2 0-.8.3-1.5.6-2.4.1-2.2-1.3-3.8-4.5-3.8-7.6 0-3.2 2-5.4 4.5-5.4 1.1 0 2 .5 2.7.5.7 0 1.7-.5 2.9-.5 1.1 0 2.2.5 2.9 1.4Z" />
    </SvgIconFrame>
  )
}

export function OsWindowsIcon(props: LucideProps) {
  return (
    <SvgIconFrame {...props}>
      <path d="M4 6.5 20 4v16L4 17.5Z" />
      <path d="M11 5.4v13.2" />
      <path d="M4 12h16" />
    </SvgIconFrame>
  )
}
