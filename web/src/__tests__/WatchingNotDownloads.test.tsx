// A film that is only watched online (mode «stream», not kept) is not a
// download: it has its own section on the downloads page, is left out of
// «Загружается: N» and out of the header count (see badge.test.tsx).
import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, render, screen, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import type { Torrent } from '../types'
import { Downloads } from '../pages/Downloads'

// the page's own list events: addon.torrents.admin.progress
type Ev = { type: string; data: unknown }
let emit: ((e: Ev) => void) | null = null
vi.mock('@antresol/addon-sdk', async (orig) => ({
  ...(await orig<typeof import('@antresol/addon-sdk')>()),
  useEvents: (h: (e: Ev) => void, types?: readonly string[]) => {
    emit = (e) => (!types || types.includes(e.type)) && h(e)
  },
}))

const json = (body: unknown) => new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } })

const tor = (o: Partial<Torrent>): Torrent => ({
  infoHash: 'a'.repeat(40), name: 'Dune.2021.mkv', title: 'Дюна', kind: 'movie', mode: 'download', status: 'downloading', size: 100, done: 40,
  downRate: 1000, upRate: 0, uploaded: 0, downloaded: 40, peers: 3, seeds: 1, ratio: 0, itemId: null, addedAt: '2026-10-25T10:00:00Z',
  saveDir: '/t', organized: false, ...o,
})
const watched = (o: Partial<Torrent> = {}) => tor({ infoHash: 'b'.repeat(40), name: 'Games.mkv', title: 'Голодные игры', mode: 'stream', size: 45_000, done: 75, ...o })

function show(list: Torrent[], at = '/downloads') {
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => (String(input).endsWith('/api/addons/torrents/x/admin/torrents') ? json(list) : json({ error: 'нет' }))))
  render(
    <MemoryRouter initialEntries={[at]}>
      <Downloads />
    </MemoryRouter>,
  )
}
const sections = () => screen.getAllByRole('heading', { level: 3 }).map((h) => h.textContent)
const sectionOf = (title: string) => screen.getByRole('heading', { level: 3, name: title }).closest('section')!

afterEach(() => vi.unstubAllGlobals())

describe('Downloads: films watched online', () => {
  it('lists them under their own heading, apart from the real downloads', async () => {
    show([tor({}), watched()])
    await screen.findAllByTestId('torrent-card')
    expect(sections()).toEqual(['Загрузки', 'Смотрят сейчас'])
    expect(within(sectionOf('Загрузки')).getAllByTestId('torrent-card')).toHaveLength(1)
    expect(within(sectionOf('Загрузки')).getByText('Дюна')).toBeInTheDocument()
    expect(within(sectionOf('Смотрят сейчас')).getAllByTestId('torrent-card')).toHaveLength(1)
    expect(within(sectionOf('Смотрят сейчас')).getByText('Голодные игры')).toBeInTheDocument()
  })

  it('has no «Загрузки» section when only watching, and counts nothing as downloading', async () => {
    show([watched(), watched({ infoHash: 'c'.repeat(40), title: 'И вспыхнет пламя', status: 'queued' })])
    await screen.findAllByTestId('torrent-card')
    expect(sections()).toEqual(['Смотрят сейчас'])
    expect(screen.queryByText(/Загружается:/)).toBeNull()
    expect(screen.getByText(/Смотрят сейчас: 2/)).toBeInTheDocument()
  })

  it('counts only the real downloads in «Загружается» and «На паузе или ждёт места»', async () => {
    show([tor({}), tor({ infoHash: 'd'.repeat(40), status: 'paused' }), watched(), watched({ infoHash: 'e'.repeat(40), status: 'paused' })])
    await screen.findAllByTestId('torrent-card')
    const sub = screen.getByText(/Загружается:/).textContent
    expect(sub).toContain('Загружается: 1')
    expect(sub).toContain('На паузе или ждёт места: 1')
    expect(sub).toContain('Смотрят сейчас: 2')
    expect(sections()).toEqual(['Загрузки', 'Смотрят сейчас'])
  })

  it('a watched film that has finished downloading goes with the seeding ones, not the watched', async () => {
    show([watched({ status: 'seeding', done: 45_000 })])
    await screen.findAllByTestId('torrent-card')
    expect(sections()).toEqual(['Раздаются'])
  })

  it('a watched film that failed stays under «Смотрят сейчас» with its error, as any failed row shows it', async () => {
    show([tor({}), watched({ status: 'error', error: 'Файлы раздачи не найдены: /x' })])
    await screen.findAllByTestId('torrent-card')
    expect(sections()).toEqual(['Загрузки', 'Смотрят сейчас'])
    const failed = within(sectionOf('Смотрят сейчас')).getByTestId('torrent-card')
    expect(failed).toHaveAttribute('data-state', 'error')
    expect(within(failed).getByText('Ошибка')).toBeInTheDocument()
    expect(within(failed).getByText('Файлы раздачи не найдены: /x')).toBeInTheDocument()
    // it is not counted anywhere as a download
    expect(screen.getByText(/Загружается:/).textContent).toContain('Загружается: 1')
  })

  it('the «Загружаются» filter keeps the downloads only; «Ошибка» still finds a failed watched film', async () => {
    const list = [tor({}), watched(), watched({ infoHash: 'c'.repeat(40), title: 'И вспыхнет пламя', status: 'error', error: 'нет места' })]
    show(list, '/downloads?status=active')
    await screen.findAllByTestId('torrent-card')
    expect(sections()).toEqual(['Загрузки'])
    expect(screen.getAllByTestId('torrent-card')).toHaveLength(1)
    expect(screen.queryByText('Голодные игры')).toBeNull()
  })

  it('«Ошибка» still lists a failed watched film', async () => {
    show([tor({}), watched({ status: 'error', error: 'нет места' })], '/downloads?status=error')
    await screen.findAllByTestId('torrent-card')
    expect(sections()).toEqual(['Смотрят сейчас'])
  })

  it('the same torrent kept with «На сервер» (mode stream → download) moves to «Загрузки» and counts as a download', async () => {
    show([watched()])
    await screen.findAllByTestId('torrent-card')
    expect(sections()).toEqual(['Смотрят сейчас'])
    expect(screen.queryByText(/Загружается:/)).toBeNull()
    act(() => emit!({ type: 'addon.torrents.admin.progress', data: [watched({ mode: 'download' })] }))
    expect(sections()).toEqual(['Загрузки'])
    expect(within(sectionOf('Загрузки')).getByText('Голодные игры')).toBeInTheDocument()
    expect(screen.getByText(/Загружается: 1/)).toBeInTheDocument()
    expect(screen.queryByText(/Смотрят сейчас/)).toBeNull()
  })
})
