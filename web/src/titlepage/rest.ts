// What of a series is left to download (GET x/series/{tmdbId}/rest) and the
// words of the «Скачать» sheet's season list over it: the status of a
// season, what a download of it queues, the button's summary. The server
// says which seasons are held, running and missing; the sheet only counts.
import { useCallback, useEffect, useState } from 'react'
import { getSeriesRest } from '../api'
import type { TFunction } from '../i18n'
import type { RestSeason, RestStep, SeriesRest } from '../types'

export type RestState =
  | { status: 'loading' }
  | { status: 'ready'; rest: SeriesRest }
  /** The old sheet (a season Select): TMDB or the library cannot answer, or the series has no aired season. */
  | { status: 'fallback' }

/**
 * The rest of series `tmdbId` while `on` (asked when the sheet opens, never
 * on a page view). Any answer without a season, and any failure (503 «unavailable»:
 * TMDB or the library down; but also a 500 or no network), is `fallback`:
 * the old sheet works without it. `refresh` asks again (after a POST).
 */
export function useSeriesRest(tmdbId: number, on: boolean): { state: RestState; refresh: () => void } {
  const [state, setState] = useState<RestState>({ status: 'loading' })
  const [round, setRound] = useState(0)
  useEffect(() => {
    if (!on) return
    const ac = new AbortController()
    getSeriesRest(tmdbId, ac.signal).then(
      (r) => !ac.signal.aborted && setState(ready(r)),
      () => !ac.signal.aborted && setState({ status: 'fallback' }),
    )
    return () => ac.abort()
  }, [tmdbId, on, round])
  const refresh = useCallback(() => setRound((n) => n + 1), [])
  return { state, refresh }
}

function ready(r: SeriesRest): RestState {
  return Array.isArray(r?.seasons) && r.seasons.length > 0 ? { status: 'ready', rest: r } : { status: 'fallback' }
}

/** A season with something to download (the rows a person may choose). */
export const selectable = (s: RestSeason) => s.status === 'partial' || s.status === 'none'

/** Anything of the series is held or downloading: «Докачать», else «Скачать». */
export const heldAny = (r: SeriesRest) => r.seasons.some((s) => s.have + s.pending > 0)

/** Some season of the series is downloading now: with nothing left to choose, the rest is on its way, not all held. */
export const restDownloading = (r: SeriesRest) => r.seasons.some((s) => s.status === 'downloading')

/** What the POST queues for `seasons`: a pack season as one, the others' missing episodes one by one (the server's rule, `pack`). */
export function workOf(seasons: RestSeason[]): { episodes: number; seasons: number } {
  let episodes = 0
  let whole = 0
  for (const s of seasons) {
    if (!selectable(s)) continue
    if (s.pack) whole++
    else episodes += s.missing.length
  }
  return { episodes, seasons: whole }
}

/** What a POST queued (or found running): a step without episodes is a whole season. */
export function workOfSteps(steps: RestStep[]): { episodes: number; seasons: number } {
  let episodes = 0
  let whole = 0
  for (const s of steps) {
    if (s.episodes?.length) episodes += s.episodes.length
    else whole++
  }
  return { episodes, seasons: whole }
}

/** «4 серии + 1 сезон» (only the parts that are not zero). */
export function workText(t: TFunction, w: { episodes: number; seasons: number }): string {
  const parts: string[] = []
  if (w.episodes > 0) parts.push(t('rest.episodes', { count: w.episodes }))
  if (w.seasons > 0) parts.push(t('rest.seasons', { count: w.seasons }))
  return parts.join(' + ')
}

/** The status column of a season row: «✓ скачан», «◐ 6 из 10 серий», «○ нет», «↓ качается». */
export function statusText(t: TFunction, s: RestSeason): string {
  switch (s.status) {
    case 'have':
      return t('rest.status.have')
    case 'downloading':
      return t('rest.status.downloading')
    case 'none':
      return t('rest.status.none')
  }
  const of = t('rest.status.partial', { have: s.have, count: s.aired })
  return s.pending > 0 ? `${of}, ${t('rest.status.partialPending', { count: s.pending })}` : of
}

/** The trailing «→ весь сезон» (a pack) / «→ 4 серии» of a row a download takes. */
export const targetText = (t: TFunction, s: RestSeason): string =>
  s.pack ? t('rest.target.season') : t('rest.target.episodes', { count: s.missing.length })
