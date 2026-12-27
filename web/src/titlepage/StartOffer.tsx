// An offer of the hook ways.offers started from the app's title page (the
// watch way's `offerWay`): x/app/run takes the offer's ref as it is, so no
// release is chosen here and none is remembered as the viewer's choice. A
// ready file answers at once; a fetch takes a while, so its sheet says so and
// can be cancelled, and offers the stream the app names instead. A start that
// fails is told to the app, which decides what comes next.
import { ui, type ItemDetail, type PlayRequest } from '@antresol/addon-sdk'
import { useEffect, useRef, useState } from 'react'
import { useNavigate } from 'react-router'
import { runOffer } from '../api'
import { useT } from '../i18n'
import { inputPath } from '../shared/useAcquire'
import { InsteadButton, keepInstead, type Instead } from '../watch/instead'

const { Sheet } = ui

/** What the app hands a watch way to start (ItemAction.offerWay, core 0.8.107; an older app hands nothing). */
export interface WayOffer {
  way: string
  ref: string
  voice?: string
  season?: number
  episode?: number
  caps: PlayRequest['caps']
  /** A stream to play in place of this slow start (a newer app names one). */
  instead?: Instead
  fail: (error?: unknown) => void
}

/** How long a start stays unannounced: a ready file opens without a sheet flashing by. */
export const SHOW_AFTER_MS = 500

/** Drawn by the app until the offer has started or was cancelled (`onDone`), or could not (`offer.fail`). */
export function StartOffer({ item, offer, onDone }: { item: ItemDetail; offer: WayOffer; onDone: () => void }) {
  const t = useT()
  const navigate = useNavigate()
  const [slow, setSlow] = useState(false)
  const running = useRef<AbortController | null>(null)
  const since = useRef(Date.now())
  useEffect(() => {
    const ac = new AbortController()
    running.current = ac
    const timer = window.setTimeout(() => setSlow(true), SHOW_AFTER_MS)
    const call = {
      way: offer.way,
      kind: item.kind === 'series' ? 'series' : 'movie',
      tmdbId: item.tmdbId ?? 0,
      season: offer.season,
      episode: offer.episode,
      ref: offer.ref,
    }
    runOffer(call, ac.signal).then(
      ({ input }) => {
        if (ac.signal.aborted) return
        // {pick: true}: the call needs a choice, so this offer does not start by itself
        if (!input) return offer.fail(new Error('the offer did not start'))
        if (offer.instead) keepInstead(input, offer.instead, since.current)
        navigate(inputPath(input), { state: { title: item.title, poster: item.poster || undefined } })
        onDone()
      },
      (e: unknown) => {
        if (!ac.signal.aborted) offer.fail(e)
      },
    )
    return () => {
      ac.abort()
      window.clearTimeout(timer)
    }
    // one offer, started once: the app draws a new element for another
  }, [])

  if (!slow) return null
  const cancel = () => {
    running.current?.abort()
    onDone()
  }
  return (
    <Sheet title={t('watch.now')} message={t('item.preparing')} role="dialog" busy onCancel={cancel} actions={[{ label: t('common.cancel'), kind: 'cancel', run: cancel }]}>
      {/* not an action of the sheet: a busy one takes none but «Отмена» */}
      {offer.instead && <InsteadButton instead={offer.instead} since={since.current} onPress={cancel} />}
    </Sheet>
  )
}
