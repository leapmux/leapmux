import type { PermissionOption, PermissionPrompt } from '~/components/chat/model/controlPrompt'
import type { PermissionPresetController, PermissionPresetKind } from '~/components/chat/providerSettings'
import type { ControlRequest } from '~/stores/control.store'
import { controlPayloadFaultNotice, controlResponseStateNotice } from '~/components/chat/controls/controlResponseState'
import { layoutPermissionOptions } from '~/components/chat/controls/permissionOptions'
import { permissionPillOptions } from '~/components/chat/controls/permissionPresets'
import { KIND_REJECT_ONCE } from '~/components/chat/model/controlPrompt'
import { ACP_PERMISSION_KIND } from '~/generated/contracts/acp-protocol'

/** An answer that the user can give without a look at the whole prompt, or why there is none. */
export type ShortAnswer = { option: PermissionOption, refusal?: undefined } | { option?: undefined, refusal: string }

export function permissionOf(request: ControlRequest | undefined): PermissionPrompt | undefined {
  return request?.prompt.kind === 'permission'
    ? request.prompt.permission
    : undefined
}

/** Why nobody can answer the request now, such as an answer that is on its way. */
function blockedReason(request: ControlRequest): string | undefined {
  return controlPayloadFaultNotice(request.payloadFault) || controlResponseStateNotice(request.responseState) || undefined
}

/**
 * The one-time approval of a permission prompt. It is never one that lasts, because the short form
 * of a prompt cannot say for how long. Two one-time approvals mean two different things, and only
 * the whole prompt explains them.
 */
export function allowOnce(request: ControlRequest): ShortAnswer {
  const blocked = blockedReason(request)
  if (blocked)
    return { refusal: blocked }
  const [option, ...others] = permissionOf(request)?.options.filter(({ kind }) => kind === ACP_PERMISSION_KIND.AllowOnce) ?? []
  if (!option)
    return { refusal: 'This prompt offers no one-time approval. Open it to answer.' }
  return others.length > 0
    ? { refusal: 'This prompt offers more than one approval. Open it to choose.' }
    : { option }
}

/** The one-time refusal of a permission prompt, which `leapmux agent deny` sends also. */
export function denyOnce(request: ControlRequest): ShortAnswer {
  const blocked = blockedReason(request)
  if (blocked)
    return { refusal: blocked }
  const option = layoutPermissionOptions(permissionOf(request)?.options ?? []).negative
  return option?.kind === KIND_REJECT_ONCE
    ? { option }
    : { refusal: 'This prompt offers no one-time refusal. Open it to answer.' }
}

/**
 * Whether an approval of the request can also select a permission preset. The options of an
 * independent prompt are separate decisions, so the chat offers no preset for it either.
 */
export function takesPermissionPreset(request: ControlRequest): boolean {
  const permission = permissionOf(request)
  return permission !== undefined && !permission.independentOptions
}

export interface PresetChoice {
  preset: PermissionPresetKind
  label: string
}

/** The presets that a one-time approval of the request can select, without the active one. */
export function presetChoices(request: ControlRequest, presets: PermissionPresetController | undefined): PresetChoice[] {
  if (!presets?.apply || !takesPermissionPreset(request))
    return []
  return (permissionPillOptions(presets) ?? []).flatMap(({ key, label }) => key === 'unspecified' || key === presets.active
    ? []
    : [{ preset: key, label: `Allow and Use ${label} Permissions` }])
}
