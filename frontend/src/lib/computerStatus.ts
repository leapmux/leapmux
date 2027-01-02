import { ComputerSessionStatus } from '~/generated/proto/leapmux/v1/computer_pb'

/**
 * Whether a Computer session status requires immediately clearing the displayed
 * frame and audio.
 *
 * The pane and the channel session worker both ask this about one status, and the
 * frame of a paused session stays visible when they disagree. This module imports nothing
 * else, so the worker does not load Solid with it.
 */
export function isClearedComputerStatus(status: ComputerSessionStatus): boolean {
  return status === ComputerSessionStatus.AWAITING_HANDBACK
    || status === ComputerSessionStatus.OFFLINE
}
