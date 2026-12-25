// The episodes of a series that download now, for the rows of the episode
// guide (EpisodePlay's `downloads`, by "season:episode"). Asks the server on
// mount, then at each `progress` event that names the series (every 2 s
// while a library download runs) or no longer does; every POLL_MS only
// while something downloads and no event comes.
import { useEvents } from '@antresol/addon-sdk'
import { useEffect, useRef, useState } from 'react'
import { getEpisodesProgress } from '../api'
import { PROGRESS_EVENT } from '../shared/useTitleProgress'

export type EpisodeDownload = { done: number; size: number; paused?: boolean }
export type EpisodeDownloads = Readonly<Record<string, EpisodeDownload>>

export const POLL_MS = 10_000
const EVENTS = [PROGRESS_EVENT]
const NONE: EpisodeDownloads = {}

/** tmdbId null: nothing to ask (a movie, a kid). */
export function useEpisodeDownloads(tmdbId: number | null): EpisodeDownloads {
  // stored with its series: another one's downloads are never shown
  const [snap, setSnap] = useState<{ id: number | null; json: string; map: EpisodeDownloads }>({ id: tmdbId, json: '', map: NONE })
  const ask = useRef<() => void>(() => undefined)
  const running = useRef(false)

  useEffect(() => {
    running.current = false
    if (tmdbId === null) return
    const ac = new AbortController()
    let timer: number | undefined
    let busy = false
    const look = async () => {
      if (busy) return
      busy = true
      window.clearTimeout(timer)
      try {
        const list = await getEpisodesProgress(tmdbId, ac.signal)
        if (ac.signal.aborted) return
        running.current = list.length > 0
        const json = JSON.stringify(list)
        setSnap((s) =>
          s.id === tmdbId && s.json === json
            ? s
            : { id: tmdbId, json, map: Object.fromEntries(list.map((p) => [`${p.season}:${p.episode}`, { done: p.done, size: p.size, ...(p.status === 'paused' ? { paused: true } : {}) }])) },
        )
      } catch {
        // a failed look keeps what the rows show
      } finally {
        busy = false
        if (!ac.signal.aborted && running.current) timer = window.setTimeout(look, POLL_MS)
      }
    }
    ask.current = () => void look()
    void look()
    return () => {
      ask.current = () => undefined
      ac.abort()
      window.clearTimeout(timer)
    }
  }, [tmdbId])

  useEvents((e) => {
    if (e.type !== PROGRESS_EVENT || tmdbId === null || !Array.isArray(e.data)) return
    const named = (e.data as { kind: string; tmdbId: number }[]).some((p) => p.kind === 'series' && p.tmdbId === tmdbId)
    if (named || running.current) ask.current()
  }, EVENTS)

  return snap.id === tmdbId ? snap.map : NONE
}
