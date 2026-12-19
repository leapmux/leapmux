// The marks from @lobehub/icons use the MIT license in NOTICE.md.
// ZCode and Oh My Pi use their project marks. See README.md and
// https://leapmux.dev/docs/reference/legal/ for the trademark notice.
import type { JSX } from 'solid-js'
import type { NativeProviderMark } from './nativeProviderMarks'
import Bot from 'lucide-solid/icons/bot'
import { createUniqueId, For, Match, Show, Switch } from 'solid-js'
import { PROVIDER_DISPLAY_NAME } from '~/generated/contracts/providers'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { GrokBuildIcon } from './GrokBuildIcon'
import { iconStyle } from './iconStyle'
import { NATIVE_PROVIDER_MARKS } from './nativeProviderMarks'

// The labels are generated from contracts/providers.json -- the same file the
// Go side's agentlabels.DisplayName reads -- so the CLI envelope, the log
// lines, and this picker render one vocabulary.
export function agentProviderLabel(provider?: AgentProvider): string {
  return PROVIDER_DISPLAY_NAME[provider ?? AgentProvider.UNSPECIFIED] ?? 'Unknown'
}

function ClaudeCodeIcon(props: { size: number, class?: string }): JSX.Element {
  return (
    <svg
      fill-rule="evenodd"
      clip-rule="evenodd"
      height={props.size}
      width={props.size}
      viewBox="0 0 24 24"
      xmlns="http://www.w3.org/2000/svg"
      class={props.class}
      style={iconStyle(props.size)}
    >
      <path fill="#D97757" d="M20.998 10.949H24v3.102h-3v3.028h-1.487V20H18v-2.921h-1.487V20H15v-2.921H9V20H7.488v-2.921H6V20H4.487v-2.921H3V14.05H0V10.95h3V5h17.998v5.949zM6 10.949h1.488V8.102H6v2.847zm10.51 0H18V8.102h-1.49v2.847z" />
    </svg>
  )
}

function CodexIcon(props: { size: number, class?: string }): JSX.Element {
  const gradId = createUniqueId()
  return (
    <svg
      height={props.size}
      width={props.size}
      viewBox="0 0 24 24"
      xmlns="http://www.w3.org/2000/svg"
      class={props.class}
      style={iconStyle(props.size)}
    >
      <path d="M9.064 3.344a4.578 4.578 0 012.285-.312c1 .115 1.891.54 2.673 1.275.01.01.024.017.037.021a.09.09 0 00.043 0 4.55 4.55 0 013.046.275l.047.022.116.057a4.581 4.581 0 012.188 2.399c.209.51.313 1.041.315 1.595a4.24 4.24 0 01-.134 1.223.123.123 0 00.03.115c.594.607.988 1.33 1.183 2.17.289 1.425-.007 2.71-.887 3.854l-.136.166a4.548 4.548 0 01-2.201 1.388.123.123 0 00-.081.076c-.191.551-.383 1.023-.74 1.494-.9 1.187-2.222 1.846-3.711 1.838-1.187-.006-2.239-.44-3.157-1.302a.107.107 0 00-.105-.024c-.388.125-.78.143-1.204.138a4.441 4.441 0 01-1.945-.466 4.544 4.544 0 01-1.61-1.335c-.152-.202-.303-.392-.414-.617a5.81 5.81 0 01-.37-.961 4.582 4.582 0 01-.014-2.298.124.124 0 00.006-.056.085.085 0 00-.027-.048 4.467 4.467 0 01-1.034-1.651 3.896 3.896 0 01-.251-1.192 5.189 5.189 0 01.141-1.6c.337-1.112.982-1.985 1.933-2.618.212-.141.413-.251.601-.33.215-.089.43-.164.646-.227a.098.098 0 00.065-.066 4.51 4.51 0 01.829-1.615 4.535 4.535 0 011.837-1.388zm3.482 10.565a.637.637 0 000 1.272h3.636a.637.637 0 100-1.272h-3.636zM8.462 9.23a.637.637 0 00-1.106.631l1.272 2.224-1.266 2.136a.636.636 0 101.095.649l1.454-2.455a.636.636 0 00.005-.64L8.462 9.23z" fill={`url(#${gradId})`} />
      <defs>
        <linearGradient gradientUnits="userSpaceOnUse" id={gradId} x1="12" x2="12" y1="3" y2="21">
          <stop stop-color="#B1A7FF" />
          <stop offset=".5" stop-color="#7A9DFF" />
          <stop offset="1" stop-color="#3941FF" />
        </linearGradient>
      </defs>
    </svg>
  )
}

