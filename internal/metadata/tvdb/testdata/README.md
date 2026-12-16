# TVDB test fixtures

No TVDB key was available, so these files are not captured responses. Their
shape follows the official TheTVDB API v4 OpenAPI spec (swagger 4.9.0):

- Spec: https://github.com/thetvdb/v4-api (`swagger.yml`), rendered at https://thetvdb.github.io/v4-api/
- Schemas used: `SearchResult`, `SearchByRemoteIdResult`, `SeriesExtendedRecord`, `SeasonBaseRecord`,
  `SeasonType`, `EpisodeBaseRecord`, `MovieExtendedRecord`, `ArtworkExtendedRecord`, `RemoteID`,
  `Translation`, `TranslationExtended`, `TagOption`, `Company`, `ContentRating`, `EntityUpdate`, `Links`; the
  response envelopes (`status`, `data`, `links`) of `/login`, `/search`, `/search/remoteid/{remoteId}`,
  `/series/{id}/extended`, `/series/{id}/episodes/{season-type}/{lang}`, `/series/{id}/translations/{language}`,
  `/movies/{id}/extended` and `/updates`.
- The spec has no response examples. Artwork type IDs and remoteIds `sourceName` values
  ("IMDB", "TheMovieDB.com") follow TVDB's own Kodi scrapers:
  https://github.com/thetvdb/metadata.tvshows.thetvdb.com.v4.python (`resources/lib/tvdb.py`, `series.py`) and
  https://github.com/thetvdb/metadata.movies.thetvdb.com.v4.python (`resources/lib/movies.py`).
  "TV Maze" and "Official Website" as source names are assumed, not confirmed.
- Error bodies (`error_401.json`, `error_404.json`) are shaped after TVDB's usual
  `{"status":"failure","message":...}` answer; the client reads only the HTTP status.

Values: Game of Thrones (TVDB 121361, IMDb tt0944947, TMDB 1399, TV Maze 82) uses public IDs;
episode IDs, artwork paths, scores, tags and the movie record (ID 190, "Spirited Away") are
illustrative. Lists are trimmed. `malformed.json` is cut off on purpose. No key, token or
personal data is in any file; the login token is a placeholder.
