// The addon's web part: it registers its pages, «Управление» tiles, its
// slot entries, events and strings when the app loads it. React, the router
// and the SDK are the app's own (the Vite plugin maps the imports); the UI
// is the SDK's `ui`. Downloads, sources and the downloads settings are
// admins'; adults get find-and-add under «Поиск» (owner answer 1). Every
// title and label is a key of `strings`, resolved by the core when it
// draws it, in the interface language.
import { registerAddon, type EmptyStateAction } from '@antresol/addon-sdk'
import { ID } from './api'
import { useActiveDownloads, useDownloadsProgress } from './badge/useActiveDownloads'
import { useEpisodePlay } from './episodes/useEpisodePlay'
import { FindAndAddBlock } from './find/FindAndAddBlock'
import { Follows } from './follow/Follows'
import { MyFollows } from './follow/MyFollows'
import { RequestReleaseSheet } from './find/RequestReleaseSheet'
import { AddSource, EditSource } from './pages/AddSource'
import { Downloads } from './pages/Downloads'
import { Settings } from './pages/Settings'
import { Sources } from './pages/Sources'
import { SeedingStats } from './stats/SeedingStats'
import {
  downloadable,
  FollowTile,
  openDownload,
  openPinned,
  openRest,
  pinnable,
  restDownloadable,
  TitlePanels,
  watchableOffLibrary,
  watchFromTitle,
} from './titlepage/TitlePanels'
import { flat, type Key } from './strings'
import { PlayerActions } from './watch/StatsAction'
import { useWatchProgress } from './watch/useWatchProgress'
import { MigratePageRoute } from './migrate/MigratePageRoute'
import { libraryVideo, openVoiceOverSheet, VoiceOverSheet } from './voices/VoiceOverSheet'
import { WatchNote } from './watch/WatchNote'

// a strings key, checked here; the core resolves it
const k = (key: Key): string => key

/** «Найти и добавить» on an empty library page: «Поиск» with that page's catalog (?dk=); Home's with none. */
const EMPTY_SCOPES: EmptyStateAction['scope'][] = ['home', 'video', 'music', 'book', 'audiobook', 'comic']

// the admins' count of running downloads beside the navigation («Загрузки: N»),
// its glyph in a ring of how far they have got (`useProgress`: a core that does
// not know the field ignores it, so it stays out of the object literal's type check)
const downloadsBadge = {
  to: 'downloads',
  icon: 'download' as const,
  label: k('badge.label'),
  useCount: useActiveDownloads,
  useProgress: useDownloadsProgress,
  admin: true,
}

// «Смотреть сейчас» among the core's «Смотреть ▾» ways. `offerWay`: the way of
// x/app whose offers (ways.offers) it starts (core 0.8.107; an older app
// ignores it and never hands an offer; a constant, so that an older SDK's
// types take it)
const watchWay = { label: k('watch.now'), icon: 'play' as const, watchWay: true as const, offerWay: 'watch', visible: watchableOffLibrary, run: watchFromTitle }

// `inMenu`: a row of the page's «…» menu, not a round button (a newer core;
// an older one ignores it and draws the button; constants, as above, so that
// an older SDK's types take them). «Найти озвучку»: a library film or series
const voiceOver = { label: k('vo.find'), icon: 'speaker' as const, inMenu: true as const, visible: libraryVideo, run: openVoiceOverSheet }
const pinnedRelease = { label: k('pin.menu'), icon: 'bookmark' as const, inMenu: true as const, visible: pinnable, run: openPinned }

