// The price of one model: the vote of the sources, and the price of earlier and of later days.

import { compact } from './model-catalog-sources.mjs'

/**
 * Choose one value from the values of several sources.
 *
 * More than half of the sources decide. Otherwise the source that comes first in the tie-break order decides.
 */
function vote(ballots) {
  const groups = new Map()
  for (const { source, value } of ballots) {
    groups.set(value, [
      ...groups.get(value) ?? [],
      source,
    ])
  }
  const winner = [...groups].find(([, sources]) => sources.length > ballots.length / 2)
  if (winner) {
    const basis = ballots.length === 1
      ? 'single'
      : groups.size === 1
        ? 'unanimous'
        : 'majority'
    return { value: winner[0], sources: winner[1], basis }
  }
  const { value } = ballots[0]
  return {
    value,
    sources: groups.get(value),
    basis: 'tieBreak',
  }
}

/**
 * Choose the price of one model.
 *
 * The sources vote on the input and the output rate together, so the result is a price that somebody charges. Only the
 * sources with that price vote on each other rate.
 *
 * @param {Array<{source: string, pricing: object | null}>} candidates in the tie-break order
 * @param {object} [verified] a price that a person checked on the page of the provider; it wins over every vote
 */
export function choosePricing(candidates, verified) {
  if (verified) {
    return {
      usdPerMtok: verified.usdPerMtok,
      basis: 'verified',
      sources: [verified.source],
    }
  }
  const priced = candidates.filter(candidate => candidate.pricing)
  if (priced.length === 0)
    return undefined
  const pair = ({ usdPerMtok }) => `${usdPerMtok.input}/${usdPerMtok.output}`
  const { sources, basis } = vote(priced.map(({ source, pricing }) => ({
    source,
    value: pair(pricing),
  })))
  const winners = priced.filter(({ source }) => sources.includes(source))
  const usdPerMtok = {}
  for (const rate of new Set(winners.flatMap(({ pricing }) => Object.keys(pricing.usdPerMtok)))) {
    usdPerMtok[rate] = vote(winners
      .filter(({ pricing }) => pricing.usdPerMtok[rate] !== undefined)
      .map(({ source, pricing }) => ({ source, value: pricing.usdPerMtok[rate] }))).value
  }
  const first = field => winners.find(({ pricing }) => pricing[field])?.pricing[field]
  return {
    usdPerMtok,
    basis,
    sources,
    ...compact({
      tiers: first('tiers'),
      modes: first('modes'),
    }),
  }
}

/** The day after an ISO date. */
function nextDay(date) {
  return new Date(Date.parse(`${date}T00:00:00Z`) + 24 * 60 * 60 * 1000).toISOString().slice(0, 10)
}

/** Whether two prices agree on each rate that both state. A source that adds a rate changes no price. */
function samePrice(a, b) {
  return Object.entries(a.usdPerMtok).every(([rate, value]) => b.usdPerMtok[rate] === undefined || b.usdPerMtok[rate] === value)
}

function period(from, { from: _, ...price }) {
  return {
    ...compact({ from }),
    ...price,
  }
}

/** Join neighbors with the same price. The later one knows more, and it keeps the start of the earlier one. */
function joinPeriods(periods) {
  const joined = []
  for (const next of periods) {
    const last = joined.at(-1)
    if (last && samePrice(last, next))
      joined[joined.length - 1] = period(last.from, next)
    else
      joined.push(next)
  }
  return joined
}

/**
 * Give one price to the days from `start` to the day before `end`, and leave the other days as they are. An absent
 * start or end has no limit on that side.
 */
function overlayPeriod(periods, price, start, end) {
  const result = start === undefined
    ? []
    : periods.filter(({ from }) => from === undefined || from < start)
  result.push(period(start, price))
  if (end !== undefined) {
    const atEnd = priceOn(periods, end)
    if (atEnd)
      result.push(period(end, atEnd))
    result.push(...periods.filter(({ from }) => from > end))
  }
  return result
}

/**
 * The prices of one model over time, the oldest first. Each period lasts until the next one starts, at 00:00 UTC. The
 * first period has no start.
 *
 * @param {object} input
 * @param {object | undefined} input.voted the price that the sources chose today
 * @param {object[]} [input.history] the periods of the last published catalog
 * @param {object[]} [input.verified] the verified prices of the model
 * @param {string} input.today an ISO date
 */
export function pricePeriods({ voted, history = [], verified = [], today }) {
  // A second run on one day replaces the period of the first, and the rules state the announced prices again.
  let periods = history.filter(({ from }) => from === undefined || from < today)
  if (voted) {
    const start = periods.length > 0
      ? today
      : undefined
    periods = joinPeriods([
      ...periods,
      period(start, voted),
    ])
  }
  for (const entry of verified)
    periods = overlayPeriod(periods, choosePricing([], entry), entry.from, entry.until && nextDay(entry.until))
  return joinPeriods(periods)
}

/** The price of one day, or undefined. */
export function priceOn(periods, date) {
  return periods?.findLast(({ from }) => from === undefined || from <= date)
}