function OpenCodeIcon(props: { size: number, class?: string }): JSX.Element {
  return (
    <svg
      height={props.size}
      width={props.size}
      viewBox="0 0 24 24"
      xmlns="http://www.w3.org/2000/svg"
      class={props.class}
      style={iconStyle(props.size)}
    >
      <path fill="var(--lm-opencode-inner, #CFCECD)" d="M8 6h8v12H8z" />
      <path fill="var(--lm-opencode-outer, #656363)" fill-rule="evenodd" d="M4 2h16v20H4zM8 6h8v12H8z" />
    </svg>
  )
}

function GitHubCopilotIcon(props: { size: number, class?: string }): JSX.Element {
  return (
    <svg
      height={props.size}
      width={props.size}
      viewBox="-1 -1 26 26"
      xmlns="http://www.w3.org/2000/svg"
      class={props.class}
      style={iconStyle(props.size)}
    >
      <path fill="var(--lm-icon-monochrome)" fill-rule="evenodd" d="M19.245 5.364c1.322 1.36 1.877 3.216 2.11 5.817.622 0 1.2.135 1.592.654l.73.964c.21.278.323.61.323.955v2.62c0 .339-.173.669-.453.868C20.239 19.602 16.157 21.5 12 21.5c-4.6 0-9.205-2.583-11.547-4.258-.28-.2-.452-.53-.453-.868v-2.62c0-.345.113-.679.321-.956l.73-.963c.392-.517.974-.654 1.593-.654l.029-.297c.25-2.446.81-4.213 2.082-5.52 2.461-2.54 5.71-2.851 7.146-2.864h.198c1.436.013 4.685.323 7.146 2.864zm-7.244 4.328c-.284 0-.613.016-.962.05-.123.447-.305.85-.57 1.108-1.05 1.023-2.316 1.18-2.994 1.18-.638 0-1.306-.13-1.851-.464-.516.165-1.012.403-1.044.996a65.882 65.882 0 00-.063 2.884l-.002.48c-.002.563-.005 1.126-.013 1.69.002.326.204.63.51.765 2.482 1.102 4.83 1.657 6.99 1.657 2.156 0 4.504-.555 6.985-1.657a.854.854 0 00.51-.766c.03-1.682.006-3.372-.076-5.053-.031-.596-.528-.83-1.046-.996-.546.333-1.212.464-1.85.464-.677 0-1.942-.157-2.993-1.18-.266-.258-.447-.661-.57-1.108-.32-.032-.64-.049-.96-.05zm-2.525 4.013c.539 0 .976.426.976.95v1.753c0 .525-.437.95-.976.95a.964.964 0 01-.976-.95v-1.752c0-.525.437-.951.976-.951zm5 0c.539 0 .976.426.976.95v1.753c0 .525-.437.95-.976.95a.964.964 0 01-.976-.95v-1.752c0-.525.437-.951.976-.951zM7.635 5.087c-1.05.102-1.935.438-2.385.906-.975 1.037-.765 3.668-.21 4.224.405.394 1.17.657 1.995.657h.09c.649-.013 1.785-.176 2.73-1.11.435-.41.705-1.433.675-2.47-.03-.834-.27-1.52-.63-1.813-.39-.336-1.275-.482-2.265-.394zm6.465.394c-.36.292-.6.98-.63 1.813-.03 1.037.24 2.06.675 2.47.968.957 2.136 1.104 2.776 1.11h.044c.825 0 1.59-.263 1.995-.657.555-.556.765-3.187-.21-4.224-.45-.468-1.335-.804-2.385-.906-.99-.088-1.875.058-2.265.394zM12 7.615c-.24 0-.525.015-.84.044.03.16.045.336.06.526l-.001.159a2.94 2.94 0 01-.014.25c.225-.022.425-.027.612-.028h.366c.187 0 .387.006.612.028-.015-.146-.015-.277-.015-.409.015-.19.03-.365.06-.526a9.29 9.29 0 00-.84-.044z" />
    </svg>
  )
}

