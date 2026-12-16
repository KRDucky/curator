# Anime mapping list fixtures

Trimmed copies of the two real lists, picked to cover every oddity the parser
handles. They are test fixtures only: Curator never bundles the lists, and each
install downloads them itself.

| File | Source | Version | Entries |
|---|---|---|---|
| `anime-list-master.xml` | https://raw.githubusercontent.com/Anime-Lists/anime-lists/master/anime-list-master.xml | commit `1923512762886da335e2ca39adfa19e624f76a5e` (2026-12-04), downloaded 2026-12-16 | 31 of 17,153 |
| `anime-list-full.json` | https://raw.githubusercontent.com/Fribb/anime-lists/master/anime-list-full.json | commit `e16607d1ebd757222d8368ff7b91bbfb4c03945a` (2026-12-15), downloaded 2026-12-16 | 39 of 40,072 |

Entries are copied unchanged (the JSON is re-indented). Neither repository
declares a licence, and Fribb's list is partly built from the ODbL-licensed
anime-offline-database, so the full files are never committed or shipped.

## What the entries cover

Anime-Lists (by AniDB ID):

- 1, 3, 4, 5: plain seasons of one TVDB series; 5 has a specials pair list.
- 7, 104, 1185, 159, 220, 754, 2037, 2674, 357: `tvdbid` is "movie", "OVA",
  "ova", "hentai", "tv special", "music video", "web", "other", or empty.
- 7439: several `tmdbid` and `imdbid` values (comma lists); 4932: seven IMDb IDs.
- 19, 69, 4880: `defaulttvdbseason="a"` and `tmdbseason="a"` (absolute) with
  range rows; 69 has TMDB-only rows and an open-ended row (no `end`); 4880 has
  rows with both `tvdbseason` and `tmdbseason`.
- 11, 49, 1497: default season 0 with positive and negative `episodeoffset`;
  49 has `tmdboffset`.
- 12: pairs from regular episodes into specials, ranges with negative offsets.
- 23: range row plus a `;4-0;` pair (no equivalent).
- 25: a special unmapped in season 0 but mapped into season 1; `<before>`.
- 108: one AniDB episode to several TVDB episodes (`3-6+7`).
- 113: pair list without the leading `;`.
- 1091: `anidbseason="2"`.
- 9125: a movie entry with a TMDB TV placement and a TMDB-only pair (`301-1`).
- 9304: a row with only `offset` (no `start`/`end`).
- 62, 741: `<supplemental-info replace="true">`, studio, fanart thumb.

Fribb: the same AniDB IDs where Fribb has them, plus 102 (`season` with only
`tmdb`), 118 (ONA), 205 (`imdb_id: [""]`), 391 (`episode_offset` with a
non-zero season), 8357 (three films, TVDB season 0), 19827 (type UNKNOWN), 159
(no `type`, no other IDs), and three entries with no AniDB ID.

## Format documentation

- Anime-Lists README, "Format" section:
  https://github.com/Anime-Lists/anime-lists/blob/master/README.md
- HAMA (the Plex agent the lists were made for), `tvdb_ep` and `tmdb_ep`:
  https://github.com/ZeroQI/Hama.bundle/blob/master/Contents/Code/AnimeLists.py
  Curator's `MapEpisode` follows `tmdb_ep`'s order for both TVDB and TMDB:
  individual pairs, then start/end ranges, then the default season (regular
  episodes only; specials need an explicit mapping).
- Fribb's generator: https://github.com/Fribb/anime-lists-generator

## Refreshing

Download both files into a scratch directory (never into the repo), then pick
entries with the same coverage. The script used is kept outside the repo; any
replacement must keep every case above.
