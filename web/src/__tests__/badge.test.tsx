// The admins' downloads count beside the navigation (navBadges).
import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, render, renderHook, waitFor } from '@testing-library/react'

type Ev = { type: string; data: unknown }
let emit: ((e: Ev) => void) | null = null
let listened: readonly string[] | undefined
vi.mock('@antresol/addon-sdk', async (orig) => ({
  ...(await orig<typeof import('@antresol/addon-sdk')>()),
  useEvents: (h: (e: Ev) => void, types?: readonly string[]) => {
    emit = (e) => (!types || types.includes(e.type)) && h(e)
    listened = types
  },
}))

import { progressOf, useActiveDownloads, useDownloadsProgress } from '../badge/useActiveDownloads'

const json = (b: unknown) => new Response(JSON.stringify(b), { status: 200, headers: { 'Content-Type': 'application/json' } })
const t = (status: string) => ({ infoHash: status, status })

afterEach(() => vi.unstubAllGlobals())

describe('useActiveDownloads', () => {
  it('counts active downloads from admin.progress', async () => {
    const f = vi.fn(async () => json([t('downloading'), t('seeding'), t('queued')]))
    vi.stubGlobal('fetch', f)
    const { result } = renderHook(() => useActiveDownloads())
    await waitFor(() => expect(result.current).toBe(2))
    expect(String(f.mock.calls[0]![0])).toBe('/api/addons/torrents/x/admin/torrents')
    expect(listened).toEqual(['addon.torrents.admin.progress'])
    act(() => emit!({ type: 'addon.torrents.admin.progress', data: [t('downloading'), t('waiting_space'), t('queued'), t('paused'), t('error')] }))
    expect(result.current).toBe(3)
    // the adults' list is not the download list
    act(() => emit!({ type: 'addon.torrents.progress', data: [] }))
    expect(result.current).toBe(3)
  })

  it('does not count a film that is only watched online', async () => {
    const w = (status: string) => ({ infoHash: `w-${status}`, status, mode: 'stream' })
    vi.stubGlobal('fetch', vi.fn(async () => json([t('downloading'), w('downloading'), w('queued')])))
    const { result } = renderHook(() => useActiveDownloads())
    await waitFor(() => expect(result.current).toBe(1))
    act(() => emit!({ type: 'addon.torrents.admin.progress', data: [w('downloading'), w('waiting_space'), w('queued')] }))
    expect(result.current).toBe(0)
    act(() => emit!({ type: 'addon.torrents.admin.progress', data: [w('downloading'), t('downloading'), { ...t('queued'), mode: 'download' }] }))
    expect(result.current).toBe(2)
  })
})

// useDownloadsProgress: the ring of the same badge — bytes done over bytes of the counted downloads
const GB = 1e9
const d = (o: Record<string, unknown>) => ({ infoHash: String(Math.random()), status: 'downloading', mode: 'download', size: 10 * GB, done: 0, ...o })

describe('progressOf', () => {
  it('is the bytes done over the bytes of every counted download, not the mean of their percents', () => {
    // 1 of 10 GB and 9 of 10 GB are 50 %; a big one weighs more than a small one
    expect(progressOf([d({ done: 1 * GB }), d({ done: 9 * GB })])).toBeCloseTo(0.5)
    expect(progressOf([d({ size: 1 * GB, done: 1 * GB }), d({ size: 99 * GB, done: 0 })])).toBeCloseTo(0.01)
  })

  it('counts queued and waiting-for-room ones like the count does, and no others', () => {
    const list = [d({ done: 5 * GB }), d({ status: 'queued', done: 0 }), d({ status: 'waiting_space', done: 0 }), d({ status: 'paused', done: 10 * GB }), d({ status: 'seeding', done: 10 * GB }), d({ status: 'error', done: 10 * GB })]
    expect(progressOf(list)).toBeCloseTo(5 / 30)
  })

  it('leaves out a film only watched online, a direct download and one with no size yet', () => {
    const list = [d({ done: 2 * GB }), d({ mode: 'stream', size: 45 * GB, done: 40 * GB }), d({ direct: true, size: 5 * GB, done: 5 * GB }), d({ status: 'queued', size: 0, done: 0 })]
    expect(progressOf(list)).toBeCloseTo(0.2)
  })

  it('is null when nothing is left to measure, so the badge keeps its plain glyph', () => {
    expect(progressOf([])).toBeNull()
    expect(progressOf([d({ mode: 'stream' }), d({ status: 'paused' }), d({ status: 'queued', size: 0 }), d({ direct: true })])).toBeNull()
    expect(progressOf(undefined)).toBeNull()
    expect(progressOf({ not: 'a list' })).toBeNull()
  })

  it('skips a row whose bytes are no number (a missing done is no NaN, nothing left is null)', () => {
    expect(progressOf([d({ done: undefined })])).toBeNull()
    expect(progressOf([d({ size: undefined, done: 1 })])).toBeNull()
    expect(progressOf([d({ done: Number.NaN })])).toBeNull()
    // the others still count
    expect(progressOf([d({ done: undefined }), d({ done: 5 * GB })])).toBeCloseTo(0.5)
  })

  it('stays within 0..1 whatever a row reports', () => {
    expect(progressOf([d({ done: 99 * GB })])).toBe(1)
    expect(progressOf([d({ done: -5 })])).toBe(0)
  })
})

