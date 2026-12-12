import { clamp } from '~/lib/clamp'
import { FOLLOW_TOLERANCE_PX, maxScrollTopOf } from './chatScrollGeometry'

interface ScrollSample {
  rawTop: number
  maxTop: number
  height: number
}

/** Only read a shown list. Its borderless rectangle preserves fractional viewport growth. */
function readSample(el: HTMLElement): ScrollSample {
  return {
    rawTop: el.scrollTop,
    maxTop: maxScrollTopOf(el),
    height: el.getBoundingClientRect().height,
  }
}

function logicalTop(sample: ScrollSample): number {
  return clamp(sample.rawTop, 0, sample.maxTop)
}

/**
 * The last observed position and the latest nonzero travel before a forced correction.
 * A press starts a second origin so earlier momentum stays separate from a new drag.
 * Subtract endpoints once. Adding fractional steps can leave a nonzero displacement
 * after a return to the exact starting position.
 */
export interface ScrollObservation {
  sample: ScrollSample
  contactTop: number | undefined
  motionOriginTop: number
  inputOriginTop: number
  priorDelta: number
  priorDirectDelta: number
}

export function currentDelta(observation: ScrollObservation): number {
  return logicalTop(observation.sample) - observation.motionOriginTop
}

export function directDelta(observation: ScrollObservation): number {
  return logicalTop(observation.sample) - observation.inputOriginTop
}

function stationary(sample: ScrollSample): ScrollObservation {
  const top = logicalTop(sample)
  return {
    sample,
    contactTop: undefined,
    motionOriginTop: top,
    inputOriginTop: top,
    priorDelta: 0,
    priorDirectDelta: 0,
  }
}

export function outsideBottomTolerance({ sample }: ScrollObservation): boolean {
  return sample.maxTop - logicalTop(sample) > FOLLOW_TOLERANCE_PX
}

export function isElastic(sample: ScrollSample): boolean {
  return sample.rawTop < 0 || sample.rawTop > sample.maxTop + FOLLOW_TOLERANCE_PX
}

/** Compare adjacent positions. A range read alone supplies no evidence of movement. */
function compareScrollSamples(previous: ScrollObservation, sample: ScrollSample, inputActive: boolean): {
  /** A new contraction changes the coordinates for subsequent travel. */
  contactTop?: number
  delta: number
} {
  const last = previous.sample
  if (last.rawTop === sample.rawTop)
    return { delta: 0 }

  const top = logicalTop(sample)
  const from = logicalTop(last)
  if (sample.rawTop < last.rawTop && !isElastic(sample)) {
    // The viewport may have grown before the content. The first observed maximum
    // can already include both changes. Never subtract growth from the reader's top.
    const measured = sample.maxTop
    const inferred = Math.max(0, last.maxTop - Math.max(0, sample.height - last.height))
    const eligible = (edge: number) => edge < last.maxTop && edge <= from + FOLLOW_TOLERANCE_PX
    const measuredDistance = eligible(measured)
      ? Math.abs(top - measured)
      : Infinity
    const inferredDistance = eligible(inferred)
      ? Math.abs(top - inferred)
      : Infinity
    const tolerance = inputActive ? 0 : FOLLOW_TOLERANCE_PX
    if (Math.min(measuredDistance, inferredDistance) <= tolerance) {
      return {
        contactTop: measuredDistance <= inferredDistance
          ? measured
          : inferred,
        delta: 0,
      }
    }

    // Only an edge strictly between the positions can explain part of the travel.
    const crossedEdge = (edge: number) => top < edge && edge < from
      ? edge
      : Infinity
    const lowestCrossedEdge = Math.min(crossedEdge(measured), crossedEdge(inferred))
    if (lowestCrossedEdge !== Infinity)
      return { contactTop: lowestCrossedEdge, delta: top - lowestCrossedEdge }
  }

  // Rounding can persist through regrowth. Keep the original contact fixed so
  // successive small movements cannot extend the allowance indefinitely.
  if (!inputActive && previous.contactTop !== undefined && !isElastic(sample)
    && Math.abs(top - previous.contactTop) <= FOLLOW_TOLERANCE_PX) {
    return { delta: 0 }
  }

  const projected = clamp(isElastic(last)
    ? from
    : last.rawTop, 0, sample.maxTop)
  const delta = top - projected
  return {
    delta: Math.sign(delta) === Math.sign(sample.rawTop - last.rawTop)
      ? delta
      : 0,
  }
}

function observeScroll(previous: ScrollObservation | undefined, sample: ScrollSample, inputActive: boolean): ScrollObservation {
  if (!previous)
    return stationary(sample)
  const { contactTop, delta } = compareScrollSamples(previous, sample, inputActive)
  const top = logicalTop(sample)
  if (contactTop !== undefined) {
    const origin = top - delta
    return {
      sample,
      contactTop: delta === 0
        ? contactTop
        : undefined,
      motionOriginTop: origin,
      inputOriginTop: origin,
      priorDelta: currentDelta(previous) || previous.priorDelta,
      priorDirectDelta: inputActive
        ? directDelta(previous) || previous.priorDirectDelta
        : 0,
    }
  }

  // A projection change moves both origins together. In uninterrupted coordinates
  // leave them untouched, including when an excursion returns to its origin.
  const offset = top - logicalTop(previous.sample) - delta
  return {
    ...previous,
    sample,
    contactTop: delta === 0 && !isElastic(sample)
      ? previous.contactTop
      : undefined,
    motionOriginTop: previous.motionOriginTop + offset,
    inputOriginTop: previous.inputOriginTop + offset,
  }
}

export interface SeenScrollPosition {
  /** Accept a delivered position, an own write or the start of a command. */
  note: (el: HTMLElement) => ScrollObservation
  hasUnseenRawMove: (el: HTMLElement) => boolean
  /** Commit geometry without consuming movement or changing the delivered raw position. */
  noteRange: (el: HTMLElement, inputActive?: boolean) => ScrollObservation
  beginInput: (el: HTMLElement) => void
  preview: (el: HTMLElement, inputActive?: boolean) => ScrollObservation
  hasUnseenUpwardMove: (observation: ScrollObservation) => boolean
}

export function createSeenScrollPosition(): SeenScrollPosition {
  let deliveredRawTop = 0
  let observed: ScrollObservation | undefined
  const preview = (el: HTMLElement, inputActive = false) => observeScroll(observed, readSample(el), inputActive)
  return {
    note(el) {
      observed = stationary(readSample(el))
      deliveredRawTop = observed.sample.rawTop
      return observed
    },
    hasUnseenRawMove: el => el.scrollTop !== deliveredRawTop,
    noteRange(el, inputActive = false) {
      observed = preview(el, inputActive)
      return observed
    },
    beginInput(el) {
      const passive = preview(el)
      observed = {
        ...passive,
        inputOriginTop: logicalTop(passive.sample),
        priorDirectDelta: 0,
      }
    },
    preview,
    hasUnseenUpwardMove: observation =>
      outsideBottomTolerance(observation)
      && (currentDelta(observation) < 0 || observation.priorDelta < 0),
  }
}
