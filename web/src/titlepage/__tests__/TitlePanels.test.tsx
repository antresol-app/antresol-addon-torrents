// The addon on the core's title and item page: «Следить» (itemPanels, a
// button of the action row, its state from x/follow/by-tmdb); the panel under
// the row, which holds only what needs attention (the offer of a newer pinned
// release); the pinned release itself behind «Закреплённая раздача…» and, on
// a library series, «Скачать недостающее» for adults (item actions). Moved
// here from the tests of the old page (ItemDetailFull, Follows.full's title
// cases).
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createElement } from 'react'
import { MemoryRouter } from 'react-router'
import { resetAddonsForTests } from '@antresol/test-registry'
import { session } from '@antresol/test-core/state/session'
import type { Pin } from '@antresol/test-addon/types'
import { missingSeasons, TitlePanels } from '../TitlePanels'
import { admin, adult, findMenuAction, json, kid, posts, queryMenuAction, registerTheAddon, renderAt, serve, signIn, X } from './page'

const show = {
  tmdbId: 77, kind: 'series', title: 'Дальний берег', year: 2024, poster: '/p77.jpg', backdrop: '', overview: '', inLibrary: false,
  libraryItemId: null, genres: [], seasons: [{ number: 1, episodes: 10 }, { number: 2, episodes: 10 }],
}
const film = { tmdbId: 42, kind: 'movie', title: 'Тихая гавань', year: 2026, poster: '', backdrop: '', overview: '', inLibrary: false, libraryItemId: null, genres: [] }
const pinOf = (over: Partial<Pin> = {}): Pin => ({
  sourceId: '5', link: 'https://t/far', details: '', releaseTitle: 'Far.Shore.S01.1080p.WEB-DL', infoHash: 'a'.repeat(40), quality: '1080p',
  episodes: 8, pinnedAt: '2026-11-01T10:00:00Z', lastChecked: '2026-11-13T10:00:00Z', lastError: '', suggestion: null, ...over,
})
const follow = (over: object = {}) => ({ id: 9, kind: 'series', tmdbId: 77, title: '', poster: '', active: true, source: 'vault', lastChecked: null, lastError: '', missing: 0, addedBy: 'Мама', mine: true, resolution: '', ...over })
const libSeries = {
  id: 10, kind: 'series', title: 'Дальний берег', subtitle: '', poster: '', backdrop: '', logo: '', progress: 0, onServer: true,
  overview: '', genres: [], cast: [], files: [], inWatchlist: false, tmdbId: 77,
  seasons: [{ id: 11, number: 1, title: 'Сезон 1', episodes: [{ id: 12, kind: 'episode', title: 'Серия 1', subtitle: '', poster: '', backdrop: '', logo: '', progress: 0, onServer: true, seasonNo: 1, episodeNo: 1, watched: false }] }],
  actions: { play: true, toDevice: false, toServer: false, watchNow: false },
}

beforeAll(registerTheAddon)
afterAll(() => resetAddonsForTests())
beforeEach(() => localStorage.clear())
afterEach(() => {
  vi.unstubAllGlobals()
  session.reset()
})

async function title(user: { id: number }, path: string, answer?: Parameters<typeof serve>[1], t: object = path.includes('series') ? show : film) {
  const calls = serve(user, answer, { title: t })
  await signIn(user)
  renderAt(path)
  await screen.findByRole('heading', { name: (t as { title: string }).title })
  return calls
}

const pinGet = (pin: Pin | null) => (url: string, m: string) => (url.includes(`${X}pinned/`) && m === 'GET' ? json({ pin }) : undefined)
const offered = pinOf({ suggestion: { releaseTitle: 'Far.Shore.S01.2160p', episodes: 10, found: '2026-11-13T09:00:00Z' } })
const OFFER = 'Нашлась новая версия раздачи — заменить?'

