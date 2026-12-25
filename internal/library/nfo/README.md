# NFO sidecars (M4.9)

This package implements the local metadata codec and safe file operations.
It deliberately has no provider, HTTP, SQL, or library-store dependencies.

## Integration contract

- Open a configured library root with `os.OpenRoot`. All paths passed to
  `Discover`, `ReadSidecar`, and `WriteSidecar` are relative to that root.
- For each title, call `Discover` for the appropriate scope: show folder
  (`tvshow.nfo`), known season folder (`season.nfo`), or movie/episode
  file (video-basename NFO, plus `movie.nfo` for movies). The result
  deliberately contains **all** present candidates, including malformed,
  unreadable and wrong-scope candidates. Do not silently select the first
  candidate or discard a conflict.
- Each record keeps provider-qualified IDs, source field, default flag,
  metadata, and numbering. Consecutive episode records remain separate.
  Invalid values and incompatible IDs within a record are reported in
  `Record.Notes`; conflicting ID candidates are retained. Distinct IDs
  from cour-based anime providers are permitted on show records. Bare
  numeric `<id>` values do not prove a provider.
- Treat all NFO values as evidence. Resolve title identity using metadata's
  normal reconciliation with explicit path IDs and provider mappings.
  Episode and season entity IDs are **not** title IDs; use their scope and
  episode ordering and do not feed them into title `metadata.Resolve`.
  Season-level AniDB/AniList/MAL/Kitsu IDs can identify separate anime
  cours and are reconciled through the library's mapping rules.
  URL-only references with unknown kind need verification; never fetch
  arbitrary URLs from a sidecar. No identity is changed by this package.
- Persist path, fingerprint, records/provenance, and conflict/error reasons
  in the library domain. Unchanged fingerprints can skip re-indexing.
  An NFO failure is distinct from whether a media file is safely indexed.
- Use `Names` to choose an export destination, after checking for any
  competing existing sidecars. Supply current known metadata, the intended
  detail level, and the appropriate per-library policy. The caller owns
  settings, provider cache expiry, scheduling, preview and export history.
- `ProtectExisting` (zero value): create only or return an identical
  no-op. It never replaces different existing content.
- `FillMissing`: explicit opt-in, using the snapshot from the approved
  preview. Existing XML values, custom elements, comments and playback
  metadata remain intact. Locked, invalid or conflicting records are
  protected. A fill operation assumes the title identity was already
  reconciled; it does not infer identity from matching title text.
- `ReplaceGenerated`: explicit opt-in, using the snapshot returned by
  the **last successful export**, not a new scan of user-edited XML.
  Canonical generated XML is additionally checked, so the ownership
  marker alone cannot authorize deleting unknown fields.
- Save the successful write's snapshot rather than assuming ownership
  from its filename or marker. Repeated identical writes are no-ops.
  Filenames, folders, and media data are never changed by these helpers.

## Safety and compatibility

The codec accepts UTF-8 (including a BOM), known XML document scopes, and
recognized standalone provider URL forms. It rejects scene release notes,
DTDs/external entities, unsupported XML roots, and excessive document size
or complexity. It does not attempt a network request. XML output is
escaped and includes standard `uniqueid` elements and unambiguous
legacy provider ID tags.

File operations use confined `os.Root` handles, reject symlink sidecars
and nonregular files, and avoid following a final-component symlink or
blocking on a raced-in FIFO on Linux. Writes use an exclusive sibling
temporary file, sync its contents, and publish using an atomic no-clobber
hard link (creation) or rename (update). Filesystems without hard-link
support fail safely on creation. A post-publication directory sync failure
returns the published snapshot together with an error; callers must not
assume the write was rolled back.

A fingerprint check before publication detects changes after a preview,
and Curator's own writes are serialized. Portable filesystem rename
does not provide an atomic compare-and-swap against another application's
write in the final instant before replacement. Prefer the default
non-overwriting policy on shared media directories. The mode bits of a
modified sidecar are preserved, but its inode is replaced; no attempt is
made to preserve filesystem-specific ACLs, xattrs, or ownership.

Synthetic fixtures exercise representative Kodi/Jellyfin-style movie,
series and multi-episode metadata. The parent library package integrates
these helpers through `nfo_index.go`, `nfo_episodes.go`, `nfo_review.go`
and `nfo_export.go` (migration 00009). See `nfo_integration_test.go` for
end-to-end adoption/export cases, and `nfo_realworld_test.go` for sidecars
as other software writes them. Raise `ReaderVersion` whenever the same file
would be read differently, so stored documents are read again. These PostgreSQL tests require the
project's test database and Go dependencies; live consumer interoperability
is still outstanding. Automatic sidecar writes are opt-in per library.

Reference conventions: [Kodi NFO files](https://kodi.wiki/view/NFO_files)
and [Jellyfin local NFO metadata](https://jellyfin.org/docs/general/server/metadata/nfo/).
