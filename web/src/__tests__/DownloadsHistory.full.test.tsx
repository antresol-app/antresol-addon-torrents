// «История»: the downloads that left the list (released after download,
// removed, a direct download no longer listed) with their files in the
// library — the last section of the downloads page, the same row as the
// others; «Открыть в медиатеке», «Убрать из истории» and «Очистить
// историю» never touch the files.
import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router'
import type { HistoryEntry, Torrent } from '../types'
import { Downloads } from '../pages/Downloads'
import { historyPath } from '../pages/DownloadRow'

type Ev = { type: string; data: unknown }
let emit: ((e: Ev) => void) | null = null
vi.mock('@antresol/addon-sdk', async (orig) => ({
  ...(await orig<typeof import('@antresol/addon-sdk')>()),
  useEvents: (h: (e: Ev) => void, types?: readonly string[]) => {
    emit = (e) => (!types || types.includes(e.type)) && h(e)
  },
}))

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })

const tor = (o: Partial<Torrent>): Torrent => ({
  infoHash: 'a'.repeat(40), name: 'Dune.2021.mkv', title: 'Дюна', kind: 'movie', mode: 'download', status: 'downloading', size: 100, done: 40,
  downRate: 1000, upRate: 0, uploaded: 0, downloaded: 40, peers: 3, seeds: 1, ratio: 0, itemId: null, addedAt: '2026-10-25T10:00:00Z',
  saveDir: '/t', organized: false, ...o,
})

const past = (o: Partial<HistoryEntry> = {}): HistoryEntry => ({
  infoHash: '0cde8e877592568f70a1133bd3f2714ca514f4c4', kind: 'series', title: 'Миллиарды', tmdbId: 62852, season: 1, name: 'Billions.S01.1080p',
  size: 34.5e9, files: 12, addedByName: 'Мама',
  endedAt: '2026-11-20T16:35:25Z', reason: 'released', ...o,
})

type Call = { method: string; path: string }
let calls: Call[] = []

function show(list: Torrent[], history: HistoryEntry[] | 'fail', at = '/downloads', clearFails = false) {
  calls = []
  let rows = history === 'fail' ? [] : [...history]
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const path = String(input).replace(/^.*\/api\/addons\/torrents\/x\//, '')
      const method = init?.method ?? 'GET'
      calls.push({ method, path })
      if (path === 'admin/torrents') return json(list)
      if (path === 'admin/history' && method === 'GET') return history === 'fail' ? json({ error: 'нет' }, 500) : json(rows)
      if (path === 'admin/history' && method === 'DELETE') return clearFails ? json({ error: 'Диск недоступен' }, 500) : (rows = [], new Response(null, { status: 204 }))
      if (path.startsWith('admin/history/') && method === 'DELETE') {
        const ih = decodeURIComponent(path.slice('admin/history/'.length))
        rows = rows.filter((r) => r.infoHash !== ih)
        return new Response(null, { status: 204 })
      }
      return json({ error: 'нет' }, 404)
    }),
  )
  function Where() {
    const l = useLocation()
    return <p data-testid="where">{l.pathname}</p>
  }
  render(
    <MemoryRouter initialEntries={[at]}>
      <Routes>
        <Route path="/downloads" element={<Downloads />} />
        <Route path="*" element={<Where />} />
      </Routes>
    </MemoryRouter>,
  )
}
const sections = () => screen.getAllByRole('heading', { level: 3 }).map((h) => h.textContent)
const sectionOf = (title: string) => screen.getByRole('heading', { level: 3, name: title }).closest('section')!

afterEach(() => vi.unstubAllGlobals())

