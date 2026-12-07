// «Скачать» of a series over x/series/{id}/rest (layout A): the season list
// with what is held, running and missing, «Всё недостающее» / «Выбрать
// сезоны», the library's quality, one POST for all of it; the old sheet
// when the server cannot tell. And «Скачать недостающее…» on a library
// series (the old «Добавить сезон…» path merged into it).
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { resetAddonsForTests } from '@antresol/test-registry'
import { session } from '@antresol/test-core/state/session'
import { setLanguagePref } from '@antresol/test-core/i18n/core'
import type { RestResult, RestSeason, SeriesRest } from '@antresol/test-addon/types'
import { translate } from '@antresol/test-addon/i18n'
import { workOf, workText } from '@antresol/test-addon/titlepage/rest'
import { admin, adult, json, kid, posts, registerTheAddon, renderAt, serve, signIn, X, type Call } from './page'

const show = {
  tmdbId: 77, kind: 'series', title: 'Сёгун', year: 2024, poster: '', backdrop: '', overview: '', inLibrary: false,
  libraryItemId: null, genres: [], seasons: [{ number: 1, episodes: 10 }, { number: 2, episodes: 10 }, { number: 3, episodes: 8 }, { number: 4, episodes: 6 }],
}
const libSeries = {
  id: 10, kind: 'series', title: 'Сёгун', subtitle: '', poster: '', backdrop: '', logo: '', progress: 0, onServer: true,
  overview: '', genres: [], cast: [], files: [], inWatchlist: false, tmdbId: 77,
  seasons: [{ id: 11, number: 1, title: 'Сезон 1', episodes: [{ id: 12, kind: 'episode', title: 'Серия 1', subtitle: '', poster: '', backdrop: '', logo: '', progress: 0, onServer: true, seasonNo: 1, episodeNo: 1, watched: false }] }],
  actions: { play: true, toDevice: false, toServer: false, watchNow: false },
}

const range = (a: number, b: number) => Array.from({ length: b - a + 1 }, (_, i) => a + i)
const season = (n: number, over: Partial<RestSeason>): RestSeason => ({ season: n, aired: 10, have: 0, pending: 0, status: 'none', missing: range(1, 10), pack: false, ...over })
// the spec's «Сёгун»: 1 held, 2 partly (6 of 10, one more running), 3 missing, 4 downloading
const partly: SeriesRest = {
  seasons: [
    season(1, { have: 10, status: 'have', missing: [] }),
    season(2, { have: 6, pending: 1, status: 'partial', missing: [8, 9, 10] }),
    season(3, { aired: 8, missing: range(1, 8), pack: true }),
    season(4, { aired: 6, have: 2, pending: 4, status: 'downloading', missing: [] }),
  ],
  quality: '1080p',
  qualityFrom: 'library',
}
// nothing held: 1 and 2 fully aired (packs), 3 still airing (episode by episode, as the server queues it)
const nothing: SeriesRest = { seasons: [season(1, { pack: true }), season(2, { pack: true }), season(3, { aired: 8, missing: range(1, 8) })], quality: '1080p', qualityFrom: 'default' }
// every aired episode is in the library
const allHeld: SeriesRest = { seasons: [season(1, { have: 10, status: 'have', missing: [] }), season(2, { aired: 8, have: 8, status: 'have', missing: [] })], quality: '720p', qualityFrom: 'library' }
// what is not held is downloading: nothing left to choose, but not all is held
const everything: SeriesRest = { seasons: [season(1, { have: 10, status: 'have', missing: [] }), season(2, { have: 4, pending: 6, status: 'downloading', missing: [] })], quality: '720p', qualityFrom: 'library' }

const queued = (over: Partial<RestResult> = {}): RestResult => ({ queued: [{ season: 2, episodes: [8, 9, 10] }, { season: 3 }], skipped: [], inFlight: [], later: 0, ...over })

