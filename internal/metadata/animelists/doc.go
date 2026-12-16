// Package animelists downloads, parses and queries the two community anime
// ID mapping lists:
//
//   - Anime-Lists anime-list-master.xml
//     (https://github.com/Anime-Lists/anime-lists): AniDB entry to TVDB
//     series, season ("a" for absolute numbering) and episode offset, the
//     TMDB equivalents, IMDb IDs and per-episode mapping lists.
//   - Fribb anime-list-full.json (https://github.com/Fribb/anime-lists):
//     AniDB, AniList, MyAnimeList, Kitsu, TVDB, TMDB and IMDb IDs of one
//     anime entry, with TVDB/TMDB season and offset but no episode lists.
//
// Fetch downloads a list with its ETag; ParseAnimeLists and ParseFribb read
// them with streaming decoders that treat the files as untrusted input (size,
// entry and field caps; odd values are dropped with a note, not trusted).
// An Index joins both lists in memory, answers "what are this entry's other
// IDs" for any ID, and turns an AniDB episode into its TVDB or TMDB episode
// the way HAMA and the Kodi AniDB scraper read the Anime-Lists format.
// Hand-made overrides (Index.Apply) win over both lists.
//
// Terms: neither list declares a licence, and Fribb's list is partly built
// from the ODbL anime-offline-database. Curator never bundles them: each
// install downloads them itself (at most daily; package mappings stores
// them and runs the download job). Credit both projects on the About page.
package animelists
