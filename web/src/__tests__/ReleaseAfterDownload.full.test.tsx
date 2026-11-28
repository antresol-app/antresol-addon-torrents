// «Отпускать торренты после загрузки» (a finished torrent leaves the list,
// its files stay in the library): the settings row with its confirm, and a
// finished torrent's «Не отпускать» and «Отпустить сейчас».
import { afterEach, describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router'
import type { Torrent } from '../types'
import { DownloadRow } from '../pages/DownloadRow'
import { ReleaseAfterDownloadRow } from '../pages/Settings'

const GB = 1024 ** 3
const json = (b: unknown, status = 200) => new Response(JSON.stringify(b), { status, headers: { 'Content-Type': 'application/json' } })
const SETTING = '/api/addons/torrents/x/admin/settings/release-after-download'
const NAME = 'Отпускать торренты после загрузки'

type Call = { method: string; url: string; body: unknown }

/** A server: the setting and what turning it on would release; every write is noted. */
function server(o: { on?: boolean; count?: number; bytes?: number; failPut?: boolean } = {}) {
  const calls: Call[] = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input)
      const method = init?.method ?? 'GET'
      if (method !== 'GET') calls.push({ method, url, body: init?.body ? JSON.parse(String(init.body)) : undefined })
      if (url.endsWith(SETTING)) {
        if (method === 'PUT') return o.failPut ? json({ error: 'не сохранилось' }, 500) : new Response(null, { status: 204 })
        return json({ on: o.on ?? false, releasable: { count: o.count ?? 0, bytes: o.bytes ?? 0 } })
      }
      return new Response(null, { status: 204 })
    }),
  )
  return calls
}

afterEach(() => vi.unstubAllGlobals())

