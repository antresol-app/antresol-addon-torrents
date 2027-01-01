// «Скачать» of a movie or series that is not (all) on the server: the sheet
// an item action returns and a library series' «Скачать недостающее…» opens. It asks the
// quality first (the qualities the search finds as it goes; 4K only when a
// source has it), with the season for a series («Все сезоны» when TMDB knows
// the list); «Скачать» downloads the server's pick in that quality,
// «Выбрать раздачу…» opens the release table (its first row the server's
// pick, «Закрепить» per row). `replace` (from «Загрузки»: ?replace=1) opens
// the release table at once and the picked download replaces the running one.
// A series (not `replace`) asks x/series/{id}/rest first: the season list
// with what is held, running and missing, «Всё недостающее» or «Выбрать
// сезоны», the library's quality preselected; the button queues it all with
// one POST. When the server cannot tell (TMDB or the library down) or the
// series has no aired season, the old sheet (a season Select) instead; for a
// library series (`onDisk`) it offers only the seasons not on the server.
import { ApiError, core, Icon, ui, useUser, type ItemDetail } from '@antresol/addon-sdk'
import { useEffect, useRef, useState } from 'react'
import { cancelTitleDownload, getAnimeSeasons, pinRelease, queueSeriesRest, streamReleases } from '../api'
import { useT } from '../i18n'
import { usePinned } from '../pinned/PinnedRelease'
import { releaseLink, ReleaseTable } from '../shared/ReleaseTable'
import { useAcquire, type AcquireTarget, type ReleaseChoice } from '../shared/useAcquire'
import type { AnimeSeason, FollowResolution, Release, ReleaseSearch } from '../types'
import { heldAny, restDownloading, selectable, statusText, targetText, useSeriesRest, workOf, workOfSteps, workText } from './rest'
import styles from './TitlePanels.module.css'

const { Checkbox, GroupedSection, ListRow, SegmentedControl, Select, Sheet } = ui

/** When TMDB has no season list: let people pick what they know. */
export const FALLBACK_SEASONS = /* @__PURE__ */ Array.from({ length: 30 }, (_, i) => ({ number: i + 1, episodes: 50 }))
/** «Все сезоны» in the season picker. */
export const ALL = 0

/** The download qualities a search may find. */
const ASK_QUALITIES: FollowResolution[] = ['720p', '1080p', '2160p']
/** Offered always (the server falls back to the best other with a note); 4K only when a search found it. */
const BASE_QUALITIES: FollowResolution[] = ['720p', '1080p']
/** Preselected: never 4K (no surprise remux). */
const DEFAULT_QUALITY: FollowResolution = '1080p'

/** The qualities «Скачать» offers once the search found `found`. */
export function offeredQualities(found: FollowResolution[]): FollowResolution[] {
  return found.includes('2160p') ? [...BASE_QUALITIES, '2160p'] : BASE_QUALITIES
}

/** The qualities of a search's releases, of those «Скачать» offers ([] when none says). */
export function searchQualities(s: Pick<ReleaseSearch, 'releases'>): FollowResolution[] {
  const have = new Set(s.releases.map((r) => `${r.resolution ?? 0}p`))
  return ASK_QUALITIES.filter((q) => have.has(q))
}

export type Seasons = { number: number; episodes: number }[]

/**
 * The sheet's body scrolls (a phone's height holds the season list, the quality and the buttons,
 * not also a line under them): an answer that appears at its end is brought into view, or the
 * press would seem to do nothing.
 */
const reveal = (el: HTMLElement | null) => el?.scrollIntoView?.({ block: 'nearest' })

/** Seasons of TMDB `known` that are not on the server (no episodes on disk). */
export function missingSeasons(known: Seasons, onDisk: ItemDetail['seasons']): Seasons {
  const have = new Set(onDisk.filter((s) => s.episodes.length > 0).map((s) => s.number))
  return known.filter((s) => s.number > 0 && !have.has(s.number))
}

