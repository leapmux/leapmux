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
      <path d="M12 2.5a5.5 5.5 0 0 1 5.5 5.5c0 2.5 1.5 3.5 1.5 6.5a7 6 0 0 1-14 0c0-3 1.5-4 1.5-6.5A5.5 5.5 0 0 1 12 2.5Z" />
      <path d="M6 10Q2.5 12.5 2.5 16M18 10Q21.5 12.5 21.5 16" />
      <path d="M9.5 7.5h.01M14.5 7.5h.01" />
      <path d="M10 10.5l2 1.5 2-1.5" />
      <path d="M6 21.5h4M14 21.5h4" />
    </SvgIconFrame>
  )
}

export function OsMacosIcon(props: LucideProps) {
  return (
    <SvgIconFrame {...props}>
      <path d="M12 6.5Q12.5 3 15.5 2" />
      <path d="M19.5 8.5a4.5 4.5 0 0 0 .5 8C19 19 17.5 21.5 15.5 21.5c-1 0-2-.8-3.5-.8s-2.5.8-3.5.8C6.5 21.5 4 16.5 4 12.5 4 8.5 6.5 6 9 6c1.5 0 2 .7 3 .7S14 6 15.5 6c2 0 3.5 1 4 2.5Z" />
    </SvgIconFrame>
  )
}

export function OsWindowsIcon(props: LucideProps) {
  return (
    <SvgIconFrame {...props}>
      <path d="M2.5 5.5 21.5 2.5v19l-19-3Z" />
      <path d="M10.8 4.2v15.6" />
      <path d="M2.5 12h19" />
    </SvgIconFrame>
  )
}
