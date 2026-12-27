// «Включить онлайн» of a slow start (the app's `offer.instead`): a button on
// the waiting screen, first the sheet that starts the offer, then the player's
// waiting note. It becomes the main one when there is still no picture; nothing
// switches by itself.
import { ui } from '@antresol/addon-sdk'
import { useEffect, useState } from 'react'

const { Button } = ui

/** How long without a picture before the button becomes the main one. */
export const MAIN_AFTER_MS = 25_000

export interface Instead {
  label: string
  start: () => void
}

interface Waiting {
  instead: Instead
  since: number
  /** The note's removal, set while nothing shows the button. */
  gone?: number
}

/** The waits of the inputs opened from an offer, by input. */
const waits = new Map<string, Waiting>()

/** The player of `input` goes on waiting since `since`. */
export function keepInstead(input: string, instead: Instead, since: number) {
  waits.set(input, { instead, since })
}

/** The button, the main one from MAIN_AFTER_MS after `since`. */
export function InsteadButton({ instead, since, onPress }: { instead: Instead; since: number; onPress?: () => void }) {
  const left = () => Math.max(0, since + MAIN_AFTER_MS - Date.now())
  const [main, setMain] = useState(() => left() === 0)
  useEffect(() => {
    if (main) return
    const timer = window.setTimeout(() => setMain(true), left())
    return () => window.clearTimeout(timer)
  }, [main, since])
  return (
    <Button
      size="small"
      variant={main ? 'primary' : 'secondary'}
      onClick={() => {
        onPress?.()
        instead.start()
      }}
    >
      {instead.label}
    </Button>
  )
}

/**
 * The button of the player's waiting note of `input` (nothing: it was not
 * opened from an offer with one). The note goes when the picture is there, and
 * the button with it: a later rebuffer offers nothing.
 */
export function WaitingInstead({ input }: { input: string }) {
  const [wait, setWait] = useState(() => waits.get(input))
  useEffect(() => {
    const w = waits.get(input)
    if (!w) return
    window.clearTimeout(w.gone)
    // a moment later, so that a note drawn again at once keeps it
    return () => void (w.gone = window.setTimeout(() => waits.delete(input)))
  }, [input])
  if (!wait) return null
  return (
    <InsteadButton
      instead={wait.instead}
      since={wait.since}
      onPress={() => {
        waits.delete(input)
        setWait(undefined)
      }}
    />
  )
}
