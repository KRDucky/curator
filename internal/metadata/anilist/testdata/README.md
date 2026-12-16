# AniList fixtures

Real answers from `POST https://graphql.anilist.co`, recorded 2026-12-16 with the
package's own queries (`../search.graphql`, `../title.graphql`, `../batch.graphql`
plus `../media.graphql`), no authentication, User-Agent `Curator-dev-fixtures`,
4 seconds apart. Trimmed only where noted; no keys, tokens or personal data.

| File | Request | Notes |
|---|---|---|
| `search_frieren.json` | search "Frieren", isAdult false, perPage 5 | |
| `search_spyxfamily.json` | search "Spy x Family", isAdult false, perPage 5 | |
| `media_frieren.json` | Media id 154587 (TV, sequel and side stories) | externalLinks cut to 5 |
| `media_kiminonawa.json` | Media id 21519 (movie) | externalLinks cut to 5; official site is `http://` |
| `media_oshinoko.json` | Media id 150672 (13 synonyms, studio listed twice) | |
| `media_notfound.json` | Media id 999999999 | HTTP 404, `"Not Found."` |
| `batch.json` | Page media id_in [154587, 21519, 150672, 999999999] | externalLinks cut to 5 |
| `bad_query.json` | `Media(id: 1) { nosuchfield }` | HTTP 400 validation error |

Response shapes and error format: https://docs.anilist.co/guide/graphql/ ,
https://docs.anilist.co/guide/graphql/errors , rate-limit headers:
https://docs.anilist.co/guide/rate-limiting
