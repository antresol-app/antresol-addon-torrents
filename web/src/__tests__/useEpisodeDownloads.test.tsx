// The episodes that download now: asked on mount and at each `progress`
// event of the series, by a slow poll only while no event comes.
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { act, renderHook } from '@testing-library/react'

type Ev = { type: string; data: unknown }
let emit: (e: Ev) => void = () => undefined
vi.mock('@antresol/addon-sdk', async (orig) => ({
  ...(await orig<typeof import('@antresol/addon-sdk')>()),
  useEvents: (h: (e: Ev) => void) => void (emit = h),
}))

import { POLL_MS, useEpisodeDownloads } from '../episodes/useEpisodeDownloads'

const settle = (ms = 0) => act(async () => void (await vi.advanceTimersByTimeAsync(ms)))
let episodes: object[] = []
const f = vi.fn(async (_url: unknown) => new Response(JSON.stringify({ episodes }), { status: 200, headers: { 'Content-Type': 'application/json' } }))
const event = async (...ids: number[]) => {
  act(() => emit({ type: 'addon.torrents.progress', data: ids.map((tmdbId) => ({ kind: 'series', tmdbId })) }))
  await settle()
}

beforeEach(() => {
  vi.useFakeTimers()
  f.mockClear()
  vi.stubGlobal('fetch', f)
})
afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

it('follows the series and stops when nothing downloads', async () => {
  episodes = [{ season: 1, episode: 2, status: 'active', done: 4, size: 10 }]
  const { result } = renderHook(() => useEpisodeDownloads(7))
  await settle()
  expect(String(f.mock.calls[0]![0])).toContain('/x/series/7/downloading')
  expect(result.current).toEqual({ '1:2': { done: 4, size: 10 } })

  episodes = [{ season: 1, episode: 2, status: 'paused', done: 6, size: 10 }]
  await event(7)
  expect(result.current).toEqual({ '1:2': { done: 6, size: 10, paused: true } })
  const same = result.current
  await settle(POLL_MS)
  expect(f).toHaveBeenCalledTimes(3)
  expect(result.current).toBe(same)

  // no longer named: asked once more, then quiet
  episodes = []
  await event(8)
  expect(result.current).toEqual({})
  await event(8)
  await settle(POLL_MS * 3)
  expect(f).toHaveBeenCalledTimes(4)
  // a download that starts later
  episodes = [{ season: 1, episode: 3, status: 'active', done: 0, size: 10 }]
  await event(7)
  expect(result.current).toEqual({ '1:3': { done: 0, size: 10 } })
})

it('asks nothing for a movie or a kid', async () => {
  renderHook(() => useEpisodeDownloads(null))
  await event(7)
  expect(f).not.toHaveBeenCalled()
})
