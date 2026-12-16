# TMDB test fixtures

All fixtures come from the response examples in TMDB's official OpenAPI document
(https://developer.themoviedb.org/openapi/tmdb-api.json, API v3, fetched 2026-12-16), which are the examples shown on
the reference pages at https://developer.themoviedb.org/reference. Long arrays were trimmed. Credits (crew, guest
stars) were removed from episodes. No keys, tokens or personal data.

| File | Source (reference page) | Changes |
|---|---|---|
| `search_tv.json` | search-tv | none |
| `search_movie.json` | search-movie | first 3 results |
| `tv_1399.json` | tv-series-details, with the examples of tv-series-external-ids, -alternative-titles, -translations, -content-ratings, -keywords, -images and -episode-groups appended as `append_to_response` returns them | seasons 0–2; 4 alt titles; translations de/ja/en; 4 ratings; 2 images per type; `id` removed from appended parts |
| `tv_1399_images.json` | tv-series-images | one poster only (stands in for a `include_image_language=ja` answer) |
| `tv_1399_season_1.json` | tv-season-details | episodes 1, 2 and 10 (the finale); no credits |
| `tv_1399_episode_groups.json` | tv-series-episode-groups | none |
| `episode_group.json` | tv-episode-group-details (Comedians in Cars Getting Coffee, type 4) | first 2 groups, 2 episodes each |
| `movie_11.json` | movie-details (Star Wars), with movie-alternative-titles, -translations, -release-dates, -images, -keywords appended | the appended examples are for Fight Club (550) on TMDB's site; trimmed and `id` removed. `external_ids` rewritten with Star Wars' real IMDb/Wikidata IDs |
| `collection_10.json` | collection-details | first 2 parts |
| `find_imdb.json` | find-by-id | none |
| `find_tvdb.json` | find-by-id shape, `tv_results` filled with the search-tv example hit | made up from the two examples |
| `tv_changes_1.json`, `tv_changes_2.json` | changes-tv-list | first 5 IDs split over 2 pages; paging fields rewritten |
| `movie_changes_1.json` | changes-movie-list | first 3 IDs, one page |
| `error_401.json`, `error_404.json` | https://developer.themoviedb.org/docs/errors (status codes 7 and 34) | none |