registerAddon(ID, {
  routes: [
    { path: 'downloads', admin: true, title: k('common.downloads'), element: () => <Downloads /> },
    { path: 'sources', admin: true, title: k('sources.title'), element: () => <Sources /> },
    { path: 'sources/add', admin: true, title: k('sources.add.title'), element: () => <AddSource /> },
    { path: 'sources/add/:id', admin: true, title: k('sources.add.title'), element: () => <AddSource /> },
    { path: 'sources/:sourceId/edit', admin: true, title: k('sources.title'), element: () => <EditSource /> },
    { path: 'settings', admin: true, title: k('tsettings.title'), element: () => <Settings /> },
    // «Мои слежения» (adults, from the profile menu) and the admins' «Слежение»
    { path: 'follows', title: k('follows.mine'), element: () => <MyFollows /> },
    { path: 'manage/follows', admin: true, title: k('follows.manage'), element: () => <Follows /> },
    // «Переезд» from Prowlarr, Sonarr, Radarr and qBittorrent (the core's page over x/admin/migrate…)
    { path: 'migrate', admin: true, title: k('migrate.addon.title'), element: () => <MigratePageRoute /> },
  ],
  // its card on the core's «Управление → Переезд», after the media servers
  migrateSources: [{ id: 'torrents', name: k('migrate.addon.sources'), icon: 'arrowRight', to: 'migrate', admin: true }],
  manageTiles: [
    // «Загрузки и источники» of «Управление», tile glyphs of the core's set
    { label: k('common.downloads'), icon: 'arrowDownCircle', tint: 'green', group: 'downloads', to: 'downloads', admin: true },
    { label: k('manage.section.sources'), icon: 'antenna', tint: 'orange', group: 'downloads', to: 'sources', admin: true },
    { label: k('tsettings.title'), icon: 'sliders', tint: 'gray', group: 'downloads', to: 'settings', admin: true },
    { label: k('follows.manage'), icon: 'eye', tint: 'indigo', group: 'downloads', to: 'manage/follows', admin: true },
  ],
  // «Мои слежения» for adults who are not the admin (the admin has «Управление → Слежение»)
  profileMenu: [{ label: k('follows.mine'), icon: 'eye', to: 'follows', visible: (u) => !u.isAdmin }],
  // «Смотреть сейчас» in the core's input player: the waiting note, «Оставить
  // на сервере» in its top bar, and the download's progress it waits on
  playerNotes: [{ element: WatchNote, actions: PlayerActions, useProgress: useWatchProgress }],
  searchBlocks: [{ element: FindAndAddBlock }],
  emptyStateActions: EMPTY_SCOPES.map((scope) => ({
    scope,
    label: k('find.add'),
    icon: 'search' as const,
    to: scope === 'home' ? '/search' : `/search?dk=${scope}`,
  })),
  navBadges: [downloadsBadge],
  // «Одобрить» in «Запросы»: the release picker of the requested title
  requestActions: [{ element: RequestReleaseSheet }],
  statsBlocks: [{ element: SeedingStats, admin: true }],
  // «Следить» is a round button of the action row (a tile on a phone); under
  // the row of an item's and a title's page: only what needs attention
  itemPanels: [{ element: FollowTile, inRow: true }, { element: TitlePanels }],
  // a title off the library: «Смотреть сейчас» among the core's «Смотреть ▾»
  // ways and the round «Скачать»; a library series: the round «Скачать
  // недостающее»; in the «…» menu, the voice-over search and the pinned
  // release; each run returns its sheet
  itemActions: [
    watchWay,
    { label: k('download.title'), icon: 'download', visible: downloadable, run: openDownload },
    { label: k('rest.open'), icon: 'download', visible: restDownloadable, run: openRest },
    voiceOver,
    pinnedRelease,
  ],
  // the player's audio menu: the same search for what plays (never online playback)
  playerTrackActions: [
    {
      label: k('vo.find'),
      icon: 'speaker',
      visible: libraryVideo,
      run: (it, close) => <VoiceOverSheet itemId={it.id} title={it.title} onClose={close} />,
    },
  ],
  // the episode guide's pinned and torrent sources (library and online
  // are the core's): their names, and where they sort on the core's scale
  // (library 0 < pinned < online 20 < torrent)
  episodeActions: [
    {
      kinds: ['pinned', 'torrent'],
      labels: { pinned: k('episodes.kind.pinned'), torrent: k('episodes.kind.torrent') },
      order: { pinned: 10, torrent: 30 },
      use: useEpisodePlay,
    },
  ],
  // short names (contract, Events): `progress` (library downloads, adults),
  // `follow-checked` (adults: a check ended) and admin.progress /
  // admin.source-status / admin.follow-queued, which reach admins only as
  // addon.torrents.admin.<name>; admin.migrate.progress («Переезд») likewise
  events: ['progress', 'source-status', 'follow-checked', 'follow-queued', 'migrate.progress'],
  strings: flat,
})
