// Test helpers (no cases): the core's item and title page with the addon
// registered (its itemPanels, itemActions and episodeActions draw into it),
// and a fake server for the core's and the addon's routes.
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, vi } from 'vitest'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router'
import { ItemDetail } from '@antresol/test-core/pages/ItemDetail'
import { registerAddon } from '@antresol/test-registry'
import { session } from '@antresol/test-core/state/session'

export const json = (b: unknown, status = 200) =>
  new Response(b === undefined ? null : JSON.stringify(b), { status, headers: { 'Content-Type': 'application/json' } })

export const adult = { id: 2, name: 'Мама', avatar: 'grad-3', hasPassword: false, isAdmin: false, isKid: false, maxRating: null }
export const admin = { ...adult, id: 1, name: 'Папа', isAdmin: true }
export const kid = { ...adult, id: 3, name: 'Коля', isKid: true }

export const X = '/api/addons/torrents/x/'

/**
 * Another addon's watch way (id `online:way`, «Онлайн»: what the online
 * addon contributes), offered while `otherWay.on`. It is what the addon's
 * «Смотреть сейчас» sits beside in the core's «Смотреть ▾»; register it
 * once (registerOtherWay) and switch it per case.
 */
export const otherWay = { on: false }
export const registerOtherWay = () =>
  registerAddon('online', {
    strings: { ru: { way: 'Онлайн' }, en: { way: 'Online' } },
    itemActions: [{ label: 'way', icon: 'play', watchWay: true, visible: () => otherWay.on, run: () => undefined }],
  })

export type Call = { url: string; method: string; body: unknown }
export type Answer = (url: string, method: string, body: unknown) => Response | undefined

/**
 * The fake server: `answer` first, then the user, the title, an empty
 * guide, no follow (404), no pin, no download; everything else `{}`.
 */
export function serve(user: object, answer: Answer = () => undefined, extra: { title?: object; item?: object } = {}) {
  const calls: Call[] = []
  const f = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input)
    const method = init?.method ?? 'GET'
    const body = typeof init?.body === 'string' ? JSON.parse(init.body) : init?.body
    calls.push({ url, method, body })
    const own = answer(url, method, body)
    if (own) return own
    if (url.endsWith('/api/login')) return json(user)
    if (extra.title && /\/api\/title\/(movie|series)\/\d+/.test(url) && !url.includes('/episodes') && !url.includes('/choice')) return json(extra.title)
    if (extra.item && /\/api\/items\/\d+$/.test(url)) return json(extra.item)
    if (url.endsWith('/episodes')) return json({ error: 'nope' }, 404)
    if (url.includes(`${X}follow/by-tmdb`)) return json({ error: 'Не найдено' }, 404)
    if (url.includes(`${X}pinned/`) && method === 'GET') return json({ pin: null })
    if (url.includes(`${X}acquire/progress`)) return new Response(null, { status: 204 })
    if (url.includes(`${X}releases`)) return json({ releases: [], rejected: [], failed: [] })
    return json({})
  })
  vi.stubGlobal('fetch', f)
  return calls
}

/** The POST bodies sent to `path` (an addon path without its x/ prefix, or a core one). */
export const posts = (calls: Call[], path: string) =>
  calls.filter((c) => c.method === 'POST' && c.url.split('?')[0]!.endsWith(path)).map((c) => c.body)

const Where = () => {
  const l = useLocation()
  return (
    <output data-testid="where" data-state={JSON.stringify(l.state ?? null)}>
      {l.pathname}
      {l.search}
    </output>
  )
}

/**
 * An `inMenu` action of the page: a row of «Ещё» on a core that knows the
 * flag, a round button on an older one (minCore may still be such a core).
 * Opens the menu when it is there; null when the page does not offer it.
 */
export async function queryMenuAction(name: string) {
  const round = screen.queryByRole('button', { name })
  if (round) return round
  const more = screen.queryByRole('button', { name: 'Ещё' })
  if (!more) return null
  await userEvent.click(more)
  return screen.queryByRole('menuitem', { name })
}

/** queryMenuAction once the page has drawn the action or its menu. */
export async function findMenuAction(name: string) {
  await waitFor(() => expect(screen.queryByRole('button', { name }) ?? screen.queryByRole('button', { name: 'Ещё' })).not.toBeNull())
  const found = await queryMenuAction(name)
  expect(found, name).not.toBeNull()
  return found!
}

export function renderAt(path: string) {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route path="/item/:id" element={<ItemDetail />} />
        <Route path="/title/:kind/:tmdbId" element={<ItemDetail />} />
        <Route path="*" element={null} />
      </Routes>
      <Where />
    </MemoryRouter>,
  )
}

export async function signIn(user: { id: number }) {
  session.reset()
  await session.login(user.id)
}

/** The addon's bundle, once (its module registers when it first loads). */
export const registerTheAddon = () => import('@antresol/test-addon/index')
