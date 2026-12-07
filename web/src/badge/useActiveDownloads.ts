// The admins' count beside the navigation (navBadges): downloads in
// progress (not the films only watched online, see watching.ts), and the
// ring round its glyph (navBadges' useProgress): how far those downloads
// have got, bytes done over bytes of all of them. One list feeds both: it
// comes once from x/admin/torrents, then from every
// addon.torrents.admin.progress (the whole download list, every 2 s while
// anyone listens); the adults' addon.torrents.progress is another list and
// is not counted here. Quietly 0 (no progress) on any error. The core renders
// the badge for admins only (admin: true) and hides it at 0.
// The list is one module-level store, whichever hook asks: the badge and its
// ring are two components of the core, but they ask once, and a ring never
// lags a count (a badge that shows with the plain glyph and a moment later
// with the ring). The store lives while any of the hooks is mounted.
import { useEvents } from '@antresol/addon-sdk'
import { useEffect, useSyncExternalStore } from 'react'
import { getTorrents } from '../api'
import type { Torrent } from '../types'
import { isWatching } from '../watching'

export const ADMIN_PROGRESS = 'addon.torrents.admin.progress'
const EVENTS = [ADMIN_PROGRESS]
const ACTIVE = new Set(['queued', 'downloading', 'waiting_space'])

/** A download the badge counts: running or waiting for room, and kept (not a film only watched online). */
const counted = (t: Torrent) => ACTIVE.has(t.status) && !isWatching(t)

export const countOf = (list: unknown): number => (Array.isArray(list) ? (list as Torrent[]).filter(counted).length : 0)

/**
 * How far the counted downloads have got, 0..1: the bytes done of those that
 * know their size over the sum of their sizes. A direct download (an OPDS
 * source, no size until it ends), one that has no size yet (still asking for
 * its metadata) and one whose bytes are no number take no part; null when
 * none is left.
 */
export function progressOf(list: unknown): number | null {
  if (!Array.isArray(list)) return null
  let done = 0
  let size = 0
  for (const t of list as Torrent[]) {
    if (!counted(t) || t.direct || !Number.isFinite(t.size) || !Number.isFinite(t.done) || !(t.size > 0)) continue
    size += t.size
    done += Math.min(Math.max(t.done, 0), t.size)
  }
  const p = done / size
  return Number.isFinite(p) ? p : null
}

// --- the store ---

type Snapshot = { count: number; progress: number | null }
const EMPTY: Snapshot = { count: 0, progress: null }

let snapshot: Snapshot = EMPTY
const listeners = new Set<() => void>()
/** The hooks mounted now; the first starts the first read, the last empties the store. */
let users = 0
let first: AbortController | null = null
/** An event's list is newer than the first answer, whenever that comes. */
let evented = false

function publish(list: unknown) {
  const next = { count: countOf(list), progress: progressOf(list) }
  if (next.count === snapshot.count && next.progress === snapshot.progress) return
  snapshot = next
  listeners.forEach((l) => l())
}

function start() {
  evented = false
  const ac = (first = new AbortController())
  getTorrents(ac.signal).then(
    (list) => !ac.signal.aborted && !evented && publish(list),
    () => !ac.signal.aborted && !evented && publish(null),
  )
}

function stop() {
  first?.abort()
  first = null
  // what a later mount reads is a fresh answer, never this one
  snapshot = EMPTY
}

const subscribe = (l: () => void) => {
  listeners.add(l)
  return () => {
    listeners.delete(l)
  }
}

/** Keeps the store fed while the calling component is mounted (one read, one event listener each). */
function useFeed() {
  useEffect(() => {
    if (users++ === 0) start()
    return () => {
      if (--users === 0) stop()
    }
  }, [])
  useEvents((e) => {
    if (e.type !== ADMIN_PROGRESS || !Array.isArray(e.data)) return
    evented = true
    publish(e.data)
  }, EVENTS)
}

export function useActiveDownloads(): number {
  useFeed()
  return useSyncExternalStore(subscribe, () => snapshot.count)
}

export function useDownloadsProgress(): number | null {
  useFeed()
  return useSyncExternalStore(subscribe, () => snapshot.progress)
}
