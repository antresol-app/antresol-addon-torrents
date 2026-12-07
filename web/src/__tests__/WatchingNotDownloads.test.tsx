// A film that is only watched online (mode «stream», not kept) is not a
// download: it has its own section on the downloads page, is left out of
// «Загружается: N» and out of the header count (see badge.test.tsx).
import { afterEach, describe, expect, it, vi } from 'vitest'
import { render, screen, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import type { Torrent } from '../types'
import { Downloads } from '../pages/Downloads'

const json = (body: unknown) => new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } })

const tor = (o: Partial<Torrent>): Torrent => ({
  infoHash: 'a'.repeat(40), name: 'Dune.2021.mkv', title: 'Дюна', kind: 'movie', mode: 'download', status: 'downloading', size: 100, done: 40,
  downRate: 1000, upRate: 0, uploaded: 0, downloaded: 40, peers: 3, seeds: 1, ratio: 0, itemId: null, addedAt: '2026-10-25T10:00:00Z',
  saveDir: '/t', organized: false, ...o,
})
const watched = (o: Partial<Torrent> = {}) => tor({ infoHash: 'b'.repeat(40), name: 'Games.mkv', title: 'Голодные игры', mode: 'stream', size: 45_000, done: 75, ...o })

function show(list: Torrent[]) {
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => (String(input).endsWith('/api/addons/torrents/x/admin/torrents') ? json(list) : json({ error: 'нет' }))))
  render(
    <MemoryRouter>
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
})