let rest: SeriesRest | Response = partly
let answer: () => Response | Promise<Response> = () => json(queued())

function addon(url: string, method: string): Response | Promise<Response> | undefined {
  if (url.includes(`${X}series/77/rest`)) {
    if (method === 'GET') return rest instanceof Response ? rest.clone() : json(rest)
    if (method === 'POST') return answer()
  }
  if (url.includes(`${X}releases`)) return json({ releases: [], rejected: [], failed: [] })
  return undefined
}

async function open(user: { id: number }) {
  const calls = serve(user, addon as never, { title: show })
  await signIn(user)
  renderAt('/title/series/77')
  await screen.findByRole('heading', { name: 'Сёгун' })
  await userEvent.click(await screen.findByRole('button', { name: 'Скачать' }))
  return { calls, sheet: await screen.findByRole('dialog', { name: 'Скачать на сервер' }) }
}

const restPosts = (calls: Call[]) => posts(calls, `${X}series/77/rest`)
const restGets = (calls: Call[]) => calls.filter((c) => c.method === 'GET' && c.url.includes(`${X}series/77/rest`))
const acquires = (calls: Call[]) => posts(calls, `${X}acquire`)
/** A season row of the sheet: «Сезон N» with its status and target. */
const row = (sheet: HTMLElement, n: number) => within(sheet).getByText(`Сезон ${n}`).closest('li') as HTMLElement

beforeAll(registerTheAddon)
afterAll(() => resetAddonsForTests())
beforeEach(() => {
  localStorage.clear()
  rest = partly
  answer = () => json(queued())
})
afterEach(() => {
  vi.unstubAllGlobals()
  session.reset()
  setLanguagePref('system')
})

describe('the season list', () => {
  it('each status row: ✓ скачан, ◐ k из n серий, ○ нет, ↓ качается, with what a download takes', async () => {
    const { sheet } = await open(adult)
    await within(sheet).findByText('Сезон 1')
    expect(row(sheet, 1)).toHaveTextContent('✓ скачан')
    expect(row(sheet, 2)).toHaveTextContent('◐ 6 из 10 серий, 1 качается')
    expect(row(sheet, 2)).toHaveTextContent('→ 3 серии')
    expect(row(sheet, 3)).toHaveTextContent('○ нет')
    expect(row(sheet, 3)).toHaveTextContent('→ весь сезон')
    expect(row(sheet, 4)).toHaveTextContent('↓ качается')
    // held and running rows take nothing
    expect(row(sheet, 1)).not.toHaveTextContent('→')
    expect(row(sheet, 4)).not.toHaveTextContent('→')
    // «Всё недостающее» by default; no checkbox in it
    expect(within(sheet).getByRole('radio', { name: 'Всё недостающее' })).toHaveAttribute('aria-checked', 'true')
    expect(within(sheet).queryAllByRole('checkbox')).toEqual([])
  })

  it('the library’s quality preselected as «как у скачанного»; another pick drops the note and is sent', async () => {
    rest = { ...partly, quality: '720p' }
    const { calls, sheet } = await open(adult)
    await waitFor(() => expect(within(sheet).getByRole('radio', { name: '720p' })).toHaveAttribute('aria-checked', 'true'))
    expect(within(sheet).getByText('как у скачанного')).toBeInTheDocument()
    await userEvent.click(within(sheet).getByRole('radio', { name: '1080p' }))
    expect(within(sheet).queryByText('как у скачанного')).not.toBeInTheDocument()
    await userEvent.click(within(sheet).getByRole('button', { name: 'Докачать: 3 серии + 1 сезон' }))
    await waitFor(() => expect(restPosts(calls)).toEqual([{ seasons: 'all', quality: '1080p' }]))
  })

  it('a pinned quality is preselected without «как у скачанного»; a 4K library keeps 4K on offer', async () => {
    rest = { ...partly, quality: '2160p', qualityFrom: 'pinned' }
    const { sheet } = await open(adult)
    await waitFor(() => expect(within(sheet).getByRole('radio', { name: '4K' })).toHaveAttribute('aria-checked', 'true'))
    expect(within(sheet).queryByText('как у скачанного')).not.toBeInTheDocument()
  })
})