function PiIcon(props: { size: number, class?: string }): JSX.Element {
  // Glyph occupies x/y ∈ [165.29, 634.72]; viewBox is tightened to leave a
  // small margin (~55 units on each side) so the rendered mark visually
  // matches the other agent icons rather than appearing 25–30 % smaller.
  return (
    <svg
      height={props.size}
      width={props.size}
      viewBox="110 110 580 580"
      xmlns="http://www.w3.org/2000/svg"
      class={props.class}
      style={iconStyle(props.size)}
    >
      <path
        fill="var(--lm-icon-monochrome)"
        fill-rule="evenodd"
        d="M165.29 165.29 H517.36 V400 H400 V517.36 H282.65 V634.72 H165.29 Z M282.65 282.65 V400 H400 V282.65 Z"
      />
      <path
        fill="var(--lm-icon-monochrome)"
        d="M517.36 400 H634.72 V634.72 H517.36 Z"
      />
    </svg>
  )
}

function ZCodeIcon(props: { size: number, class?: string }): JSX.Element {
  // Z.ai's ZCode mark: a "Z" whose top and bottom strokes are cut away from the
  // diagonal. The artwork is 256 wide and 217.74 tall, so the viewBox is widened
  // to a square 300 and offset by half the difference on each axis. That centers
  // the glyph and leaves it 85% of the box, so it does not look larger than its neighbors.
  // Monochrome, so it takes the theme's icon color like the Copilot and Pi marks.
  return (
    <svg
      fill="var(--lm-icon-monochrome)"
      height={props.size}
      width={props.size}
      viewBox="-22 -41.13 300 300"
      xmlns="http://www.w3.org/2000/svg"
      class={props.class}
      style={iconStyle(props.size)}
    >
      <path d="M134.4 0.130152L116.48 25.6022C113.665 29.5699 109.054 32.0019 104.064 32.0019H6.3999V0C6.3999 0.130149 134.4 0.130152 134.4 0.130152Z" />
      <path d="M256 0.130127L102.401 217.732H0L153.599 0.130127H256Z" />
      <path d="M121.601 217.732L139.65 192.134C142.465 188.166 147.076 185.734 152.067 185.734H249.604V217.736H121.601V217.732Z" />
    </svg>
  )
}

function OhMyPiIcon(props: { size: number, class?: string }): JSX.Element {
  // Oh My Pi's gradient pi glyph, from its favicon and README hero, without
  // the favicon's dark tile. The glyph takes 81% of the square viewBox, the
  // margin the Pi mark carries.
  const gradId = createUniqueId()
  return (
    <svg
      height={props.size}
      width={props.size}
      viewBox="7.31 11.31 49.38 49.38"
      xmlns="http://www.w3.org/2000/svg"
      class={props.class}
      style={iconStyle(props.size)}
    >
      <defs>
        <linearGradient id={gradId} x1="0" y1="0" x2="1" y2="1">
          <stop offset="0" stop-color="#ed4abf" />
          <stop offset=".5" stop-color="#9b4dff" />
          <stop offset="1" stop-color="#5ad8e6" />
        </linearGradient>
      </defs>
      <path fill={`url(#${gradId})`} d="M14 16h36v8H40v32h-8V24h-6v22h-8V24h-4z" />
    </svg>
  )
}

