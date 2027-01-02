// The household's pinned release of a title: the release new episodes come
// from. PinnedSheet (the «Закреплённая раздача…» item action): its name,
// quality, when it was last checked and why a refresh kept it; «Обновить
// сейчас», «Открепить», «Добавить свою раздачу» (OwnReleaseSheet). PinOffer
// (the title panels, itemPanels): the one thing of it the page itself shows,
// a newer version found elsewhere («Заменить» / «Не сейчас»).
import { ApiError, ui } from '@antresol/addon-sdk'
import { useCallback, useEffect, useState } from 'react'
import { acceptPinSuggestion, getPin, refreshPin, unpin } from '../api'
import { ago } from '../format'
import { useT } from '../i18n'
import type { Pin, PinTitle } from '../types'
import { OwnReleaseSheet } from './OwnReleaseSheet'
import styles from './PinnedRelease.module.css'

const { Badge, Button, Notice, Sheet, Spinner } = ui

type Kind = 'series' | 'movie'

// A title's pin, shared by what the page shows of it: the offer, the pin's
// sheet and the release sheets (a pin made in one is the others').
const changed = new Set<(key: string, p: Pin | null) => void>()
const keyOf = (kind: Kind, tmdbId: number) => `${kind}:${tmdbId}`

/**
 * The title's pin, loaded once: `available` is false while loading and
 * when the server has no pins (an error): nothing is shown then. `set`
 * takes the server's answer of a change, here and in every other user of
 * the same title's pin.
 */
export function usePinned(kind: Kind, tmdbId: number, enabled = true) {
  const [pin, setPin] = useState<Pin | null>(null)
  const [available, setAvailable] = useState(false)
  // the answer came (a pin, none, or an error)
  const [settled, setSettled] = useState(false)
  useEffect(() => {
    setPin(null)
    setAvailable(false)
    setSettled(false)
    if (!enabled || tmdbId <= 0) return
    const ac = new AbortController()
    getPin(kind, tmdbId, ac.signal).then(
      (p) => {
        setPin(p)
        setAvailable(true)
        setSettled(true)
      },
      () => !ac.signal.aborted && setSettled(true),
    )
    const mine = keyOf(kind, tmdbId)
    const on = (key: string, p: Pin | null) => key === mine && setPin(p)
    changed.add(on)
    return () => {
      ac.abort()
      changed.delete(on)
    }
  }, [kind, tmdbId, enabled])
  const set = useCallback((p: Pin | null) => {
    for (const on of changed) on(keyOf(kind, tmdbId), p)
  }, [kind, tmdbId])
  return { pin, available, settled, set }
}

const errText = (e: unknown, fallback: string) => (e instanceof ApiError ? e.message : fallback)

/**
 * A newer version of the pinned release, offered on the page (nothing at all
 * without one).
 */
export function PinOffer({ kind, tmdbId }: { kind: Kind; tmdbId: number }) {
  const t = useT()
  const { pin, set } = usePinned(kind, tmdbId)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  // «Не сейчас»: this offer is not shown again on this page
  const [dismissed, setDismissed] = useState('')

  const offer = pin?.suggestion
  if (!offer || dismissed === `${offer.releaseTitle}|${offer.found}`) return null
  const accept = () => {
    setBusy(true)
    setError('')
    acceptPinSuggestion(kind, tmdbId)
      .then(set, (e: unknown) => setError(errText(e, t('app.failedTryAgain'))))
      .finally(() => setBusy(false))
  }
  return (
    <div className={styles.offer}>
      <Notice
        tone="accent"
        title={t('pin.suggestion')}
        actions={
          <>
            <Button size="small" variant="secondary" loading={busy} disabled={busy} onClick={accept}>
              {t('pin.replace')}
            </Button>
            <Button size="small" variant="secondary" disabled={busy} onClick={() => setDismissed(`${offer.releaseTitle}|${offer.found}`)}>
              {t('pin.notNow')}
            </Button>
          </>
        }
      >
        {offer.releaseTitle}
      </Notice>
      {error && (
        <p className={styles.error} role="alert">
          {error}
        </p>
      )}
    </div>
  )
}

