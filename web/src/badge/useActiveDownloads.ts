// The admins' count beside the navigation (navBadges): downloads in
// progress (not the films only watched online, see watching.ts). The list
// comes once from x/admin/torrents, then from every
// addon.torrents.admin.progress (the whole download list, every 2 s while
// anyone listens); the adults' addon.torrents.progress is another list and
// is not counted here. Quietly 0 on any error. The core renders the badge
// for admins only (admin: true) and hides it at 0.
// useDownloadsProgress is the badge's ring (navBadges' useProgress): how far
// the counted downloads have got, bytes done over bytes of all of them.
import { useEvents } from '@antresol/addon-sdk'
import { useEffect, useRef, useState } from 'react'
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
 * source, no size until it ends) and one that has no size yet (still asking
 * for its metadata) take no part; null when none is left.
 */
export function progressOf(list: unknown): number | null {
  if (!Array.isArray(list)) return null
  let done = 0
  let size = 0
  for (const t of list as Torrent[]) {
    if (!counted(t) || t.direct || !(t.size > 0)) continue
    size += t.size
    done += Math.min(Math.max(t.done, 0), t.size)
  }
  return size > 0 ? done / size : null
}

/** `select` of the download list: once from x/admin/torrents, then from every admin.progress; `none` on any error. */
function useDownloads<T>(select: (list: unknown) => T, none: T): T {
  const [value, setValue] = useState<T>(none)
  // an event's list is newer than the first answer, whenever that comes
  const evented = useRef(false)
  useEffect(() => {
    const ac = new AbortController()
    getTorrents(ac.signal).then(
      (list) => !ac.signal.aborted && !evented.current && setValue(select(list)),
      () => !ac.signal.aborted && !evented.current && setValue(none),
    )
    return () => ac.abort()
    // select and none are the module's own constants, never new
  }, [])
  useEvents((e) => {
    if (e.type !== ADMIN_PROGRESS || !Array.isArray(e.data)) return
    evented.current = true
    setValue(select(e.data))
  }, EVENTS)
  return value
}

export const useActiveDownloads = (): number => useDownloads(countOf, 0)

export const useDownloadsProgress = (): number | null => useDownloads(progressOf, null)
