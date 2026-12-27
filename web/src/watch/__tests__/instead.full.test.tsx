// «Включить онлайн» of a slow start: in the sheet that starts the offer, then
// in the player's waiting note; the main button after 25 s; gone with the
// picture. Nothing switches by itself.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import type { PlayerInput } from '@antresol/addon-sdk'
import type { ItemDetail } from '@antresol/test-core/api/types'
import { StartOffer, type WayOffer } from '@antresol/test-addon/titlepage/StartOffer'
import { keepInstead, MAIN_AFTER_MS } from '../instead'
import { WatchNote } from '../WatchNote'

const item = { id: 0, kind: 'series', tmdbId: 77, title: 'Дальний берег', poster: '' } as unknown as ItemDetail
const input = (id: string): PlayerInput => ({ id, addonId: 'torrents', name: 'a.mkv', itemId: 0, slow: true, meta: null, startSec: 0 })
const label = 'Включить онлайн · LostFilm'
const button = () => screen.queryByRole('button', { name: label })
const primary = () => /primary/.test(button()!.className)
const tick = (ms: number) => act(async () => void (await vi.advanceTimersByTimeAsync(ms)))
const json = (b: unknown) => new Response(JSON.stringify(b), { status: 200, headers: { 'Content-Type': 'application/json' } })

/** What answers x/app/run, when told to. */
let answer: (input: string) => void

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  vi.stubGlobal('fetch', () => new Promise<Response>((r) => (answer = (id) => r(json({ input: id })))))
})
afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

const offer = (instead?: WayOffer['instead']): WayOffer => ({ way: 'watch', ref: 'R', season: 1, episode: 2, caps: { videoCodecs: [], audioCodecs: [], containers: [] }, fail: vi.fn(), instead })
const sheet = (o: WayOffer, close = vi.fn()) => ({ close, ...render(<MemoryRouter>{<StartOffer item={item} offer={o} onDone={close} />}</MemoryRouter>) })

describe('the waiting screen’s button', () => {
  it('is in the starting sheet, main after 25 s, and only a press switches', async () => {
    const start = vi.fn()
    const { close } = sheet(offer({ label, start }))
    await tick(600)
    expect(button()).toBeEnabled()
    expect(primary()).toBe(false)
    await tick(MAIN_AFTER_MS)
    expect(primary()).toBe(true)
    await tick(60_000)
    expect(start).not.toHaveBeenCalled()
    fireEvent.click(button()!)
    expect(close).toHaveBeenCalled()
    expect(start).toHaveBeenCalledTimes(1)
  })

  it('an older app, or no stream: no button', async () => {
    sheet(offer())
    await tick(600)
    expect(screen.getByRole('dialog')).toBeInTheDocument()
    expect(screen.getAllByRole('button')).toHaveLength(1) // «Отмена»
  })

  it('goes on into the player’s waiting note, counting from the press', async () => {
    const start = vi.fn()
    const first = sheet(offer({ label, start }))
    await tick(20_000)
    await act(async () => answer('in-7'))
    first.unmount()
    const note = render(<WatchNote input={input('in-7')} />)
    expect(primary()).toBe(false)
    await tick(5_000)
    expect(primary()).toBe(true)
    fireEvent.click(button()!)
    expect(start).toHaveBeenCalledTimes(1)
    expect(button()).toBeNull()
    note.unmount()
  })

  it('goes with the picture: a later wait offers nothing', async () => {
    keepInstead('in-8', { label, start: vi.fn() }, Date.now())
    const note = render(<WatchNote input={input('in-8')} />)
    expect(button()).toBeInTheDocument()
    note.unmount()
    await tick(10)
    render(<WatchNote input={input('in-8')} />)
    expect(button()).toBeNull()
  })

  it('another input’s note has none', () => {
    keepInstead('in-9', { label, start: vi.fn() }, Date.now())
    render(<WatchNote input={input('other')} />)
    expect(button()).toBeNull()
  })
})
