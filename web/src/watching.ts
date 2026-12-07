// A film or an episode that is only being watched online (mode «stream»: what
// the player asks for is fetched into a cache, nothing is kept) is not a
// download: «Загрузки» lists it apart, and neither the page's «Загружается: N»
// nor the header count includes it. «На сервер» turns it into a real download
// (mode «download»); one that has all its data already (status «seeding»)
// goes with the seeding ones.
import type { Torrent } from './types'

export const isWatching = (t: Pick<Torrent, 'mode' | 'status'>): boolean => t.mode === 'stream' && t.status !== 'seeding'
