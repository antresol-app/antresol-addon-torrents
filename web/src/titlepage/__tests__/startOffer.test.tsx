// An offer of ways.offers on the app's title page: its ref goes to x/app/run
// (never x/acquire, so no choice is remembered), the input opens; a fetch says
// it prepares and can be cancelled; a start that fails is told to the app.
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router'
import { resetAddonsForTests } from '@antresol/test-registry'
import { session } from '@antresol/test-core/state/session'
import type { ItemDetail } from '@antresol/test-core/api/types'
import type { WayOffer } from '@antresol/test-addon/titlepage/StartOffer'
import { watchFromTitle } from '../TitlePanels'
import { adult, json, posts, registerTheAddon, renderAt, serve, signIn, X, type Answer } from './page'

const film = { tmdbId: 42, kind: 'movie', title: 'Тихая гавань', year: 2026, poster: '', backdrop: '', overview: '', inLibrary: false, libraryItemId: null, genres: [] }
const item = { id: 0, kind: 'series', tmdbId: 77, title: 'Дальний берег', poster: '' } as unknown as ItemDetail
const offer = (): WayOffer => ({ way: 'watch', ref: 'R', season: 2, episode: 3, caps: { videoCodecs: ['h264'], audioCodecs: ['aac'], containers: [] }, fail: vi.fn() })

beforeAll(registerTheAddon)
afterAll(() => resetAddonsForTests())
beforeEach(() => localStorage.clear())
afterEach(() => {
  vi.unstubAllGlobals()
  session.reset()
})

/** The way's element for a series' episode, outside the page. */
async function start(answer: Answer, o = offer()) {
  const calls = serve(adult, answer)
  await signIn(adult)
  const close = vi.fn()
  const view = render(<MemoryRouter>{watchFromTitle(item, close, o)}</MemoryRouter>)
  return { calls, close, o, view }
}
const run = (body: unknown, status = 200): Answer => (url) => (url.endsWith(`${X}app/run`) ? json(body, status) : undefined)

describe('an offer of the app', () => {
  it('Play on a title page runs its ref and opens the input, choosing no release', async () => {
    const offers = [{ addonId: 'torrents', label: 'Торренты', way: 'watch', ref: 'R', class: 1080, plays: 'yes', start: 'now' }]
    const calls = serve(
      adult,
      (url) => (url.endsWith('/api/title/movie/42/offers') ? json({ offers, more: false }) : run({ input: 'in-1' })(url, 'POST', undefined)),
      { title: film },
    )
    await signIn(adult)
    renderAt('/title/movie/42')
    await userEvent.click(await screen.findByRole('button', { name: /^Смотреть.*1080p/ }, { timeout: 3000 }))
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent('/play/input/in-1'))
    expect(posts(calls, `${X}app/run`)).toEqual([{ way: 'watch', kind: 'movie', tmdbId: 42, ref: 'R' }])
    expect(posts(calls, `${X}acquire`)).toEqual([])
  })

  it('names the episode, and opens a ready file without a sheet', async () => {
    const { calls, close, o } = await start(run({ input: 'in-2' }))
    await waitFor(() => expect(close).toHaveBeenCalled())
    expect(posts(calls, `${X}app/run`)).toEqual([{ way: 'watch', kind: 'series', tmdbId: 77, season: 2, episode: 3, ref: 'R' }])
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(o.fail).not.toHaveBeenCalled()
  })

  it.each([
    ['an error', run({ error: 'Раздача не найдена' }, 404)],
    ['a call for a choice', run({ pick: true })],
  ])('tells the app of %s', async (_name, answer) => {
    const { close, o } = await start(answer)
    await waitFor(() => expect(o.fail).toHaveBeenCalledTimes(1))
    expect(close).not.toHaveBeenCalled()
  })

  it('a fetch says it prepares; «Отмена» stops it and nothing else follows', async () => {
    let answerNow!: () => void
    const wait = new Promise<void>((r) => (answerNow = r))
    serve(adult)
    const o = offer()
    const close = vi.fn()
    let aborted: AbortSignal | undefined
    await signIn(adult)
    const served = globalThis.fetch
    vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) => {
      if (!String(input).endsWith(`${X}app/run`)) return served(input, init)
      aborted = init?.signal ?? undefined
      await wait
      return json({ input: 'late' })
    })
    render(<MemoryRouter>{watchFromTitle(item, close, o)}</MemoryRouter>)
    expect(await screen.findByRole('dialog', { name: 'Смотреть сейчас' }, { timeout: 2000 })).toHaveTextContent('готовим видео')
    await userEvent.click(screen.getByRole('button', { name: 'Отмена' }))
    expect(close).toHaveBeenCalled()
    expect(aborted?.aborted).toBe(true)
    answerNow()
    await new Promise((r) => setTimeout(r, 20))
    expect(o.fail).not.toHaveBeenCalled()
  })
})
