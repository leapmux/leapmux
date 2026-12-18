import type { JSX } from 'solid-js'
import { iconStyle } from './iconStyle'

// The Grok Build editor and agent both use the Cursor cube.
export function GrokBuildIcon(props: { size: number, class?: string }): JSX.Element {
  return (
    <svg
      fill="var(--lm-icon-monochrome)"
      fill-rule="evenodd"
      height={props.size}
      width={props.size}
      viewBox="-2 -2 28 28"
      xmlns="http://www.w3.org/2000/svg"
      class={props.class}
      style={iconStyle(props.size)}
    >
      <path d="M22.106 5.68 12.5.135a.998.998 0 0 0-.998 0L1.893 5.68a.84.84 0 0 0-.419.726v11.186c0 .3.16.577.42.727l9.607 5.547a.999.999 0 0 0 .998 0l9.608-5.547a.84.84 0 0 0 .42-.727V6.407a.84.84 0 0 0-.42-.726zm-.603 1.176L12.228 22.92c-.063.108-.228.064-.228-.061V12.34a.59.59 0 0 0-.295-.51l-9.11-5.26c-.107-.062-.063-.228.062-.228h18.55c.264 0 .428.286.296.514z" />
    </svg>
  )
}