describe('useDownloadsProgress', () => {
  it('reads the first list, then every admin.progress; a failed first read is null', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => json([d({ done: 4 * GB }), d({ mode: 'stream', done: 9 * GB })])))
    const { result } = renderHook(() => useDownloadsProgress())
    expect(result.current).toBeNull()
    await waitFor(() => expect(result.current).toBeCloseTo(0.4))
    act(() => emit!({ type: 'addon.torrents.admin.progress', data: [d({ done: 5 * GB }), d({ done: 7 * GB })] }))
    expect(result.current).toBeCloseTo(0.6)
    // everything counted went (finished, paused, watched online): no progress to show
    act(() => emit!({ type: 'addon.torrents.admin.progress', data: [d({ status: 'seeding', done: 10 * GB })] }))
    expect(result.current).toBeNull()
    // the adults' list is another one
    act(() => emit!({ type: 'addon.torrents.progress', data: [d({ done: 10 * GB })] }))
    expect(result.current).toBeNull()
  })

  it('a failed first read is null, and a later event still counts', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response('{}', { status: 500, headers: { 'Content-Type': 'application/json' } })))
    const { result } = renderHook(() => useDownloadsProgress())
    await waitFor(() => expect(result.current).toBeNull())
    act(() => emit!({ type: 'addon.torrents.admin.progress', data: [d({ done: 5 * GB })] }))
    expect(result.current).toBeCloseTo(0.5)
  })

  it('an event that came before the first answer is not overwritten by it', async () => {
    let answer: (r: Response) => void = () => {}
    vi.stubGlobal('fetch', vi.fn(() => new Promise<Response>((resolve) => (answer = resolve))))
    const { result } = renderHook(() => ({ count: useActiveDownloads(), progress: useDownloadsProgress() }))
    act(() => emit!({ type: 'addon.torrents.admin.progress', data: [d({ done: 5 * GB })] }))
    expect(result.current).toEqual({ count: 1, progress: 0.5 })
    await act(async () => answer(json([d({ done: 1 * GB }), d({ done: 1 * GB })])))
    expect(result.current).toEqual({ count: 1, progress: 0.5 })
  })

  it('the same torrent kept on the server (mode stream → download) starts to count, and to be measured', async () => {
    const x = d({ infoHash: 'same', mode: 'stream', size: 40 * GB, done: 4 * GB })
    vi.stubGlobal('fetch', vi.fn(async () => json([x])))
    const { result } = renderHook(() => ({ count: useActiveDownloads(), progress: useDownloadsProgress() }))
    await waitFor(() => expect(globalThis.fetch).toHaveBeenCalled())
    expect(result.current).toEqual({ count: 0, progress: null })
    act(() => emit!({ type: 'addon.torrents.admin.progress', data: [{ ...x, mode: 'download' }] }))
    expect(result.current.count).toBe(1)
    expect(result.current.progress).toBeCloseTo(0.1)
  })
})

// the count and its ring are one list, read once
describe('the badge and its ring share one store', () => {
  // as the core draws them: the badge shows at a count over 0, and only then its glyph asks for the progress
  function Badge({ log }: { log: (number | null)[] }) {
    return useActiveDownloads() > 0 ? <Ring log={log} /> : null
  }
  function Ring({ log }: { log: (number | null)[] }) {
    log.push(useDownloadsProgress())
    return null
  }

  it('asks for the list once, however many hooks listen', async () => {
    const f = vi.fn(async () => json([d({ done: 3 * GB })]))
    vi.stubGlobal('fetch', f)
    // the badge (the count) and its ring (the progress) are two components of the core
    const { result } = renderHook(() => ({ count: useActiveDownloads(), progress: useDownloadsProgress() }))
    renderHook(() => useDownloadsProgress())
    await waitFor(() => expect(result.current.count).toBe(1))
    expect(f).toHaveBeenCalledTimes(1)
  })

  it('the ring is there from its first render: the badge never shows with the plain glyph first', async () => {
    const f = vi.fn(async () => json([d({ done: 3 * GB }), d({ done: 1 * GB })]))
    vi.stubGlobal('fetch', f)
    const log: (number | null)[] = []
    render(<Badge log={log} />)
    await waitFor(() => expect(log.length).toBeGreaterThan(0))
    expect(log[0]).toBeCloseTo(0.2)
    expect(log.filter((p) => p === null)).toEqual([])
    expect(f).toHaveBeenCalledTimes(1)
  })

  it('empties when the last hook goes, so a later mount reads a fresh answer', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => json([d({ done: 3 * GB })])))
    const first = renderHook(() => useActiveDownloads())
    await waitFor(() => expect(first.result.current).toBe(1))
    first.unmount()
    vi.stubGlobal('fetch', vi.fn(async () => new Response('{}', { status: 500, headers: { 'Content-Type': 'application/json' } })))
    const second = renderHook(() => useActiveDownloads())
    // nothing of the old list shows meanwhile, and a failed read is quietly 0
    expect(second.result.current).toBe(0)
    await waitFor(() => expect(globalThis.fetch).toHaveBeenCalled())
    expect(second.result.current).toBe(0)
  })
})