// A download this sheet started, for the page's ring of the same title
// (the panel's; the sheet is an item action's, drawn elsewhere).
const started = new Set<(key: string) => void>()
/** Calls `then` when a sheet starts a download of the title; returns the unsubscribe. */
export function onDownloadStarted(kind: string, tmdbId: number, then: () => void): () => void {
  const on = (key: string) => key === `${kind}:${tmdbId}` && then()
  started.add(on)
  return () => started.delete(on)
}

export interface DownloadSheetProps {
  kind: 'series' | 'movie'
  tmdbId: number
  title: string
  poster?: string
  backdrop?: string
  year?: number
  /** The seasons to offer (a library series: the ones not on the server); absent: TMDB's (asked here). */
  seasons?: Seasons
  /** «Все сезоны» when the season list is real; absent: when TMDB's list is known. */
  allowAll?: boolean
  /** The season to start with (`ALL` for «Все сезоны»). */
  season?: number
  /** «Выбрать другую раздачу…»: straight to the release table, replacing the running download. */
  replace?: boolean
  onClose: () => void
  /** A download started (the page's ring may follow it). */
  onStarted?: () => void
  /** A library series: its seasons on the server (the old sheet offers only the others). */
  onDisk?: ItemDetail['seasons']
}

export function DownloadSheet({ kind, tmdbId, title, poster, backdrop, year, seasons: given, allowAll: allowGiven, season: first, replace = false, onClose, onStarted, onDisk }: DownloadSheetProps) {
  const t = useT()
  const user = useUser()
  const series = kind === 'series'
  const { state, run, runSeasons, reset } = useAcquire()
  // the season list: the caller's, else TMDB's (the 1–30 fallback when it has none)
  const [known, setKnown] = useState<{ seasons: Seasons; real: boolean } | null>(given ? { seasons: given, real: allowGiven ?? given.length > 0 } : series ? null : { seasons: [], real: false })
  useEffect(() => {
    if (known) return
    const ac = new AbortController()
    core.getTitle('series', tmdbId, ac.signal).then(
      (ti) => setKnown({ seasons: onDisk ? missingSeasons(ti.seasons ?? [], onDisk) : (ti.seasons ?? []), real: (ti.seasons ?? []).length > 0 }),
      // TMDB unavailable: let people pick a number (a library series: the seasons on disk excluded)
      () => !ac.signal.aborted && setKnown(onDisk ? { seasons: missingSeasons(FALLBACK_SEASONS, onDisk), real: false } : { seasons: [], real: false }),
    )
    return () => ac.abort()
  }, [known, tmdbId, onDisk])
  // a library series whose every season TMDB lists is on the server (the old sheet has nothing to offer)
  const allOnServer = Boolean(onDisk && known?.real && known.seasons.length === 0)
  const seasons = known && known.seasons.length > 0 ? known.seasons : FALLBACK_SEASONS
  const allowAll = Boolean(known?.real)
  const [season, setSeason] = useState<number | null>(first ?? null)
  // a series' rest: its season list; null while loading and in the old sheet
  const restOn = series && !replace
  const { state: restState, refresh: refreshRest } = useSeriesRest(tmdbId, restOn)
  const rest = restState.status === 'ready' ? restState.rest : null
  const restLoading = restOn && restState.status === 'loading'
  // a season of the rest's list counts too: `seasons` of a library series
  // leaves out those with episodes on disk, a partly held one among them
  const offeredSeason = (n: number) => seasons.some((s) => s.number === n) || Boolean(rest?.seasons.some((s) => s.season === n))
  const current = season === ALL && allowAll && series ? ALL : season && offeredSeason(season) ? season : (seasons[0]?.number ?? 1)
  const all = series && current === ALL

  const [step, setStep] = useState<'ask' | 'releases' | 'done'>(replace ? 'releases' : 'ask')
  const [found, setFound] = useState<FollowResolution[]>([])
  const [quality, setQuality] = useState<FollowResolution>(DEFAULT_QUALITY)
  // the quality asked before the release table opened ('' when it was not)
  const [sheetQuality, setSheetQuality] = useState('')
  const [picked, setPicked] = useState<{ link: string; mode: 'stream' | 'download' } | null>(null)
  const [cancelError, setCancelError] = useState('')
  const [pinning, setPinning] = useState('')
  const [pinError, setPinError] = useState('')
  const pinned = usePinned(kind, tmdbId)
  // an anime whose releases count their own seasons: those seasons ([] for any other title)
  const [animeSeasons, setAnimeSeasons] = useState<AnimeSeason[]>([])
  // the release table's anime season: 0 «Все сезоны», n its season n
  const [anime, setAnime] = useState(0)
  useEffect(() => {
    if (!series) return
    const ac = new AbortController()
    getAnimeSeasons(tmdbId, ac.signal).then(
      (ss) => !ac.signal.aborted && setAnimeSeasons(ss),
      () => undefined, // no seasons of its own: the table as for any series
    )
    return () => ac.abort()
  }, [series, tmdbId])
  const animeOn = series && animeSeasons.length > 0

  // the rest's quality (the library's) is preselected once, unless one was picked by hand
  const qualityPicked = useRef(false)
  useEffect(() => {
    if (rest && !qualityPicked.current) setQuality(rest.quality)
  }, [rest])

  // the search behind the quality step: each answer may add a quality (4K once a source has it)
  const searchKey = series && !all && !rest ? current : -1
  const search = useRef<AbortController | null>(null)
  useEffect(() => {
    if (step !== 'ask' || (series && !known) || restLoading) return
    setFound([])
    const ac = new AbortController()
    search.current = ac
    const seen = (s: Pick<ReleaseSearch, 'releases'>) => {
      if (ac.signal.aborted) return
      const qs = searchQualities(s)
      setFound((had) => (qs.every((q) => had.includes(q)) ? had : ASK_QUALITIES.filter((q) => had.includes(q) || qs.includes(q))))
    }
    streamReleases({ kind, tmdbId, season: searchKey > 0 ? searchKey : undefined }, seen, ac.signal).then(seen, () => undefined)
    return () => ac.abort()
  }, [step, kind, tmdbId, searchKey, series, known, restLoading])

  const target: AcquireTarget = { tmdbId, kind, title, poster, backdrop }
  const seasonTarget = series && !all ? { ...target, season: current } : target
  const busy = state.status === 'busy' ? state.mode : null
  const progressQuery = { kind, tmdbId, season: series && !all ? current : undefined }
  const announce = () => {
    for (const on of started) on(`${kind}:${tmdbId}`)
    onStarted?.()
  }
  const begun = (ok: boolean) => {
    if (!ok) return
    announce()
    setStep('done')
  }
  // a library in 4K keeps 4K on offer before any search found it
  const offered = offeredQualities(rest?.quality === '2160p' ? [...found, '2160p'] : found)
  const chosen = offered.includes(quality) ? quality : DEFAULT_QUALITY
  const downloadQuality = () => {
    search.current?.abort()
    if (all) return void runSeasons(target, seasons.map((s) => s.number), chosen).then(begun)
    void run(seasonTarget, 'download', { releaseLink: '', quality: chosen }).then(begun)
  }
  const openReleases = () => {
    search.current?.abort()
    reset()
    setSheetQuality(chosen)
    setStep('releases')
  }

  // the rest: «Всё недостающее» (every season with something missing) or the seasons left checked
  const [mode, setMode] = useState<'all' | 'pick'>('all')
  const [unchecked, setUnchecked] = useState<ReadonlySet<number>>(new Set())
  const choosable = rest ? rest.seasons.filter(selectable) : []
  const targets = mode === 'all' ? choosable : choosable.filter((s) => !unchecked.has(s.season))
  const targeted = new Set(targets.map((s) => s.season))
  // a release is picked for one season: «Выбрать сезоны» with exactly one checked
  const onePick = mode === 'pick' && targets.length === 1 ? targets[0]!.season : null
  const goLabel =
    choosable.length === 0
      ? t(rest && restDownloading(rest) ? 'rest.restDownloading' : 'rest.allHave')
      : targets.length === 0
        ? t('rest.choose')
        : t(rest && heldAny(rest) ? 'rest.go.more' : 'rest.go.new', { what: workText(t, workOf(targets)) })
  // one POST at a time: a second press while it is out sends nothing
  const posting = useRef(false)
  const [restBusy, setRestBusy] = useState(false)
  const [restNote, setRestNote] = useState('')
  const [restError, setRestError] = useState('')
  const [doneMessage, setDoneMessage] = useState('')
  const queueRest = () => {
    if (posting.current || targets.length === 0) return
    posting.current = true
    setRestBusy(true)
    setRestNote('')
    setRestError('')
    search.current?.abort()
    queueSeriesRest(tmdbId, { seasons: mode === 'all' ? 'all' : targets.map((s) => s.season), quality: chosen })
      .then(
        (r) => {
          // a run of this series is still searching: nothing was added
          if (r.inFlight?.length) return setRestNote(t('rest.inFlight'))
          if (!r.queued?.length) {
            setRestNote(t('rest.nothing'))
            return refreshRest()
          }
          announce()
          const msg = t('rest.queued', { what: workText(t, workOfSteps(r.queued)) })
          // the run's limit left some for the next press: the sheet stays, the button too
          if (r.later > 0) {
            setRestNote(`${msg} ${t('rest.later')}`)
            return refreshRest()
          }
          setDoneMessage(msg)
          setStep('done')
        },
        (e: unknown) => setRestError(e instanceof ApiError ? e.message : t('app.failedTryAgain')),
      )
      .finally(() => {
        posting.current = false
        setRestBusy(false)
      })
  }
  const pickOne = () => {
    if (onePick === null) return
    setSeason(onePick)
    openReleases()
  }
  // «Лучшая раздача» keeps the quality asked before the release table (sheetQuality)
  const best: ReleaseChoice | undefined = replace || sheetQuality ? { releaseLink: '', replace: replace || undefined, quality: sheetQuality || undefined } : undefined
  const downloadBest = () => {
    if (!all) return void run(seasonTarget, 'download', best).then(begun)
    // one download per season: the old ones go first (a replace flag would make each season cancel the one before)
    setCancelError('')
    const before = replace ? cancelTitleDownload(progressQuery).then(() => undefined) : Promise.resolve()
    void before.then(
      () => runSeasons(target, seasons.map((s) => s.number), sheetQuality).then(begun),
      (e: unknown) => setCancelError(e instanceof Error ? e.message : t('app.failedTryAgain')),
    )
  }
  const pick = (r: Release) => {
    setPicked({ link: releaseLink(r), mode: 'download' })
    // an anime's release goes to the library's season it holds
    const pickTarget = animeOn && r.covers ? { ...target, season: r.covers.season } : seasonTarget
    void run(pickTarget, 'download', { releaseLink: releaseLink(r), sourceId: r.sourceId, replace })
      .then(begun)
      .finally(() => setPicked(null))
  }
  const pinRow = (r: Release) => {
    const link = releaseLink(r)
    setPinning(link)
    setPinError('')
    pinRelease(kind, tmdbId, { sourceId: r.sourceId, link, details: r.details, releaseTitle: r.title }, { name: title, poster })
      .then(pinned.set, (e: unknown) => setPinError(e instanceof ApiError ? e.message : t('app.failedTryAgain')))
      .finally(() => setPinning(''))
  }

  const seasonPicker = series && (
    <div className={styles.episodePick}>
      <Select
        showLabel
        label={t('common.kind.season')}
        value={String(current)}
        options={[
          ...seasons.map((s) => ({ value: String(s.number), label: String(s.number) })),
          ...(allowAll && seasons.length > 1 ? [{ value: String(ALL), label: t('item.allSeasons') }] : []),
        ]}
        onChange={(v) => {
          setSeason(Number(v))
          reset()
        }}
      />
    </div>
  )

  const animePicker = animeOn && (
    <div className={styles.episodePick}>
      <Select
        showLabel
        label={t('anime.season.label')}
        value={String(anime)}
        options={[
          { value: '0', label: t('anime.season.all') },
          ...animeSeasons.map((s) => ({ value: String(s.season), label: t('anime.season.option', { season: s.season, from: s.from[1], to: s.to[1] }) })),
        ]}
        onChange={(v) => {
          setAnime(Number(v))
          reset()
        }}
      />
    </div>
  )
  const releasesHeading = !series
    ? year
      ? ` (${year})`
      : ''
    : animeOn
      ? anime > 0
        ? t('item.releasesSeason', { season: anime })
        : t('item.releasesAllSeasons')
      : all
        ? t('item.releasesAllSeasons')
        : t('item.releasesSeason', { season: current })

  if (step === 'done') {
    return (
      <Sheet title={t('item.download.quality.title')} role="dialog" onCancel={onClose} actions={[{ label: t('common.done'), kind: 'primary', run: onClose }]}>
        {(doneMessage || state.status === 'done') && (
          <p className={styles.acquireDone} role="status">
            <Icon name="checkCircle" size={18} /> {doneMessage || (state.status === 'done' && state.message)}
          </p>
        )}
      </Sheet>
    )
  }
  if (step === 'ask' && restLoading) {
    return (
      <Sheet title={t('item.download.quality.title')} role="dialog" onCancel={onClose} actions={[{ label: t('common.cancel'), kind: 'cancel', run: onClose }]}>
        <p className={styles.acquireNote} role="status">
          {t('rest.loading')}
        </p>
      </Sheet>
    )
  }
  if (step === 'ask' && rest) {
    const pickHint = choosable.length > 0 && onePick === null ? t(mode === 'all' ? 'rest.pickHint.all' : 'rest.pickHint.one') : ''
    return (
      <Sheet
        title={t('item.download.quality.title')}
        message={choosable.length > 0 ? t('item.download.quality.message') : undefined}
        role="dialog"
        size="large"
        busy={restBusy}
        onCancel={onClose}
        actions={[
          { label: t('common.cancel'), kind: 'cancel', run: onClose },
          { label: t('item.download.quality.pick'), run: pickOne, disabled: onePick === null },
          { label: goLabel, kind: 'primary', run: queueRest, disabled: targets.length === 0 },
        ]}
      >
        {choosable.length > 0 && (
          <SegmentedControl
            label={t('rest.mode.label')}
            fill
            value={mode}
            onChange={(v) => {
              setMode(v)
              setRestNote('')
            }}
            segments={[
              { value: 'all', label: t('rest.mode.all') },
              { value: 'pick', label: t('rest.mode.pick') },
            ]}
          />
        )}
        {/* the pick hint is the list's own footnote: it stays by the rows it is about, above the fold of a phone's scrolling body */}
        <GroupedSection footer={pickHint || undefined}>
          {rest.seasons.map((s) => {
            const name = t('rest.season', { season: s.season })
            return (
              <ListRow
                key={s.season}
                label={name}
                hint={statusText(t, s)}
                value={targeted.has(s.season) ? targetText(t, s) : undefined}
                leading={
                  mode !== 'pick' ? undefined : selectable(s) ? (
                    <Checkbox
                      aria-label={name}
                      checked={!unchecked.has(s.season)}
                      onChange={(on) =>
                        setUnchecked((had) => {
                          const next = new Set(had)
                          if (on) next.delete(s.season)
                          else next.add(s.season)
                          return next
                        })
                      }
                    />
                  ) : (
                    // the box's room, empty: every row's text starts in one column
                    <div className={styles.checkRoom} aria-hidden inert>
                      <Checkbox aria-label={name} checked={false} disabled onChange={() => undefined} />
                    </div>
                  )
                }
              />
            )
          })}
        </GroupedSection>
        {choosable.length > 0 && (
          <GroupedSection>
            <ListRow label={t('rest.quality')} hint={rest.qualityFrom === 'library' && chosen === rest.quality ? t('rest.libraryQuality') : undefined}>
              <SegmentedControl
                label={t('item.follow.quality.label')}
                value={chosen}
                onChange={(v) => {
                  qualityPicked.current = true
                  setQuality(v)
                }}
                segments={offered.map((r) => ({ value: r, label: r === '2160p' ? '4K' : r }))}
              />
            </ListRow>
          </GroupedSection>
        )}
        {restNote && (
          <p ref={reveal} className={styles.acquireNote} role="status">
            {restNote}
          </p>
        )}
        {restError && (
          <p ref={reveal} className={styles.acquireError} role="alert">
            {restError}
          </p>
        )}
      </Sheet>
    )
  }
  if (step === 'ask' && allOnServer) {
    return (
      <Sheet title={t('item.download.quality.title')} role="dialog" onCancel={onClose} actions={[{ label: t('common.done'), kind: 'primary', run: onClose }]}>
        <p className={styles.acquireDone} role="status">
          <Icon name="checkCircle" size={18} /> {t('item.allSeasonsOnServer')}
        </p>
      </Sheet>
    )
  }
  if (step === 'ask') {
    return (
      <Sheet
        title={t('item.download.quality.title')}
        message={t('item.download.quality.message')}
        role="dialog"
        busy={busy === 'download'}
        onCancel={onClose}
        actions={[
          { label: t('common.cancel'), kind: 'cancel', run: onClose },
          { label: t('item.download.quality.pick'), run: openReleases },
          { label: t('item.download.quality.go'), kind: 'primary', run: downloadQuality },
        ]}
      >
        {seasonPicker}
        <SegmentedControl
          label={t('item.follow.quality.label')}
          value={chosen}
          onChange={(v) => setQuality(v)}
          segments={offered.map((r) => ({ value: r, label: r === '2160p' ? '4K' : r }))}
        />
        {busy === 'download' && all && <p className={styles.acquireNote}>{t('item.searchingSeasons')}</p>}
        {state.status === 'error' && (
          <p className={styles.acquireError} role="alert">
            {state.message}
          </p>
        )}
      </Sheet>
    )
  }
  return (
    <Sheet
      title={t('search.releasesTitle', { title: `${title}${releasesHeading}` })}
      message={replace ? t('item.download.replaceHint') : animeOn ? `${t('search.pickHint.video')} ${t('anime.season.hint')}` : t('search.pickHint.video')}
      role="dialog"
      size="large"
      dismissOnOutside
      onCancel={onClose}
    >
      {replace && seasonPicker}
      {animePicker}
      {(state.status === 'error' || cancelError || pinError) && (
        <p className={styles.acquireError} role="alert">
          {cancelError || pinError || (state.status === 'error' && state.message)}
        </p>
      )}
      {(!series || known) && (
        <ReleaseTable
          tmdbId={tmdbId}
          kind={kind}
          season={series && !all && !animeOn ? current : undefined}
          animeSeason={animeOn && anime > 0 ? anime : undefined}
          mode="download"
          quality={sheetQuality}
          best={animeOn && anime > 0 ? undefined : { label: all ? t('item.bestEachSeason') : t('item.bestRelease'), run: downloadBest, busy: busy === 'download' && !picked }}
          busy={picked}
          onPick={pick}
          admin={Boolean(user?.isAdmin)}
          pin={pinned.available ? { onPin: pinRow, pinnedLink: pinned.pin?.link, busyLink: pinning || undefined } : undefined}
        />
      )}
      {busy === 'download' && all && <p className={styles.acquireNote}>{t('item.searchingSeasons')}</p>}
    </Sheet>
  )
}
