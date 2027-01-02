// The pinned release's sheet: what is pinned, why a refresh kept it,
// «Обновить сейчас», «Открепить» and «Добавить свою раздачу»; and the page's
// offer of a newer version («Заменить» / «Не сейчас»).
import { afterEach, describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { Pin } from '@antresol/test-addon/types'
import { PinnedSheet, PinOffer } from '../PinnedRelease'

const json = (b: unknown, status = 200) => new Response(b === undefined ? null : JSON.stringify(b), { status, headers: { 'Content-Type': 'application/json' } })
const pinOf = (over: Partial<Pin> = {}): Pin => ({
  sourceId: '5', link: 'https://t/far', details: '', releaseTitle: 'Far.Shore.S01.1080p', infoHash: 'a'.repeat(40), quality: '1080p',
  episodes: 8, pinnedAt: '2026-11-01T10:00:00Z', lastChecked: new Date().toISOString(), lastError: '', suggestion: null, ...over,
})

type Call = { url: string; method: string; body: unknown; headers: Headers }
function stub(answer: (url: string, method: string) => Response | undefined) {
  const calls: Call[] = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input)
      const method = init?.method ?? 'GET'
      calls.push({ url, method, body: typeof init?.body === 'string' ? JSON.parse(init.body) : init?.body, headers: new Headers(init?.headers) })
      return answer(url, method) ?? json({})
    }),
  )
  return calls
}

const PINNED = '/api/addons/torrents/x/pinned'
/** GET answers `pin`; the rest is `answer`. */
const serving = (pin: Pin | null, answer: (url: string, method: string) => Response | undefined = () => undefined) =>
  stub((url, method) => (method === 'GET' ? json({ pin }) : answer(url, method)))
const writes = (calls: Call[]) => calls.filter((c) => c.method !== 'GET')

async function openSheet(kind: 'series' | 'movie' = 'series', tmdbId = 77, title?: { name: string }) {
  render(<PinnedSheet kind={kind} tmdbId={tmdbId} title={title} onClose={() => {}} />)
  const sheet = await screen.findByRole('dialog', { name: 'Закреплённая раздача' })
  await within(sheet).findByRole('button', { name: 'Добавить свою раздачу' })
  return sheet
}