function QoderIcon(props: { size: number, class?: string }): JSX.Element {
  // The Qoder mark of the @lobehub/icons collection: the green ribboned cube.
  return (
    <svg
      height={props.size}
      width={props.size}
      viewBox="0 0 24 24"
      xmlns="http://www.w3.org/2000/svg"
      class={props.class}
      style={iconStyle(props.size)}
    >
      <path d="M23.376 14.458v-4.056c0-2.304-1.003-4.154-2.748-5.075L11.612.574l-.046.086-.045.086c1.68.886 2.644 2.673 2.644 4.902v4.056a7.928 7.928 0 01-.014.454l-.005.061c-.005.081-.01.164-.018.245a4.897 4.897 0 01-.011.1l-.01.076c-.008.068-.015.135-.025.203l-.018.113-.01.058a9.99 9.99 0 01-.098.513l-.007.03a7.209 7.209 0 01-.074.294l-.024.086c-.027.099-.056.197-.087.296l-.027.085a9.592 9.592 0 01-.111.323l-.033.085-.018.046c-.032.082-.064.166-.098.248-.019.048-.04.096-.061.145l-.007.017a6 6 0 01-.084.187c-.024.056-.05.11-.077.165-.03.061-.058.122-.089.182a9.423 9.423 0 01-.176.332c-.03.056-.062.111-.094.167-.031.053-.062.108-.095.16-.033.055-.066.11-.101.164-.033.053-.065.104-.1.155-.034.055-.07.107-.111.169l-.099.144a15.193 15.193 0 01-.34.457c-.04.05-.08.102-.121.151l-.107.128-.007.008a6.987 6.987 0 01-.262.298l-.149.16-.116.12a9.562 9.562 0 01-.204.198l-.03.03-.072.069a9.05 9.05 0 01-.263.235l-.025.022-.029.026-.042.035a11.7 11.7 0 01-.22.18l-.07.055-.018.013a8.904 8.904 0 01-.194.146c-.029.02-.057.042-.086.063a7.7 7.7 0 01-.22.152l-.057.04a8.865 8.865 0 01-.293.185l-.062.037a10.424 10.424 0 01-.307.173l-.037.02-.196.103-.108.052-.012.006a6.196 6.196 0 01-.315.143c-.065.028-.13.054-.196.08l-.035.014-.086.034c-.07.026-.143.05-.215.075l-.039.014-.064.023a8.056 8.056 0 01-.323.097l-.63.173a7.285 7.285 0 01-.33.08l-.07.015c-.053.012-.104.023-.157.032l-.065.011-.085.015a2.332 2.332 0 01-.194.027l-.085.01a4.715 4.715 0 01-.16.018l-.034.003a4.861 4.861 0 01-.246.016h-.033a2.714 2.714 0 01-.155.005h-.106a3.384 3.384 0 01-.225-.007H4.86l-.15-.012-.066-.006a5.586 5.586 0 01-.187-.02l-.04-.005a5.14 5.14 0 01-.219-.035l-.054-.01a6.943 6.943 0 01-.347-.082l-.03-.008-.038-.01a5.034 5.034 0 01-.269-.086l-.063-.023a4.216 4.216 0 01-.188-.073l-.071-.031-.016-.007a4.959 4.959 0 01-.16-.074l-.026-.013a.164.164 0 00-.014-.007l-.671-.351.486.486h.016l8.995 4.742.093.048.03.014.02.01c.056.026.111.052.169.076l.016.008.073.032.195.076.022.008a.718.718 0 01.03.012l.014.004a4.693 4.693 0 00.323.1l.027.007c.073.02.147.038.22.055l.018.004.027.006.066.013.088.016c.075.014.15.026.226.038l.042.004c.064.009.128.016.193.022l.126.012.06.003.05.002.098.005c.046.002.094.002.14.003h.12c.05 0 .1-.002.161-.005h.033l.07-.004a6.17 6.17 0 00.184-.014l.033-.003a.753.753 0 00.058-.005l.108-.012.081-.01.08-.01.129-.021.082-.014.071-.012c.054-.01.107-.021.16-.033l.066-.013.059-.013c.096-.022.192-.046.287-.073l.63-.172a7.354 7.354 0 00.397-.122l.04-.015c.075-.025.149-.051.222-.078.032-.011.062-.024.093-.037l.03-.012c.067-.027.135-.054.2-.082l.128-.056.195-.09.021-.01.102-.05c.068-.034.135-.069.202-.105l.037-.02.073-.038c.08-.044.16-.092.24-.139l.026-.015a8.086 8.086 0 00.322-.2l.065-.045 1.98.902a1.748 1.748 0 002.472-1.59v-7.33l.004.004z" fill="#2ADB5C" />
      <path d="M11.617.576a3.904 3.904 0 00-.093-.047c-.016-.009-.033-.016-.05-.024a5.854 5.854 0 00-.166-.077l-.09-.04a4.094 4.094 0 00-.194-.074c-.017-.006-.035-.015-.053-.02l-.013-.005a5.18 5.18 0 00-.277-.088l-.07-.019a4.034 4.034 0 00-.219-.053c-.015-.003-.03-.008-.044-.012L10.253.1l-.057-.011a5.177 5.177 0 00-.225-.036L9.928.047a5.972 5.972 0 00-.191-.022L9.669.02a1.33 1.33 0 00-.058-.005L9.515.009a4.058 4.058 0 00-.111-.005C9.354 0 9.304 0 9.254 0h-.109c-.052 0-.106.004-.16.004L8.884.01A5.32 5.32 0 008.7.022l-.083.006h-.008c-.05.005-.1.013-.15.019l-.12.014c-.056.008-.112.018-.169.028-.037.006-.074.011-.11.018a7.054 7.054 0 00-.572.133l-.63.172c-.111.031-.22.064-.33.1-.037.011-.072.025-.108.037a12.91 12.91 0 00-.345.126c-.067.027-.133.054-.2.083l-.128.055a11.916 11.916 0 00-.318.15 7.376 7.376 0 00-.311.163c-.082.045-.16.092-.24.14a9.424 9.424 0 00-.35.218l-.016.01-.06.04a9.242 9.242 0 00-.51.37 12.54 12.54 0 00-.315.254l-.043.034-.01.007-.045.041c-.09.078-.18.158-.268.24l-.106.101c-.07.067-.139.135-.207.204l-.056.054-.063.067-.153.164-.12.133-.148.17c-.024.03-.049.057-.073.086l-.043.053a5.96 5.96 0 00-.123.155l-.118.151c-.04.053-.08.106-.118.16l-.075.101-.038.056-.107.155-.11.164a9.91 9.91 0 00-.168.265c-.012.02-.023.043-.037.063a12.43 12.43 0 00-.192.335l-.09.168c-.019.034-.04.07-.057.105-.011.022-.02.043-.032.065l-.092.188-.08.167a19.15 19.15 0 00-.083.192c-.017.038-.035.076-.05.115-.008.016-.014.034-.021.051-.035.083-.067.167-.1.253l-.051.134c-.04.11-.077.22-.113.33l-.02.057c0 .002 0 .005-.002.007l-.008.026c-.032.1-.06.2-.09.301l-.023.089c-.027.1-.052.2-.075.301l-.007.03a7.63 7.63 0 00-.057.267l-.008.048c-.015.074-.026.148-.038.223L.082 8.4c-.011.078-.02.156-.029.234-.006.051-.013.103-.017.154a6.57 6.57 0 00-.02.26c-.003.044-.007.086-.009.13-.004.128-.007.257-.007.386v4.056c0 1.478.42 2.741 1.138 3.692A4.75 4.75 0 002.73 18.67l9.015 4.753c-1.656-.874-2.728-2.685-2.73-5.051v-4.056c0-.13.004-.26.01-.39.002-.043.006-.085.01-.128.005-.088.01-.174.019-.261l.017-.155c.01-.077.018-.155.029-.234l.026-.164c.013-.074.025-.15.039-.223.02-.105.04-.21.064-.313l.008-.031c.023-.1.048-.201.075-.301l.023-.088c.028-.1.058-.202.09-.302l.008-.025.021-.063c.036-.11.073-.22.113-.33l.052-.134c.031-.085.065-.169.1-.253.022-.056.047-.111.07-.166a13.856 13.856 0 01.164-.358c.03-.063.06-.126.092-.188l.088-.172a9.22 9.22 0 01.187-.338l.096-.164c.034-.057.069-.112.104-.168l.1-.159a10.49 10.49 0 01.567-.786l.123-.155.116-.139c.05-.057.098-.115.148-.171a14.092 14.092 0 01.272-.297 9.706 9.706 0 01.432-.425c.088-.083.177-.163.268-.241l.054-.048a10.08 10.08 0 01.553-.435l.092-.068c.075-.053.15-.105.226-.156.019-.013.038-.028.06-.04a9.18 9.18 0 01.362-.227c.08-.047.16-.094.241-.139l.11-.058a7.643 7.643 0 01.521-.256l.126-.056a7.509 7.509 0 01.546-.208l.107-.037c.11-.036.22-.069.33-.1l.63-.172c.095-.026.191-.05.287-.072l.097-.02c.062-.014.125-.029.187-.04l.114-.018c.055-.01.11-.02.166-.028.04-.006.08-.01.12-.014.053-.007.105-.014.157-.019l.083-.006c.061-.005.123-.01.184-.013.034-.003.067-.003.101-.004l.16-.006h.11a3.187 3.187 0 01.261.008l.153.01.067.007c.064.006.128.013.192.022l.043.005a5.232 5.232 0 01.281.047l.141.03c.073.016.146.035.218.053l.07.019c.094.026.187.055.278.087l.067.025a4.326 4.326 0 01.449.19l.143.072L11.617.576z" />
    </svg>
  )
}