describe('the pinned release of a title', () => {
  it('is not on the page: «Закреплённая раздача…» opens it in a sheet', async () => {
    await title(adult, '/title/series/77', pinGet(pinOf()))
    const open = await findMenuAction('Закреплённая раздача…')
    await new Promise((r) => setTimeout(r, 20))
    expect(screen.queryByRole('region', { name: 'Закреплённая раздача' })).not.toBeInTheDocument()
    expect(screen.queryByText('Far.Shore.S01.1080p.WEB-DL')).not.toBeInTheDocument()
    await userEvent.click(open)
    const sheet = await screen.findByRole('dialog', { name: 'Закреплённая раздача' })
    expect(await within(sheet).findByText('Far.Shore.S01.1080p.WEB-DL')).toBeInTheDocument()
    expect(within(sheet).getByText('1080p')).toBeInTheDocument()
    expect(within(sheet).getByRole('button', { name: 'Открепить' })).toBeInTheDocument()
    await userEvent.click(within(sheet).getByRole('button', { name: 'Закрыть' }))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('a movie with nothing pinned: the sheet says so in one line', async () => {
    await title(adult, '/title/movie/42')
    await userEvent.click(await findMenuAction('Закреплённая раздача…'))
    const sheet = await screen.findByRole('dialog', { name: 'Закреплённая раздача' })
    expect(await within(sheet).findByText('Раздача не закреплена')).toBeInTheDocument()
    expect(within(sheet).getByRole('button', { name: 'Добавить свою раздачу' })).toBeInTheDocument()
  })

  it('a newer version is offered on the page; «Заменить» takes it and the offer goes', async () => {
    const calls = await title(adult, '/title/series/77', (url, m) =>
      url.endsWith('/accept-suggestion') ? json({ pin: pinOf({ releaseTitle: 'Far.Shore.S01.2160p' }) }) : pinGet(offered)(url, m),
    )
    const banner = (await screen.findByText(OFFER)).closest('[role="status"]') as HTMLElement
    expect(within(banner).getByText('Far.Shore.S01.2160p')).toBeInTheDocument()
    await userEvent.click(within(banner).getByRole('button', { name: 'Заменить' }))
    await waitFor(() => expect(screen.queryByText(OFFER)).not.toBeInTheDocument())
    expect(posts(calls, `${X}pinned/series/77/accept-suggestion`)).toHaveLength(1)
  })

  it('«Не сейчас» hides the offer and asks nothing', async () => {
    const calls = await title(adult, '/title/series/77', pinGet(offered))
    await userEvent.click(await screen.findByRole('button', { name: 'Не сейчас' }))
    expect(screen.queryByText(OFFER)).not.toBeInTheDocument()
    expect(calls.filter((c) => c.method !== 'GET' && c.url.startsWith(X) && !c.url.includes('releases'))).toEqual([])
  })

  it.each([
    ['nothing pinned', null],
    ['a pin with no newer version', pinOf()],
  ])('the panel draws nothing at all: %s', async (_, pin) => {
    const calls = serve(adult, pinGet(pin))
    await signIn(adult)
    const item = { ...libSeries, id: 0, tmdbId: 77, seasons: [] }
    const { container } = render(createElement(MemoryRouter, null, createElement(TitlePanels, { item: item as never, title: show as never })))
    await waitFor(() => expect(calls.some((c) => c.url.includes(`${X}acquire/progress`))).toBe(true))
    await new Promise((r) => setTimeout(r, 30))
    expect(container).toBeEmptyDOMElement()
  })
})

describe('the title panel on a title page', () => {
  it('«Следить»; no «Добавить сезон…»', async () => {
    const calls = await title(adult, '/title/series/77')
    expect(await screen.findByRole('button', { name: 'Докачивать новые', pressed: false })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Добавить сезон…' })).not.toBeInTheDocument()
    // the follow comes from the addon, not from the title's answer
    expect(calls.some((c) => c.url === `${X}follow/by-tmdb?kind=series&tmdbId=77`)).toBe(true)
  })

  it('a followed series shows «Докачивать новые» on', async () => {
    await title(adult, '/title/series/77', (url) => (url.includes(`${X}follow/by-tmdb`) ? json(follow()) : undefined))
    expect(await screen.findByRole('button', { name: 'Докачивать новые', pressed: true })).toBeInTheDocument()
  })

  it('a server that cannot follow (no TMDB, starting) shows no «Следить»', async () => {
    await title(adult, '/title/series/77', (url) => (url.includes(`${X}follow/by-tmdb`) ? json({ error: 'Расширение запускается' }, 503) : undefined))
    await findMenuAction('Закреплённая раздача…')
    expect(screen.queryByRole('button', { name: /Докачивать новые/ })).not.toBeInTheDocument()
  })

  it('«Докачивать новые» asks the quality, the pin’s by default, and sends the one picked', async () => {
    const calls = await title(adult, '/title/series/77', (url, m) => {
      if (url.endsWith(`${X}pinned/series/77`) && m === 'GET') return json({ pin: pinOf() })
      if (url.endsWith(`${X}follow`) && m === 'POST') return json(follow({ resolution: '2160p' }))
      return undefined
    })
    await userEvent.click(await screen.findByRole('button', { name: 'Докачивать новые' }))
    const sheet = await screen.findByRole('dialog', { name: 'Докачивать новые серии' })
    await waitFor(() => expect(within(sheet).getByRole('radio', { name: '1080p' })).toHaveAttribute('aria-checked', 'true'))
    await userEvent.click(within(sheet).getByRole('radio', { name: '4K' }))
    await userEvent.click(within(sheet).getByRole('button', { name: 'Включить' }))
    await waitFor(() => expect(posts(calls, `${X}follow`)).toEqual([{ kind: 'series', tmdbId: 77, resolution: '2160p' }]))
    expect(await screen.findByRole('button', { name: 'Докачивать новые', pressed: true })).toBeInTheDocument()
    // the server checks a new follow by itself
    expect(calls.some((c) => c.url.includes('/check'))).toBe(false)
  })

  it('«Отмена» in the quality sheet follows nothing', async () => {
    const calls = await title(adult, '/title/series/77')
    await userEvent.click(await screen.findByRole('button', { name: 'Докачивать новые' }))
    const sheet = await screen.findByRole('dialog', { name: 'Докачивать новые серии' })
    expect(within(sheet).getByRole('radio', { name: 'Как в настройках' })).toHaveAttribute('aria-checked', 'true')
    await userEvent.click(within(sheet).getByRole('button', { name: 'Отмена' }))
    expect(posts(calls, `${X}follow`)).toEqual([])
  })

  it('a movie: «Скачать, когда выйдет» is on at once, without a quality', async () => {
    const calls = await title(adult, '/title/movie/42', (url, m) => (url.endsWith(`${X}follow`) && m === 'POST' ? json(follow({ kind: 'movie', tmdbId: 42 })) : undefined))
    await userEvent.click(await screen.findByRole('button', { name: 'Скачать, когда выйдет' }))
    await waitFor(() => expect(posts(calls, `${X}follow`)).toEqual([{ kind: 'movie', tmdbId: 42 }]))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('stopping needs no confirmation and can be undone', async () => {
    const calls = await title(adult, '/title/series/77', (url) => (url.includes(`${X}follow/by-tmdb`) ? json(follow()) : undefined))
    await userEvent.click(await screen.findByRole('button', { name: 'Докачивать новые', pressed: true }))
    expect(screen.getByRole('button', { name: 'Докачивать новые' })).toHaveAttribute('aria-pressed', 'false')
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Отменить' }))
    expect(screen.getByRole('button', { name: 'Докачивать новые', pressed: true })).toBeInTheDocument()
    expect(calls.some((c) => c.method === 'DELETE')).toBe(false)
  })

  it('another profile’s follow: an adult sees «Следит: Мама» and cannot stop it; the admin can', async () => {
    const theirs = (url: string) => (url.includes(`${X}follow/by-tmdb`) ? json(follow({ addedBy: 'Мама', mine: false })) : undefined)
    const papa = { ...adult, id: 4, name: 'Папа' }
    const first = await title(papa, '/title/series/77', theirs)
    expect(first).toBeDefined()
    expect(await screen.findByText('Следит: Мама')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /Докачивать новые/ })).not.toBeInTheDocument()
  })

  it('the admin may change another profile’s follow', async () => {
    await title(admin, '/title/series/77', (url) => (url.includes(`${X}follow/by-tmdb`) ? json(follow({ addedBy: 'Мама', mine: false })) : undefined))
    expect(await screen.findByRole('button', { name: 'Докачивать новые', pressed: true })).toBeInTheDocument()
  })

  it('a kid gets no panel and asks nothing of the addon', async () => {
    const calls = await title(kid, '/title/series/77')
    await new Promise((r) => setTimeout(r, 30))
    expect(screen.queryByRole('button', { name: /Докачивать новые/ })).not.toBeInTheDocument()
    expect(await queryMenuAction('Закреплённая раздача…')).toBeNull()
    expect(calls.some((c) => c.url.startsWith(X))).toBe(false)
  })
})

describe('a library series: «Скачать недостающее» (the old «Добавить сезон…» merged into it)', () => {
  async function library(user: { id: number }, answer?: Parameters<typeof serve>[1], t: object = show) {
    const calls = serve(user, answer, { title: t, item: libSeries })
    await signIn(user)
    renderAt('/item/10')
    await screen.findByRole('heading', { name: 'Дальний берег' })
    return calls
  }

  it('when the server cannot tell what is missing: only the seasons not on the server, the chosen one downloaded', async () => {
    // x/series/77/rest answers {} here (no seasons): the old sheet
    const calls = await library(admin, (url, m) => (url.endsWith(`${X}acquire`) && m === 'POST' ? json({ infoHash: 'a'.repeat(40), fileIndex: 0, status: 'downloading' }) : undefined))
    // a library series: «Следить» too
    expect(await screen.findByRole('button', { name: 'Докачивать новые' })).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Скачать недостающее' }))
    const sheet = await screen.findByRole('dialog', { name: 'Скачать на сервер' })
    // season 1 is on the server: only 2 (one season left: no «Все сезоны»)
    await userEvent.click(await within(sheet).findByRole('button', { name: /^Сезон: / }))
    expect(screen.getAllByRole('menuitemradio').map((m) => m.textContent)).toEqual(['2'])
    await userEvent.keyboard('{Escape}')
    await userEvent.click(within(sheet).getByRole('button', { name: 'Скачать' }))
    await waitFor(() => expect(posts(calls, `${X}acquire`)).toEqual([{ tmdbId: 77, kind: 'series', mode: 'download', season: 2, releaseLink: undefined, quality: '1080p' }]))
  })

  it('says so when every season is on the server', async () => {
    await library(admin, undefined, { ...show, seasons: [{ number: 1, episodes: 1 }] })
    await userEvent.click(await screen.findByRole('button', { name: 'Скачать недостающее' }))
    expect(await screen.findByText('Все сезоны уже на сервере.')).toBeInTheDocument()
  })

  it('an adult who is not the admin gets it too', async () => {
    await library(adult)
    expect(await screen.findByRole('button', { name: 'Докачивать новые' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Скачать недостающее' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Добавить сезон…' })).not.toBeInTheDocument()
  })

  it('the pinned release of a library series and of a library film is there too', async () => {
    await library(adult, pinGet(pinOf()))
    await userEvent.click(await findMenuAction('Закреплённая раздача…'))
    expect(await screen.findByText('Far.Shore.S01.1080p.WEB-DL')).toBeInTheDocument()
  })

  it('a library film: «Закреплённая раздача…», no «Скачать недостающее»', async () => {
    serve(adult, undefined, { item: { ...libSeries, kind: 'movie', tmdbId: 42, seasons: [] } })
    await signIn(adult)
    renderAt('/item/10')
    await screen.findByRole('heading', { name: 'Дальний берег' })
    expect(await findMenuAction('Закреплённая раздача…')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Скачать недостающее' })).not.toBeInTheDocument()
  })

  it('a kid gets neither', async () => {
    const calls = await library(kid)
    await new Promise((r) => setTimeout(r, 30))
    expect(screen.queryByRole('button', { name: 'Скачать недостающее' })).not.toBeInTheDocument()
    expect(await queryMenuAction('Закреплённая раздача…')).toBeNull()
    expect(calls.some((c) => c.url.startsWith(X))).toBe(false)
  })

  it('missingSeasons skips seasons with episodes on disk and specials', () => {
    const known = [{ number: 0, episodes: 2 }, { number: 1, episodes: 5 }, { number: 2, episodes: 5 }]
    expect(missingSeasons(known, [{ id: 1, number: 1, title: '', episodes: [{ id: 2 } as never] }, { id: 3, number: 2, title: '', episodes: [] }])).toEqual([{ number: 2, episodes: 5 }])
  })
})
