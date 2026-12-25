# Release-name corpus

Table-driven test data for `internal/parser` and its subpackages. Each topic
has one JSON file, an array of cases:

```json
[
  {
    "name": "Show.Name.S01E01.720p.HDTV.x264-GROUP",
    "from": "sonarr:QualityParserFixture",
    "quality": "hdtv-720p"
  },
  {
    "name": "[Group] Show Name - 01-12 [1080p]",
    "from": "curator",
    "absolute_episodes": [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12],
    "upstream": {"sonarr": {"absolute_episodes": [1]}},
    "why": "Sonarr reads an absolute range only when ..."
  }
]
```

- `name`: the release name or file path exactly as it is parsed.
- `from`: where the case came from. `sonarr:<Fixture>` and `radarr:<Fixture>`
  are cases ported from their parser tests (commits below). `curator` is a case
  we added, usually a name upstream gets wrong.
- Other keys are the expected Curator result. Each test file documents which
  keys it reads; a key that's absent isn't checked.
- `upstream`: only when Curator deliberately parses a name differently from
  Sonarr or Radarr. It holds what the upstream app returns (checked against its
  `/api/v3/parse` endpoint), so the compatibility suite knows the difference is
  intended. Always paired with `why`.
- `skip`: a reason string. The case is kept but not run, for example an
  upstream test that upstream itself marks as ignored.

`provider-ids.json` holds names and paths with provider ID tags, and
look-alikes that have none; its keys are listed in
`internal/parser/provider_ids_test.go`. That tags don't disturb the rest of a
parse is covered by `episode-provider-ids.json` and `movie-provider-ids.json`.

## Provenance

Ported cases come from the test fixtures of:

- Sonarr `develop` at `5c6c271` (https://github.com/Sonarr/Sonarr), GPL-3.0
- Radarr `develop` at `6aaf5d3` (https://github.com/Radarr/Radarr), GPL-3.0

"upstream" values were taken from the `linuxserver/sonarr:develop` (Sonarr
5.0.0.3119) and `linuxserver/radarr:develop` (Radarr 7.1.1.11035) images on
2026-12-16 (the `provider-ids` families on 2026-12-25). Those builds may be a few commits away from the source above.

See `NOTICE` at the repository root.