describe('«Всё недостающее»', () => {
  it('partly held: «Докачать: 3 серии + 1 сезон» queues the rest with one POST, never x/acquire', async () => {
    const { calls, sheet } = await open(adult)
    await userEvent.click(await within(sheet).findByRole('button', { name: 'Докачать: 3 серии + 1 сезон' }))
    await waitFor(() => expect(restPosts(calls)).toEqual([{ seasons: 'all', quality: '1080p' }]))
    const done = await screen.findByRole('dialog', { name: 'Скачать на сервер' })
    expect(await within(done).findByRole('status')).toHaveTextContent('Ищем раздачи: 3 серии + 1 сезон.')
    expect(acquires(calls)).toEqual([])
  })

  it('nothing held: «Скачать: 8 серий + 2 сезона», what the POST queues (an airing season goes per episode)', async () => {
    rest = nothing
    answer = () => json(queued({ queued: [{ season: 1 }, { season: 2 }, { season: 3, episodes: range(1, 8) }] }))
    const { calls, sheet } = await open(adult)
    expect(await within(sheet).findByText('Сезон 3')).toBeInTheDocument()
    expect(row(sheet, 1)).toHaveTextContent('→ весь сезон')
    expect(row(sheet, 3)).toHaveTextContent('→ 8 серий')
    await userEvent.click(await within(sheet).findByRole('button', { name: 'Скачать: 8 серий + 2 сезона' }))
    await waitFor(() => expect(restPosts(calls)).toEqual([{ seasons: 'all', quality: '1080p' }]))
    // the answer's words: what was queued (an airing season goes per episode)
    expect(await screen.findByText(/Ищем раздачи: 8 серий \+ 2 сезона\./)).toBeInTheDocument()
  })

  it('a mostly missing finished season is one pack: «→ весь сезон», counted as a season', async () => {
    rest = { ...partly, seasons: [season(1, { have: 3, status: 'partial', missing: range(4, 10), pack: true }), season(2, { have: 6, status: 'partial', missing: [7, 8, 9, 10] })] }
    const { sheet } = await open(adult)
    expect(await within(sheet).findByRole('button', { name: 'Докачать: 4 серии + 1 сезон' })).toBeEnabled()
    expect(row(sheet, 1)).toHaveTextContent('◐ 3 из 10 серий')
    expect(row(sheet, 1)).toHaveTextContent('→ весь сезон')
    expect(row(sheet, 2)).toHaveTextContent('→ 4 серии')
  })

  it('everything held: «Всё уже скачано», disabled, no mode switch', async () => {
    rest = allHeld
    const { calls, sheet } = await open(adult)
    expect(await within(sheet).findByRole('button', { name: 'Всё уже скачано' })).toBeDisabled()
    expect(within(sheet).queryByRole('radio', { name: 'Всё недостающее' })).not.toBeInTheDocument()
    expect(within(sheet).getByRole('button', { name: 'Выбрать раздачу…' })).toBeDisabled()
    expect(restPosts(calls)).toEqual([])
  })

  it('the rest only downloading: «Остальное уже качается», not «Всё уже скачано»', async () => {
    rest = everything
    const { calls, sheet } = await open(adult)
    expect(await within(sheet).findByRole('button', { name: 'Остальное уже качается' })).toBeDisabled()
    expect(within(sheet).queryByRole('button', { name: 'Всё уже скачано' })).not.toBeInTheDocument()
    expect(within(sheet).queryByRole('radio', { name: 'Всё недостающее' })).not.toBeInTheDocument()
    expect(restPosts(calls)).toEqual([])
  })

  it('«Выбрать раздачу…» is disabled with a hint to choose one season', async () => {
    const { sheet } = await open(adult)
    expect(await within(sheet).findByRole('button', { name: 'Выбрать раздачу…' })).toBeDisabled()
    expect(within(sheet).getByText(/переключитесь на «Выбрать сезоны» и оставьте отмеченным один/)).toBeInTheDocument()
  })

  // the sheet's body scrolls on a phone: the hint, last of it, was cut by the fold at 390 px;
  // it is the season list's own footnote, so it stands right under the rows it is about
  it('the pick hint is the season list’s footnote, above the quality, in both modes', async () => {
    const { sheet } = await open(adult)
    const stands = (hint: HTMLElement) => {
      expect(hint.closest('section')).toContainElement(row(sheet, 1))
      expect(hint.compareDocumentPosition(within(sheet).getByText('Качество')) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    }
    stands(await within(sheet).findByText(/переключитесь на «Выбрать сезоны» и оставьте отмеченным один/))
    await userEvent.click(within(sheet).getByRole('radio', { name: 'Выбрать сезоны' }))
    stands(within(sheet).getByText('Раздачу выбирают для одного сезона: оставьте отмеченным один.'))
    // exactly one season checked: a release can be chosen, no hint
    await userEvent.click(within(sheet).getByRole('checkbox', { name: 'Сезон 3' }))
    expect(within(sheet).queryByText(/Раздачу выбирают для одного сезона/)).not.toBeInTheDocument()
  })
})

describe('«Выбрать сезоны»', () => {
  it('checkboxes only on rows with something missing, all checked; one unchecked changes the button and the POST', async () => {
    const { calls, sheet } = await open(adult)
    await userEvent.click(await within(sheet).findByRole('radio', { name: 'Выбрать сезоны' }))
    const boxes = within(sheet).getAllByRole('checkbox')
    expect(boxes.map((b) => b.getAttribute('aria-label'))).toEqual(['Сезон 2', 'Сезон 3'])
    expect(boxes.every((b) => (b as HTMLInputElement).checked)).toBe(true)
    expect(within(sheet).getByRole('button', { name: 'Докачать: 3 серии + 1 сезон' })).toBeEnabled()
    await userEvent.click(within(sheet).getByRole('checkbox', { name: 'Сезон 3' }))
    expect(row(sheet, 3)).not.toHaveTextContent('→')
    expect(row(sheet, 2)).toHaveTextContent('→ 3 серии')
    await userEvent.click(within(sheet).getByRole('button', { name: 'Докачать: 3 серии' }))
    await waitFor(() => expect(restPosts(calls)).toEqual([{ seasons: [2], quality: '1080p' }]))
  })

  it('none checked: «Отметьте сезоны», disabled', async () => {
    const { sheet } = await open(adult)
    await userEvent.click(await within(sheet).findByRole('radio', { name: 'Выбрать сезоны' }))
    await userEvent.click(within(sheet).getByRole('checkbox', { name: 'Сезон 2' }))
    await userEvent.click(within(sheet).getByRole('checkbox', { name: 'Сезон 3' }))
    expect(within(sheet).getByRole('button', { name: 'Отметьте сезоны' })).toBeDisabled()
  })

  it('one season checked: «Выбрать раздачу…» opens the release table of that season', async () => {
    const { sheet } = await open(adult)
    await userEvent.click(await within(sheet).findByRole('radio', { name: 'Выбрать сезоны' }))
    expect(within(sheet).getByRole('button', { name: 'Выбрать раздачу…' })).toBeDisabled()
    await userEvent.click(within(sheet).getByRole('checkbox', { name: 'Сезон 2' }))
    await userEvent.click(within(sheet).getByRole('button', { name: 'Выбрать раздачу…' }))
    expect(await screen.findByRole('dialog', { name: 'Раздачи: Сёгун, сезон 3' })).toBeInTheDocument()
  })
})

describe('the POST’s answers', () => {
  it('a double click sends one POST', async () => {
    let release!: () => void
    answer = () => new Promise<Response>((r) => (release = () => r(json(queued()))))
    const { calls, sheet } = await open(adult)
    const go = await within(sheet).findByRole('button', { name: 'Докачать: 3 серии + 1 сезон' })
    await userEvent.dblClick(go)
    await userEvent.click(go)
    await waitFor(() => expect(restPosts(calls)).toHaveLength(1))
    release()
    expect(await screen.findByText(/Ищем раздачи/)).toBeInTheDocument()
    expect(restPosts(calls)).toHaveLength(1)
  })

  it('inFlight: says a search already runs, queues nothing, the sheet stays', async () => {
    answer = () => json(queued({ queued: [], inFlight: [{ season: 3 }] }))
    const { calls, sheet } = await open(adult)
    await userEvent.click(await within(sheet).findByRole('button', { name: 'Докачать: 3 серии + 1 сезон' }))
    expect(await within(sheet).findByText(/Этот сериал уже ищется/)).toBeInTheDocument()
    expect(within(sheet).queryByText(/Ищем раздачи/)).not.toBeInTheDocument()
    expect(within(sheet).getByRole('button', { name: 'Докачать: 3 серии + 1 сезон' })).toBeEnabled()
    expect(restPosts(calls)).toHaveLength(1)
  })

  it('later: «Остальное — следующим нажатием», the button stays for the rest and the list is asked again', async () => {
    answer = () => json(queued({ later: 12 }))
    const { calls, sheet } = await open(adult)
    await userEvent.click(await within(sheet).findByRole('button', { name: 'Докачать: 3 серии + 1 сезон' }))
    expect(await within(sheet).findByText(/Ищем раздачи: 3 серии \+ 1 сезон\. .*Остальное — следующим нажатием/)).toBeInTheDocument()
    expect(within(sheet).getByRole('button', { name: /^Докачать: / })).toBeEnabled()
    await waitFor(() => expect(restGets(calls)).toHaveLength(2))
    answer = () => json(queued())
    await userEvent.click(within(sheet).getByRole('button', { name: /^Докачать: / }))
    await waitFor(() => expect(restPosts(calls)).toHaveLength(2))
  })

  it('nothing queued: says everything is held or downloading', async () => {
    answer = () => json(queued({ queued: [], skipped: [{ season: 2, reason: 'downloading' }] }))
    const { sheet } = await open(adult)
    await userEvent.click(await within(sheet).findByRole('button', { name: 'Докачать: 3 серии + 1 сезон' }))
    expect(await within(sheet).findByText('Нечего добавлять: всё уже скачано или загружается.')).toBeInTheDocument()
  })

  it('a failed POST says the server’s words', async () => {
    answer = () => json({ error: 'Каталог сериалов сейчас недоступен', code: 'unavailable' }, 503)
    const { sheet } = await open(adult)
    await userEvent.click(await within(sheet).findByRole('button', { name: 'Докачать: 3 серии + 1 сезон' }))
    expect(await within(sheet).findByRole('alert')).toHaveTextContent('Каталог сериалов сейчас недоступен')
  })
})

describe('the answer under the season list (the sheet body scrolls on a phone)', () => {
  const scrollIntoView = vi.fn()
  beforeEach(() => {
    scrollIntoView.mockClear()
    Element.prototype.scrollIntoView = scrollIntoView // jsdom has none
  })
  afterEach(() => {
    delete (Element.prototype as { scrollIntoView?: unknown }).scrollIntoView
  })

  const shown = (note: HTMLElement) => {
    expect(scrollIntoView).toHaveBeenCalledWith({ block: 'nearest' })
    expect(scrollIntoView.mock.contexts).toContain(note)
  }

  it('«already searching» is scrolled into view, not left below the fold', async () => {
    answer = () => json(queued({ queued: [], inFlight: [{ season: 3 }] }))
    const { sheet } = await open(adult)
    await userEvent.click(await within(sheet).findByRole('button', { name: 'Докачать: 3 серии + 1 сезон' }))
    shown(await within(sheet).findByText(/Этот сериал уже ищется/))
  })

  it('«nothing to add» is scrolled into view', async () => {
    answer = () => json(queued({ queued: [], skipped: [{ season: 2, reason: 'downloading' }] }))
    const { sheet } = await open(adult)
    await userEvent.click(await within(sheet).findByRole('button', { name: 'Докачать: 3 серии + 1 сезон' }))
    shown(await within(sheet).findByText(/Нечего добавлять/))
  })

  it('a failed POST’s error is scrolled into view', async () => {
    answer = () => json({ error: 'Каталог сериалов сейчас недоступен', code: 'unavailable' }, 503)
    const { sheet } = await open(adult)
    await userEvent.click(await within(sheet).findByRole('button', { name: 'Докачать: 3 серии + 1 сезон' }))
    shown(await within(sheet).findByRole('alert'))
  })
})

describe('the old sheet when the server cannot tell', () => {
  it('503 «unavailable»: the season Select, «Скачать» downloads that season through x/acquire', async () => {
    rest = json({ error: 'Каталог сериалов сейчас недоступен', code: 'unavailable' }, 503)
    const { calls, sheet } = await open(adult)
    await userEvent.click(await within(sheet).findByRole('button', { name: /^Сезон: / }))
    await userEvent.click(screen.getByRole('menuitemradio', { name: '2' }))
    expect(within(sheet).queryByRole('radio', { name: 'Всё недостающее' })).not.toBeInTheDocument()
    await userEvent.click(within(sheet).getByRole('button', { name: 'Скачать' }))
    await waitFor(() => expect(acquires(calls).map((b) => (b as { season?: number }).season)).toEqual([2]))
    expect(restPosts(calls)).toEqual([])
  })

  it('any other failure (a 500) also gives the old sheet', async () => {
    rest = json({ error: 'Не получилось' }, 500)
    const { sheet } = await open(adult)
    expect(await within(sheet).findByRole('button', { name: /^Сезон: / })).toBeInTheDocument()
  })

  it('no aired season (an empty list): the old sheet', async () => {
    rest = { seasons: [], quality: '1080p', qualityFrom: 'default' }
    const { sheet } = await open(adult)
    expect(await within(sheet).findByRole('button', { name: /^Сезон: / })).toBeInTheDocument()
    expect(within(sheet).queryByText('Сезон 1')).not.toBeInTheDocument()
  })
})

describe('in English', () => {
  it('the rows and the button', async () => {
    setLanguagePref('en')
    const calls = serve(adult, addon as never, { title: show })
    await signIn(adult)
    renderAt('/title/series/77')
    await screen.findByRole('heading', { name: 'Сёгун' })
    await userEvent.click(await screen.findByRole('button', { name: 'Download' }))
    const sheet = await screen.findByRole('dialog', { name: 'Download to the server' })
    expect(await within(sheet).findByRole('button', { name: 'Download: 3 episodes + 1 season' })).toBeEnabled()
    expect(row2(sheet)).toHaveTextContent('◐ 6 of 10 episodes, 1 downloading')
    expect(within(sheet).getByText('as already downloaded')).toBeInTheDocument()
    await userEvent.click(within(sheet).getByRole('radio', { name: 'Choose Seasons' }))
    await userEvent.click(within(sheet).getByRole('checkbox', { name: 'Season 2' }))
    expect(within(sheet).getByRole('button', { name: 'Download: 1 season' })).toBeEnabled()
    expect(restPosts(calls)).toEqual([])
  })
})
const row2 = (sheet: HTMLElement) => within(sheet).getByText('Season 2').closest('li') as HTMLElement

describe('the button’s words fit a phone', () => {
  // the sheet's primary button is one line: 340 px at 390 px, room for about 36 characters before «…»
  const ROOM = 36
  const big = { episodes: 99, seasons: 10 }
  it.each(['ru', 'en'] as const)('%s: «Докачать/Скачать: 99 episodes + 10 seasons» is not cut off', (lang) => {
    const t = (k: Parameters<typeof translate>[1], v?: Record<string, string | number>) => translate(lang, k, v)
    for (const key of ['rest.go.more', 'rest.go.new'] as const) {
      expect(translate(lang, key, { what: workText(t, big) }).length).toBeLessThanOrEqual(ROOM)
    }
    for (const key of ['rest.allHave', 'rest.restDownloading', 'rest.choose'] as const) {
      expect(translate(lang, key).length).toBeLessThanOrEqual(ROOM)
    }
  })
})

describe('plurals', () => {
  const ru = (key: Parameters<typeof translate>[1], count: number) => translate('ru', key, { count })
  it('ru: серия/серии/серий, сезон/сезона/сезонов', () => {
    expect([1, 4, 5, 21, 22, 11].map((n) => ru('rest.episodes', n))).toEqual(['1 серия', '4 серии', '5 серий', '21 серия', '22 серии', '11 серий'])
    expect([1, 3, 5, 21, 12].map((n) => ru('rest.seasons', n))).toEqual(['1 сезон', '3 сезона', '5 сезонов', '21 сезон', '12 сезонов'])
    expect([1, 2, 5].map((n) => translate('ru', 'rest.status.partial', { have: 0, count: n }))).toEqual(['◐ 0 из 1 серии', '◐ 0 из 2 серий', '◐ 0 из 5 серий'])
    expect(workText((k, v) => translate('ru', k, v), { episodes: 4, seasons: 1 })).toBe('4 серии + 1 сезон')
    expect(workText((k, v) => translate('ru', k, v), { episodes: 0, seasons: 5 })).toBe('5 сезонов')
  })
  it('workOf counts what the POST queues: a pack as a season, else its missing episodes; held and running rows nothing', () => {
    const rows = [
      season(1, { status: 'partial', have: 3, missing: range(4, 10), pack: true }),
      season(2, { status: 'partial', have: 6, missing: [7, 8, 9, 10] }),
      season(3, { status: 'none', missing: range(1, 5) }),
      season(4, { status: 'have', have: 10, missing: [] }),
      season(5, { status: 'downloading', pending: 10, missing: [] }),
    ]
    expect(workOf(rows)).toEqual({ episodes: 9, seasons: 1 })
  })
  it('en: episode/episodes, season/seasons', () => {
    expect(workText((k, v) => translate('en', k, v), { episodes: 1, seasons: 2 })).toBe('1 episode + 2 seasons')
    expect(translate('en', 'rest.go.new', { what: workText((k, v) => translate('en', k, v), { episodes: 0, seasons: 1 }) })).toBe('Download: 1 season')
  })
})

describe('«Скачать недостающее…» on a library series', () => {
  async function library(user: { id: number }, title: object = show) {
    const calls = serve(user, addon as never, { title, item: libSeries })
    await signIn(user)
    renderAt('/item/10')
    await screen.findByRole('heading', { name: 'Сёгун' })
    return calls
  }

  it('every adult gets it; the page asks nothing, the sheet asks when it opens', async () => {
    const calls = await library(adult)
    const open = await screen.findByRole('button', { name: 'Скачать недостающее…' })
    await new Promise((r) => setTimeout(r, 20))
    expect(restGets(calls)).toEqual([])
    await userEvent.click(open)
    const sheet = await screen.findByRole('dialog', { name: 'Скачать на сервер' })
    expect(await within(sheet).findByRole('button', { name: 'Докачать: 3 серии + 1 сезон' })).toBeEnabled()
    expect(restGets(calls)).toHaveLength(1)
    expect(screen.queryByRole('button', { name: 'Добавить сезон…' })).not.toBeInTheDocument()
  })

  it('«Выбрать раздачу…» opens the season left checked, a partly held one too (S1 held, S2 partly, S3 missing)', async () => {
    rest = {
      seasons: [season(1, { have: 10, status: 'have', missing: [] }), season(2, { have: 6, status: 'partial', missing: [7, 8, 9, 10] }), season(3, { aired: 8, missing: range(1, 8), pack: true })],
      quality: '1080p',
      qualityFrom: 'library',
    }
    const libWithTwo = { ...libSeries, seasons: [...libSeries.seasons, { ...libSeries.seasons[0]!, id: 21, number: 2, title: 'Сезон 2' }] }
    const calls = serve(adult, addon as never, { title: show, item: libWithTwo })
    await signIn(adult)
    renderAt('/item/10')
    await userEvent.click(await screen.findByRole('button', { name: 'Скачать недостающее…' }))
    const sheet = await screen.findByRole('dialog', { name: 'Скачать на сервер' })
    await userEvent.click(await within(sheet).findByRole('radio', { name: 'Выбрать сезоны' }))
    await userEvent.click(within(sheet).getByRole('checkbox', { name: 'Сезон 3' }))
    await userEvent.click(within(sheet).getByRole('button', { name: 'Выбрать раздачу…' }))
    expect(await screen.findByRole('dialog', { name: 'Раздачи: Сёгун, сезон 2' })).toBeInTheDocument()
    await waitFor(() => expect(calls.some((c) => c.url.includes(`${X}releases`) && new URL(c.url, 'http://x').searchParams.get('season') === '2')).toBe(true))
  })

  it.each([
    ['everything held', allHeld, 'Всё уже скачано'],
    ['the rest downloading', everything, 'Остальное уже качается'],
  ] as const)('nothing left to choose, %s: the button says %s', async (_, seriesRest, button) => {
    rest = seriesRest
    await library(admin)
    await userEvent.click(await screen.findByRole('button', { name: 'Скачать недостающее…' }))
    const sheet = await screen.findByRole('dialog', { name: 'Скачать на сервер' })
    expect(await within(sheet).findByRole('button', { name: button })).toBeDisabled()
  })

  it('503 «unavailable»: the old season Select over the seasons not on the server', async () => {
    rest = json({ error: 'Каталог сериалов сейчас недоступен', code: 'unavailable' }, 503)
    const calls = await library(adult)
    await userEvent.click(await screen.findByRole('button', { name: 'Скачать недостающее…' }))
    const sheet = await screen.findByRole('dialog', { name: 'Скачать на сервер' })
    await userEvent.click(await within(sheet).findByRole('button', { name: /^Сезон: / }))
    // season 1 is on the server
    expect(screen.getAllByRole('menuitemradio').map((m) => m.textContent)).toEqual(['2', '3', '4', 'Все сезоны'])
    await userEvent.click(screen.getByRole('menuitemradio', { name: '3' }))
    await userEvent.click(within(sheet).getByRole('button', { name: 'Скачать' }))
    await waitFor(() => expect(acquires(calls).map((b) => (b as { season?: number }).season)).toEqual([3]))
  })

  it('a 500 in the fallback with every season on the server: says so', async () => {
    rest = json({ error: 'Не получилось' }, 500)
    await library(adult, { ...show, seasons: [{ number: 1, episodes: 1 }] })
    await userEvent.click(await screen.findByRole('button', { name: 'Скачать недостающее…' }))
    expect(await screen.findByText('Все сезоны уже на сервере.')).toBeInTheDocument()
  })

  it('a kid gets nothing and asks nothing', async () => {
    const calls = await library(kid)
    await new Promise((r) => setTimeout(r, 30))
    expect(screen.queryByRole('button', { name: 'Скачать недостающее…' })).not.toBeInTheDocument()
    expect(restGets(calls)).toEqual([])
  })
})
