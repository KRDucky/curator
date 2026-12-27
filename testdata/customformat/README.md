# Custom format test data

Used by `internal/customformat`. The expected results were read from real apps
on 2026-12-26, not worked out by hand: the formats were loaded into the
`linuxserver/sonarr:develop` (5.0.0.3119) and `linuxserver/radarr:develop`
(7.1.1.11035) images, and each name went through `/api/v3/parse`.

- `app-matches.json`: made-up formats that cover every condition type, negated
  and not, and mixes of required and optional ones; and for each release the
  formats the app matched. Names that Curator's parser deliberately reads
  differently are left out, so a failure here is a fault in the matching. The
  endpoint always has size 0 and no indexer flags, and knows no title, so
  sizes, flags and original languages are covered only by the unit tests, which
  follow the apps' source.
- `disc-formats.json`: the guides' own BR-DISK and Full Disc formats, from
  TRaSH-Guides `b839273` and Dictionarry `7f8638a` (both MIT).
- `disc-fixes.json`: names those two formats are tried on. `original` is what
  the app returned, which Curator must return too with its fix off; `want` is
  the result with the fix on. Where they differ, `why` says what the guide gets
  wrong.