describe('Downloads: «История»', () => {
  it('is the last section, with the rows of the others: why it left, the season, the size, the files, who added it', async () => {
    show([tor({}), tor({ infoHash: 'b'.repeat(40), title: 'Матрица', status: 'seeding', done: 100 })], [past()])
    await screen.findAllByTestId('history-card')
    expect(sections()).toEqual(['Загрузки', 'Раздаются', 'История'])
    const row = within(sectionOf('История')).getByTestId('history-card')
    expect(within(row).getByText('Миллиарды')).toBeInTheDocument()
    expect(within(row).getByText('Отпущен')).toBeInTheDocument()
    expect(within(row).getByText('Сезон 1')).toBeInTheDocument()
    expect(within(row).getByText(/^3[24],[15] ГБ$/)).toBeInTheDocument()
    expect(within(row).getByText('12 файлов')).toBeInTheDocument()
    expect(within(row).getByText('Добавил: Мама')).toBeInTheDocument()
    expect(within(sectionOf('История')).getByText(/Их файлы остались в медиатеке/)).toBeInTheDocument()
  })

  it('names why each left: released, removed, a direct download', async () => {
    show([], [past(), past({ infoHash: 'r'.repeat(40), title: 'Дюна', kind: 'movie', season: undefined, reason: 'removed' }),
      past({ infoHash: 'direct-1', title: 'Мастер и Маргарита', kind: 'book', tmdbId: undefined, season: undefined, files: 1, reason: 'direct' })])
    const rows = await screen.findAllByTestId('history-card')
    expect(rows.map((r) => r.querySelector('.word')?.textContent)).toEqual(['Отпущен', 'Убран из списка', 'Загружено'])
    expect(within(rows[2]!).getByText('прямая загрузка')).toBeInTheDocument()
    expect(within(rows[2]!).getByText('1 файл')).toBeInTheDocument()
  })

  it('shows history alone when nothing is listed (no «Загрузок нет»)', async () => {
    show([], [past()])
    await screen.findAllByTestId('history-card')
    expect(sections()).toEqual(['История'])
    expect(screen.queryByText('Загрузок нет')).toBeNull()
  })

  it('a failed history request leaves the page as it was', async () => {
    show([tor({})], 'fail')
    await screen.findAllByTestId('torrent-card')
    expect(sections()).toEqual(['Загрузки'])
  })

  it('follows the section switcher; the status and watched filters leave it out', async () => {
    show([], [past(), past({ infoHash: 'm'.repeat(40), title: 'Группа крови', kind: 'music', tmdbId: undefined, season: undefined, itemId: 10 })], '/downloads?kind=music')
    const rows = await screen.findAllByTestId('history-card')
    expect(rows).toHaveLength(1)
    expect(within(rows[0]!).getByText('Группа крови')).toBeInTheDocument()
  })

  it('the status filter shows no history', async () => {
    show([tor({})], [past()], '/downloads?status=active')
    await screen.findAllByTestId('torrent-card')
    expect(screen.queryByTestId('history-card')).toBeNull()
  })

  it('«Открыть в медиатеке» opens the title page, or the library item of an album', async () => {
    expect(historyPath(past())).toBe('/title/series/62852')
    expect(historyPath(past({ kind: 'music', tmdbId: undefined, itemId: 10 }))).toBe('/item/10')
    expect(historyPath(past({ kind: 'music', tmdbId: undefined }))).toBeUndefined()
    show([], [past()])
    const row = await screen.findByTestId('history-card')
    fireEvent.click(within(row).getByRole('button', { name: 'Открыть в медиатеке' }))
    expect(screen.getByTestId('where')).toHaveTextContent('/title/series/62852')
  })

  it('«Убрать из истории» forgets the row and nothing else', async () => {
    show([], [past(), past({ infoHash: 'r'.repeat(40), title: 'Дюна', kind: 'movie', season: undefined, reason: 'removed' })])
    await screen.findAllByTestId('history-card')
    fireEvent.click(screen.getAllByRole('button', { name: /Действия: Миллиарды/ })[0]!)
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Убрать из истории' }))
    await waitFor(() => expect(screen.getAllByTestId('history-card')).toHaveLength(1))
    expect(screen.queryByText('Миллиарды')).toBeNull()
    const writes = calls.filter((c) => c.method !== 'GET')
    expect(writes).toEqual([{ method: 'DELETE', path: 'admin/history/0cde8e877592568f70a1133bd3f2714ca514f4c4' }])
  })

  it('a row with nothing to open has the same «⋯» as the others, with «Убрать из истории» in it', async () => {
    show([], [past({ kind: 'music', tmdbId: undefined, season: undefined, title: 'Сборник' })])
    const row = await screen.findByTestId('history-card')
    expect(within(row).queryByRole('button', { name: 'Убрать из истории' })).toBeNull()
    fireEvent.click(within(row).getByRole('button', { name: /Действия: Сборник/ }))
    expect(screen.queryByRole('menuitem', { name: 'Открыть в медиатеке' })).toBeNull()
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Убрать из истории' }))
    await waitFor(() => expect(screen.queryByTestId('history-card')).toBeNull())
  })

  it('«Очистить историю…» asks first, then clears every row; the files stay', async () => {
    show([tor({})], [past(), past({ infoHash: 'r'.repeat(40), title: 'Дюна' })])
    await screen.findAllByTestId('history-card')
    fireEvent.click(screen.getByRole('button', { name: 'Очистить историю…' }))
    expect(await screen.findByText('Файлы в медиатеке останутся.', { exact: false })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Очистить' }))
    await waitFor(() => expect(screen.queryByTestId('history-card')).toBeNull())
    expect(sections()).toEqual(['Загрузки'])
    expect(calls.filter((c) => c.method !== 'GET')).toEqual([{ method: 'DELETE', path: 'admin/history' }])
  })

  it('a download that leaves the list (released) is fetched into history', async () => {
    const seeding = tor({ infoHash: 'b'.repeat(40), title: 'Матрица', status: 'seeding', done: 100 })
    show([seeding], [])
    await screen.findAllByTestId('torrent-card')
    const before = calls.filter((c) => c.path === 'admin/history').length
    act(() => emit!({ type: 'addon.torrents.admin.progress', data: [seeding] }))
    expect(calls.filter((c) => c.path === 'admin/history').length).toBe(before)
    act(() => emit!({ type: 'addon.torrents.admin.progress', data: [] }))
    expect(calls.filter((c) => c.path === 'admin/history').length).toBe(before + 1)
  })

  it('a download listed again is shown once, in the list, not in history', async () => {
    show([tor({ infoHash: past().infoHash, title: 'Миллиарды' })], [past(), past({ infoHash: 'r'.repeat(40), title: 'Дюна' })])
    await screen.findAllByTestId('history-card')
    expect(screen.getAllByTestId('history-card')).toHaveLength(1)
    expect(within(sectionOf('История')).queryByText('Миллиарды')).toBeNull()
    expect(screen.getAllByText('Миллиарды')).toHaveLength(1)
  })

  it('a failed «Очистить историю» says so, as the page says its other failures, and keeps the rows', async () => {
    show([], [past()], '/downloads', true)
    await screen.findAllByTestId('history-card')
    fireEvent.click(screen.getByRole('button', { name: 'Очистить историю…' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Очистить' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Диск недоступен')
    expect(screen.getAllByTestId('history-card')).toHaveLength(1)
  })

  it('after a download leaves the list, history is asked once more a little later', async () => {
    const seeding = tor({ infoHash: 'b'.repeat(40), title: 'Матрица', status: 'seeding', done: 100 })
    show([seeding], [])
    await screen.findAllByTestId('torrent-card')
    const before = calls.filter((c) => c.path === 'admin/history').length
    act(() => emit!({ type: 'addon.torrents.admin.progress', data: [] }))
    expect(calls.filter((c) => c.path === 'admin/history').length).toBe(before + 1)
    await waitFor(() => expect(calls.filter((c) => c.path === 'admin/history').length).toBe(before + 2), { timeout: 3000 })
  })
})
