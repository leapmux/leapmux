import type { PermissionOption } from '../model/controlPrompt'
/**
 * The permission-option VOCABULARY: what an agent's option is, and the words LeapMux
 * shows for it.
 *
 * Only LeapMux's fallback labels differ between buttons and saved decisions.
 * Keep the provider's own wording on every surface.
 */

import { ACP_PERMISSION_KIND } from '~/generated/contracts/acp-protocol'
import { KIND_ALLOW_ALWAYS, KIND_REJECT_ALWAYS, KIND_REJECT_ONCE } from '../model/controlPrompt'

// The four option kinds the Agent Client Protocol defines. They are the only stable
// discriminator across agents, because each agent spells its own optionId vocabulary.
/** Some agents set every option's name to its kind (`name === optionId === kind`), which is no label at all. */
const KIND_FALLBACK_LABELS: Record<string, { button: string, text: string }> = {
  [ACP_PERMISSION_KIND.AllowOnce]: { button: 'Allow Once', text: 'Allow once' },
  [KIND_ALLOW_ALWAYS]: { button: 'Allow Always', text: 'Allow always' },
  [KIND_REJECT_ONCE]: { button: 'Reject', text: 'Reject' },
  [KIND_REJECT_ALWAYS]: { button: 'Reject Always', text: 'Reject always' },
}

/** Use the agent's own name unless it repeats the option ID. */
export function permissionOptionLabel(option: PermissionOption, surface: 'text' | 'button' = 'text'): string {
  if (option.name !== undefined && option.name !== option.optionId)
    return option.name
  // `Object.hasOwn`, not `??`: `kind` comes straight off the wire, and a value
  // that spells an `Object.prototype` member resolves to that function -- a truthy value,
  // so the two fallbacks below never ran and the function's source text became the
  // decision button's LABEL.
  const fallback = Object.hasOwn(KIND_FALLBACK_LABELS, option.kind)
    ? KIND_FALLBACK_LABELS[option.kind]
    : undefined
  return fallback?.[surface] ?? option.name ?? option.optionId
}