export interface AgentProviderIconProps {
  provider?: AgentProvider
  size: number
  class?: string
}

/** Draw a trusted project SVG asset with the same size and class contract as the existing marks. */
function NativeProviderIcon(props: { mark: NativeProviderMark, size: number, class?: string }): JSX.Element {
  const gradientPrefix = createUniqueId()
  const paint = (attributes: Record<string, string>): Record<string, string> => {
    const local = attributes.fill && /^url\(#(.+)\)$/.exec(attributes.fill)
    return local
      ? { ...attributes, fill: `url(#${gradientPrefix}-${local[1]})` }
      : attributes
  }
  return (
    <svg
      width={props.size}
      height={props.size}
      viewBox={props.mark.viewBox}
      fill={paint({ fill: props.mark.fill ?? '' }).fill || undefined}
      xmlns="http://www.w3.org/2000/svg"
      class={props.class}
      style={iconStyle(props.size)}
    >
      <For each={props.mark.elements}>
        {element => element.type === 'path'
          ? <path {...paint(element.attributes)} />
          : <image {...element.attributes} />}
      </For>
      <Show when={props.mark.linearGradients}>
        <defs>
          <For each={props.mark.linearGradients}>
            {gradient => (
              <linearGradient {...gradient.attributes} id={`${gradientPrefix}-${gradient.id}`}>
                <For each={gradient.stops}>{stop => <stop {...stop} />}</For>
              </linearGradient>
            )}
          </For>
        </defs>
      </Show>
    </svg>
  )
}

export function AgentProviderIcon(props: AgentProviderIconProps): JSX.Element {
  // Conditional spread so an absent `class` stays absent: these prop types
  // treat a present-but-undefined class differently under
  // exactOptionalPropertyTypes, and lucide's own props are not ours to widen.
  const classProps = () => (props.class !== undefined
    ? { class: props.class }
    : {})
  return (
    <Switch fallback={<Bot size={props.size} {...classProps()} style={iconStyle(props.size)} />}>
      <Match when={props.provider === AgentProvider.CLAUDE_CODE}>
        <ClaudeCodeIcon size={props.size} {...classProps()} />
      </Match>
      <Match when={props.provider === AgentProvider.CODEX}>
        <CodexIcon size={props.size} {...classProps()} />
      </Match>
      <Match when={props.provider === AgentProvider.OPENCODE}>
        <OpenCodeIcon size={props.size} {...classProps()} />
      </Match>
      <Match when={props.provider === AgentProvider.GITHUB_COPILOT}>
        <GitHubCopilotIcon size={props.size} {...classProps()} />
      </Match>
      <Match when={props.provider === AgentProvider.PI}>
        <PiIcon size={props.size} {...classProps()} />
      </Match>
      <Match when={props.provider === AgentProvider.ZCODE}>
        <ZCodeIcon size={props.size} {...classProps()} />
      </Match>
      <Match when={props.provider === AgentProvider.OH_MY_PI}>
        <OhMyPiIcon size={props.size} {...classProps()} />
      </Match>
      <Match when={props.provider === AgentProvider.GROK_BUILD}>
        <GrokBuildIcon size={props.size} {...classProps()} />
      </Match>
      <Match when={props.provider === AgentProvider.QODER}>
        <QoderIcon size={props.size} {...classProps()} />
      </Match>
      <Match when={props.provider === AgentProvider.COMMAND_CODE}>
        <NativeProviderIcon mark={NATIVE_PROVIDER_MARKS.commandCode} size={props.size} {...classProps()} />
      </Match>
      <Match when={props.provider === AgentProvider.MUSE_CODE}>
        <NativeProviderIcon mark={NATIVE_PROVIDER_MARKS.museCode} size={props.size} {...classProps()} />
      </Match>
      <Match when={props.provider === AgentProvider.ANTIGRAVITY_CLI}>
        <NativeProviderIcon mark={NATIVE_PROVIDER_MARKS.antigravityCli} size={props.size} {...classProps()} />
      </Match>
      <Match when={props.provider === AgentProvider.DEVIN}>
        <NativeProviderIcon mark={NATIVE_PROVIDER_MARKS.devin} size={props.size} {...classProps()} />
      </Match>
      <Match when={props.provider === AgentProvider.DEEPSEEK_HARNESS}>
        <NativeProviderIcon mark={NATIVE_PROVIDER_MARKS.deepseekHarness} size={props.size} {...classProps()} />
      </Match>
      <Match when={props.provider === AgentProvider.HERMES}>
        <NativeProviderIcon mark={NATIVE_PROVIDER_MARKS.hermes} size={props.size} {...classProps()} />
      </Match>
    </Switch>
  )
}