export interface PinnedSheetProps {
  kind: Kind
  tmdbId: number
  /** A title off the library: its name and poster go with a new pin. */
  title?: PinTitle
  onClose: () => void
}

export function PinnedSheet({ kind, tmdbId, title, onClose }: PinnedSheetProps) {
  const t = useT()
  const { pin, available, settled, set } = usePinned(kind, tmdbId)
  const [busy, setBusy] = useState<'refresh' | 'unpin' | null>(null)
  const [error, setError] = useState('')
  const [said, setSaid] = useState('')
  const [owning, setOwning] = useState(false)

  const act = (what: NonNullable<typeof busy>, run: () => Promise<void>) => {
    setBusy(what)
    setError('')
    setSaid('')
    run()
      .catch((e: unknown) => setError(errText(e, t('app.failedTryAgain'))))
      .finally(() => setBusy(null))
  }
  const refresh = () =>
    act('refresh', async () => {
      const r = await refreshPin(kind, tmdbId)
      set(r.pin)
      if (!r.pin.lastError) setSaid(r.changed ? t('pin.refreshed') : t('pin.unchanged'))
    })
  const drop = () =>
    act('unpin', async () => {
      await unpin(kind, tmdbId)
      set(null)
    })

  // one sheet at a time: «Своя раздача» takes this one's place, then gives it back
  if (owning) {
    return (
      <OwnReleaseSheet
        kind={kind}
        tmdbId={tmdbId}
        title={title}
        onClose={() => setOwning(false)}
        onPinned={(p) => {
          setOwning(false)
          setError('')
          setSaid('')
          set(p)
        }}
      />
    )
  }
  return (
    <Sheet title={t('pin.title')} role="dialog" size="wide" onCancel={onClose}>
      <div className={styles.pinned}>
        {!settled ? (
          <Spinner track className={styles.spinner} />
        ) : !available ? (
          <p className={styles.error} role="alert">
            {t('app.failedTryAgain')}
          </p>
        ) : (
          <>
            {pin ? (
              <>
                <p className={styles.name} title={pin.releaseTitle}>
                  {pin.releaseTitle}
                </p>
                <p className={styles.meta}>
                  {pin.quality && <Badge>{pin.quality}</Badge>}
                  {kind === 'series' && pin.episodes > 0 && <Badge>{t('pin.episodes', { count: pin.episodes })}</Badge>}
                  {!pin.sourceId && <Badge>{t('pin.own')}</Badge>}
                  <span>{pin.lastChecked ? t('pin.checked', { ago: ago(pin.lastChecked) }) : t('pin.notChecked')}</span>
                </p>
                {pin.lastError && <Notice>{pin.lastError}</Notice>}
              </>
            ) : (
              <p className={styles.none}>{t('pin.none')}</p>
            )}
            <div className={styles.actions}>
              {pin?.sourceId && (
                <Button size="small" variant="secondary" loading={busy === 'refresh'} disabled={busy !== null} onClick={refresh}>
                  {t('pin.refresh')}
                </Button>
              )}
              <Button size="small" variant="secondary" disabled={busy !== null} onClick={() => setOwning(true)}>
                {t('pin.addOwn')}
              </Button>
              {pin && (
                <Button size="small" variant="destructive" loading={busy === 'unpin'} disabled={busy !== null} onClick={drop}>
                  {t('pin.unpin')}
                </Button>
              )}
            </div>
            {said && (
              <p className={styles.said} role="status">
                {said}
              </p>
            )}
            {error && (
              <p className={styles.error} role="alert">
                {error}
              </p>
            )}
          </>
        )}
      </div>
    </Sheet>
  )
}