describe('the pinned release', () => {
  afterEach(() => vi.unstubAllGlobals())

  it('shows the release, its quality, episodes and the refresh’s problem', async () => {
    serving(pinOf({ lastError: 'В обновлённой раздаче нет части серий — оставлена прежняя' }))
    const sheet = await openSheet()
    expect(within(sheet).getByText('Far.Shore.S01.1080p')).toBeInTheDocument()
    expect(within(sheet).getByText('1080p')).toBeInTheDocument()
    expect(within(sheet).getByText('8 серий')).toBeInTheDocument()
    expect(within(sheet).getByText(/^Проверено /)).toBeInTheDocument()
    expect(within(sheet).getByRole('alert')).toHaveTextContent('нет части серий')
  })

  it('a server that cannot answer: the failure, no buttons', async () => {
    stub(() => json({ error: 'Расширение запускается' }, 503))
    render(<PinnedSheet kind="series" tmdbId={77} onClose={() => {}} />)
    expect(await screen.findByRole('alert')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Добавить свою раздачу' })).not.toBeInTheDocument()
  })

  it('the offer on the page: «Заменить» accepts it and the offer goes', async () => {
    const accepted = pinOf({ releaseTitle: 'Far.Shore.S01.2160p', quality: '2160p' })
    const calls = serving(pinOf({ suggestion: { releaseTitle: 'Far.Shore.S01.2160p', episodes: 10, found: '2026-11-13T09:00:00Z' } }), (url) =>
      url === `${PINNED}/series/77/accept-suggestion` ? json({ pin: accepted }) : undefined,
    )
    render(<PinOffer kind="series" tmdbId={77} />)
    const banner = (await screen.findByText('Нашлась новая версия раздачи — заменить?')).closest('[role="status"]') as HTMLElement
    expect(within(banner).getByText('Far.Shore.S01.2160p')).toBeInTheDocument()
    await userEvent.click(within(banner).getByRole('button', { name: 'Заменить' }))
    await waitFor(() => expect(screen.queryByText('Нашлась новая версия раздачи — заменить?')).not.toBeInTheDocument())
    expect(writes(calls).map((c) => `${c.method} ${c.url}`)).toEqual([`POST ${PINNED}/series/77/accept-suggestion`])
  })

  it('a refused «Заменить» says why, beside the offer', async () => {
    serving(pinOf({ suggestion: { releaseTitle: 'New', episodes: 10, found: '2026-11-13T09:00:00Z' } }), () => json({ error: 'Раздача пропала' }, 409))
    render(<PinOffer kind="series" tmdbId={77} />)
    await userEvent.click(await screen.findByRole('button', { name: 'Заменить' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Раздача пропала')
    expect(screen.getByRole('button', { name: 'Заменить' })).toBeEnabled()
  })

  it('«Обновить сейчас» and «Открепить»', async () => {
    const calls = serving(pinOf(), (url, method) => {
      if (url.endsWith('/refresh')) return json({ pin: pinOf(), changed: false })
      if (method === 'DELETE') return new Response(null, { status: 204 })
      return undefined
    })
    const sheet = await openSheet()
    await userEvent.click(within(sheet).getByRole('button', { name: 'Обновить сейчас' }))
    expect(await within(sheet).findByText('Изменений нет')).toBeInTheDocument()
    await userEvent.click(within(sheet).getByRole('button', { name: 'Открепить' }))
    expect(await within(sheet).findByText('Раздача не закреплена')).toBeInTheDocument()
    expect(writes(calls).map((c) => `${c.method} ${c.url}`)).toEqual([`POST ${PINNED}/series/77/refresh`, `DELETE ${PINNED}/series/77`])
  })

  it('an own torrent is never refreshed: no «Обновить сейчас»', async () => {
    serving(pinOf({ sourceId: '', link: 'magnet:?xt=urn:btih:aa', episodes: 0 }))
    const sheet = await openSheet('movie', 42)
    expect(within(sheet).queryByRole('button', { name: 'Обновить сейчас' })).not.toBeInTheDocument()
    expect(within(sheet).getByText('Своя раздача')).toBeInTheDocument()
  })

  it('«Добавить свою раздачу»: a magnet as JSON, a .torrent file as base64 in JSON', async () => {
    const own = pinOf({ sourceId: '', releaseTitle: 'Mine' })
    const calls = serving(null, (url) => (url.endsWith('/own') ? json({ pin: own }) : undefined))
    await openSheet('series', 77, { name: 'Дальний берег' })
    expect(screen.getByText('Раздача не закреплена')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Добавить свою раздачу' }))
    let sheet = await screen.findByRole('dialog', { name: 'Своя раздача' })
    expect(within(sheet).getByRole('button', { name: 'Закрепить' })).toBeDisabled()
    await userEvent.type(within(sheet).getByLabelText('Magnet или ссылка на раздачу'), 'magnet:?xt=urn:btih:bb')
    await userEvent.click(within(sheet).getByRole('button', { name: 'Закрепить' }))
    // back in the pin's sheet, which shows the new pin
    expect(await screen.findByText('Mine')).toBeInTheDocument()
    expect(screen.getAllByRole('dialog')).toHaveLength(1)
    expect(writes(calls)[0]).toMatchObject({ method: 'POST', url: '/api/addons/torrents/x/pinned/series/77/own', body: { input: 'magnet:?xt=urn:btih:bb', name: 'Дальний берег' } })

    await userEvent.click(screen.getByRole('button', { name: 'Добавить свою раздачу' }))
    sheet = await screen.findByRole('dialog', { name: 'Своя раздача' })
    const file = new File(['d8:announce'], 'show.torrent', { type: 'application/x-bittorrent' })
    await userEvent.upload(within(sheet).getByTestId('own-torrent-file'), file)
    expect(within(sheet).getByText('Файл: show.torrent')).toBeInTheDocument()
    await userEvent.click(within(sheet).getByRole('button', { name: 'Закрепить' }))
    await waitFor(() => expect(writes(calls)).toHaveLength(2))
    // the proxy takes JSON only: the file's bytes as base64, with the title's name
    expect(writes(calls)[1]).toMatchObject({ method: 'POST', url: '/api/addons/torrents/x/pinned/series/77/own', body: { file: btoa('d8:announce'), name: 'Дальний берег' } })
  })

  it('a .torrent file over 8 MiB is refused before anything is sent', async () => {
    const calls = serving(null)
    await openSheet()
    await userEvent.click(screen.getByRole('button', { name: 'Добавить свою раздачу' }))
    const sheet = await screen.findByRole('dialog', { name: 'Своя раздача' })
    const big = new File([new Uint8Array((8 << 20) + 1)], 'big.torrent', { type: 'application/x-bittorrent' })
    await userEvent.upload(within(sheet).getByTestId('own-torrent-file'), big)
    expect(within(sheet).getByRole('alert')).toHaveTextContent('Торрент-файл слишком большой')
    expect(within(sheet).getByRole('button', { name: 'Закрепить' })).toBeDisabled()
    expect(writes(calls)).toEqual([])
  })

  it('pinOwn refuses a file over 8 MiB itself, without reading or sending it', async () => {
    const calls = stub(() => undefined)
    const { pinOwn } = await import('@antresol/test-addon/api')
    const big = new File([new Uint8Array((8 << 20) + 1)], 'big.torrent')
    const read = vi.spyOn(big, 'arrayBuffer')
    await expect(pinOwn('movie', 42, { file: big })).rejects.toThrow('Торрент-файл слишком большой')
    expect(read).not.toHaveBeenCalled()
    expect(calls).toEqual([])
    // exactly 8 MiB goes
    const edge = new File([new Uint8Array(8 << 20)], 'edge.torrent')
    stub(() => json({ pin: pinOf() }))
    await expect(pinOwn('movie', 42, { file: edge })).resolves.toMatchObject({ releaseTitle: 'Far.Shore.S01.1080p' })
  })
})