describe('«Отпускать торренты после загрузки»', () => {
  it('is off by default; turning it on asks first, with how many torrents and how many GB it touches', async () => {
    const calls = server({ count: 3, bytes: 5 * GB })
    render(<ReleaseAfterDownloadRow />)
    const toggle = await screen.findByRole('switch', { name: NAME })
    await waitFor(() => expect(toggle).toBeEnabled())
    expect(toggle).not.toBeChecked()
    await userEvent.click(toggle)
    // nothing is saved before the answer
    expect(calls).toEqual([])
    const sheet = await screen.findByRole('alertdialog')
    expect(sheet).toHaveTextContent(
      'Завершённые загрузки будут убираться из списка торрентов, а их файлы — оставаться в медиатеке, чтобы Antresol мог их сжать. ' +
        'Докачать новые серии в такой торрент или перепроверить его будет нельзя — только добавить заново. ' +
        'Сейчас это коснётся 3 торрентов (5 ГБ). ' +
        'Торренты с отметкой «Не отпускать» и сериалы, которые ещё выходят, остаются.',
    )
    await userEvent.click(within(sheet).getByRole('button', { name: 'Включить' }))
    await waitFor(() => expect(calls).toEqual([{ method: 'PUT', url: SETTING, body: { on: true } }]))
    await waitFor(() => expect(screen.getByRole('switch', { name: NAME })).toBeChecked())
  })

  it('«Отмена» leaves it off and sends nothing', async () => {
    const calls = server({ count: 1, bytes: 1.5 * GB })
    render(<ReleaseAfterDownloadRow />)
    await userEvent.click(await screen.findByRole('switch', { name: NAME }))
    const sheet = await screen.findByRole('alertdialog')
    expect(sheet).toHaveTextContent('Сейчас это коснётся 1 торрента (1,5 ГБ).')
    await userEvent.click(within(sheet).getByRole('button', { name: 'Отмена' }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    expect(screen.getByRole('switch', { name: NAME })).not.toBeChecked()
    expect(calls).toEqual([])
  })

  it('turning it off needs no question', async () => {
    const calls = server({ on: true })
    render(<ReleaseAfterDownloadRow />)
    const toggle = await screen.findByRole('switch', { name: NAME })
    await waitFor(() => expect(toggle).toBeChecked())
    await userEvent.click(toggle)
    expect(screen.queryByRole('alertdialog')).toBeNull()
    await waitFor(() => expect(calls).toEqual([{ method: 'PUT', url: SETTING, body: { on: false } }]))
    await waitFor(() => expect(screen.getByRole('switch', { name: NAME })).not.toBeChecked())
  })

  it('a refused save says so and leaves the toggle where it was', async () => {
    server({ failPut: true })
    render(<ReleaseAfterDownloadRow />)
    await userEvent.click(await screen.findByRole('switch', { name: NAME }))
    await userEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Включить' }))
    expect(await screen.findByText('не сохранилось')).toBeInTheDocument()
    expect(screen.getByRole('switch', { name: NAME })).not.toBeChecked()
  })
})

const tor = (o: Partial<Torrent> = {}): Torrent => ({
  infoHash: 'a'.repeat(40),
  name: 'Dune.2021.2160p',
  title: 'Дюна',
  mode: 'download',
  status: 'seeding',
  size: 30 * GB,
  done: 30 * GB,
  downRate: 0,
  upRate: 0,
  uploaded: 0,
  downloaded: 30 * GB,
  peers: 0,
  seeds: 0,
  ratio: 0,
  itemId: null,
  addedAt: '2026-11-01T10:00:00Z',
  saveDir: '/t',
  organized: true,
  kind: 'movie',
  ...o,
})

const show = (t: Torrent) =>
  render(
    <MemoryRouter>
      <ul>
        <DownloadRow t={t} onChanged={() => {}} />
      </ul>
    </MemoryRouter>,
  )

const openMenu = async () => userEvent.click(within(screen.getByTestId('torrent-card')).getByRole('button', { name: 'Действия: Дюна' }))

describe('a finished torrent', () => {
  it('«Не отпускать» marks it and «Отпускать как обычно» takes the mark off', async () => {
    const calls = server()
    show(tor())
    await openMenu()
    await userEvent.click(screen.getByRole('menuitem', { name: 'Не отпускать' }))
    await waitFor(() => expect(calls).toEqual([{ method: 'PUT', url: `/api/addons/torrents/x/admin/torrents/${'a'.repeat(40)}/keep-listed`, body: { on: true } }]))
  })

  it('marked «Не отпускать»: shows it, and the menu offers to take the mark off; «Отпустить сейчас» is not offered', async () => {
    const calls = server()
    show(tor({ keepListed: true }))
    expect(within(screen.getByTestId('torrent-card')).getByText('Не отпускать')).toBeInTheDocument()
    await openMenu()
    expect(screen.queryByRole('menuitem', { name: 'Отпустить сейчас' })).toBeNull()
    await userEvent.click(screen.getByRole('menuitem', { name: 'Отпускать как обычно' }))
    await waitFor(() => expect(calls).toEqual([{ method: 'PUT', url: `/api/addons/torrents/x/admin/torrents/${'a'.repeat(40)}/keep-listed`, body: { on: false } }]))
  })

  it('«Отпустить сейчас» asks, then releases it', async () => {
    const calls = server()
    show(tor())
    await openMenu()
    await userEvent.click(screen.getByRole('menuitem', { name: 'Отпустить сейчас' }))
    const sheet = await screen.findByRole('alertdialog')
    expect(sheet).toHaveTextContent('Отпустить «Дюна»?')
    expect(sheet).toHaveTextContent('Файлы останутся в медиатеке')
    expect(calls).toEqual([])
    await userEvent.click(within(sheet).getByRole('button', { name: 'Отпустить' }))
    await waitFor(() => expect(calls).toEqual([{ method: 'POST', url: `/api/addons/torrents/x/admin/torrents/${'a'.repeat(40)}/release`, body: {} }]))
  })

  it('a refusal of «Отпустить сейчас» is shown on the row', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => json({ error: 'Сериал ещё выходит' }, 400)))
    show(tor())
    await openMenu()
    await userEvent.click(screen.getByRole('menuitem', { name: 'Отпустить сейчас' }))
    await userEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Отпустить' }))
    expect(await screen.findByText('Сериал ещё выходит')).toBeInTheDocument()
  })

  it('what cannot be released offers neither: a download in progress, a stream, a direct download', async () => {
    for (const t of [tor({ status: 'downloading', done: 3 * GB }), tor({ mode: 'stream' }), tor({ direct: true, status: 'done', infoHash: 'direct-1' })]) {
      const { unmount } = show(t)
      const row = screen.getByTestId('torrent-card')
      const trigger = within(row).queryByRole('button', { name: 'Действия: Дюна' })
      if (trigger) {
        await userEvent.click(trigger)
        expect(screen.queryByRole('menuitem', { name: 'Не отпускать' })).toBeNull()
        expect(screen.queryByRole('menuitem', { name: 'Отпустить сейчас' })).toBeNull()
      }
      unmount()
    }
  })
})
