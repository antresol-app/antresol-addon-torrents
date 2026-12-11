// An anime whose releases count their own seasons (the library's list has
// one long season): the release table offers «Сезон аниме» — «Все сезоны»
// or each of its seasons with the library's episodes — searches that season
// by its own names (animeSeason), tags each release with the episodes it
// holds, and downloads a pick into the library's season it holds.
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { resetAddonsForTests } from '@antresol/test-registry'
import { session } from '@antresol/test-core/state/session'
import { setLanguagePref } from '@antresol/test-core/i18n/core'
import { coversText } from '@antresol/test-addon/shared/ReleaseTable'
import { adult, json, posts, registerTheAddon, renderAt, serve, signIn, X } from './page'

const show = {
  tmdbId: 220542, kind: 'series', title: 'Монолог фармацевта', year: 2023, poster: '', backdrop: '', overview: '', inLibrary: false,
  libraryItemId: null, genres: [], seasons: [{ number: 1, episodes: 59 }],
}
const animeSeasons = [
  { season: 1, name: 'Season 1', from: [1, 1], to: [1, 24], episodes: 24 },
  { season: 2, name: 'Season 2', from: [1, 25], to: [1, 48], episodes: 24 },
  { season: 3, name: 'Season 3', from: [1, 49], to: [1, 59], episodes: 11 },
]
const pack = {
  title: '[Grp] Kusuriya no Hitorigoto S3 [01-11] [1080p]', link: 'https://tracker.test/dl/3', size: 1, seeders: 5, leechers: 0,
  sourceId: 3, sourceName: 'Tracker', resolution: 1080, score: 10, reasons: [], covers: { season: 1, episode: 49, episodeEnd: 59 },
}

let seasons: unknown[] = animeSeasons

function addon(url: string): Response | undefined {
  if (url.includes(`${X}series/220542/anime-seasons`)) return json({ seasons })
  if (url.includes(`${X}series/220542/rest`)) return json({ error: 'Каталог сериалов сейчас недоступен', code: 'unavailable' }, 503)
  if (url.includes(`${X}releases`)) return json({ releases: [pack], rejected: [], failed: [] })
  return undefined
}

async function openReleases() {
  const calls = serve(adult, addon as never, { title: show })
  await signIn(adult)
  renderAt('/title/series/220542')
  await screen.findByRole('heading', { name: 'Монолог фармацевта' })
  await userEvent.click(await screen.findByRole('button', { name: 'Скачать' }))
  const sheet = await screen.findByRole('dialog', { name: 'Скачать на сервер' })
  await userEvent.click(await within(sheet).findByRole('button', { name: 'Выбрать раздачу…' }))
  return calls
}

const releaseURLs = (calls: { url: string; method: string }[]) => calls.filter((c) => c.method === 'GET' && c.url.includes(`${X}releases`)).map((c) => c.url)

beforeAll(registerTheAddon)
afterAll(() => resetAddonsForTests())
beforeEach(() => {
  localStorage.clear()
  seasons = animeSeasons
})
afterEach(() => {
  vi.unstubAllGlobals()
  session.reset()
  setLanguagePref('system')
})

describe('anime seasons in the release table', () => {
  it('«Все сезоны» first, then a season: its own search, tags, and the pick goes to the library’s season', async () => {
    const calls = await openReleases()
    const dialog = await screen.findByRole('dialog', { name: 'Раздачи: Монолог фармацевта, все сезоны' })
    expect(await within(dialog).findByText('серии 49–59')).toBeInTheDocument()
    await waitFor(() => expect(releaseURLs(calls).at(-1)).not.toMatch(/animeSeason=|season=/))

    await userEvent.click(within(dialog).getByRole('button', { name: /^Сезон аниме: / }))
    await userEvent.click(screen.getByRole('menuitemradio', { name: 'Сезон 3 · серии 49–59' }))
    expect(await screen.findByRole('dialog', { name: 'Раздачи: Монолог фармацевта, сезон 3' })).toBeInTheDocument()
    await waitFor(() => expect(releaseURLs(calls).at(-1)).toMatch(/animeSeason=3/))

    await userEvent.click(await within(screen.getByRole('dialog')).findByRole('button', { name: 'Загрузить' }))
    await waitFor(() => expect(posts(calls, `${X}acquire`)).toHaveLength(1))
    expect(posts(calls, `${X}acquire`)[0]).toMatchObject({ tmdbId: 220542, season: 1, releaseLink: 'https://tracker.test/dl/3' })
  })

  it('a title with no seasons of its own: no «Сезон аниме»', async () => {
    seasons = []
    await openReleases()
    const dialog = await screen.findByRole('dialog', { name: 'Раздачи: Монолог фармацевта, сезон 1' })
    await within(dialog).findByText(pack.title)
    expect(within(dialog).queryByRole('button', { name: /^Сезон аниме: / })).not.toBeInTheDocument()
  })
})

describe('coversText', () => {
  it('says the library’s episodes', () => {
    expect(coversText({ covers: { season: 1, episode: 49, episodeEnd: 59 } })).toBe('серии 49–59')
    expect(coversText({ covers: { season: 1, episode: 53 } })).toBe('серия 53')
    expect(coversText({ covers: { season: 2, episode: 1, episodeEnd: 12 } })).toBe('сезон 2: серии 1–12')
    expect(coversText({ covers: { season: 1 } })).toBe('весь сезон 1')
    expect(coversText({})).toBe('')
  })
})
