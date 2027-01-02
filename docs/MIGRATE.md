# Bring your library to Curator

Start with a preview. Keep your existing managers and their backups until you have checked the resulting library. Library migration reads the source API, adds records in PostgreSQL and indexes media in place. Leave automatic searches off while checking the results. Sending a release to a download client starts a separate process that can move and replace files.

Sonarr and Radarr previews read the catalogue one title at a time. The source must finish sending the list within 60 seconds. Curator rejects incomplete lists, repeated IDs and catalogues above 1 GiB uncompressed, 500,000 titles or 8 MiB per record.

## Import a folder

No other manager needed: start with the folder that holds your titles, with one folder for each title.

1. Mount the folder in the Curator container and save your **Provider keys**.
2. Open **Import library**. Choose the library, pick the folder and choose **Add and scan**. Curator only reads, and you can close the window while it works.
3. Go through the list. **Needs a title** shows the folders Curator isn't sure about: pick one of the titles it suggests, or search for the right one. Use **Change title** if a match is wrong.
4. Choose what to track and the quality profile, for each folder or for all ticked folders at once. Then choose **Import titles**. Files stay where they are and keep their names.

For anime, Curator can also look up files at AniDB when a folder's name isn't enough. It's off by default. To use it, register a UDP client at AniDB, then enter your account and client under **Settings → Metadata providers → AniDB** and choose when to check files. AniDB is asked slowly, so a large folder takes a while. You can import the other folders meanwhile.

Folders you leave out stay in the list. **Scan again** makes a new list. Videos that sit directly in the folder are counted but not imported, because each title needs a folder of its own.

## Import from Sonarr or Radarr

1. Mount your media in the Curator container. Sign in as the local administrator and open **Provider keys**. Save the TVDB and TMDB credentials needed for your titles. Environment overrides stay in effect.
2. Open **Import library** and set **Import from** to Sonarr or Radarr. Enter the reachable server URL and its API key, and choose **Find source folders**. Confirm each destination in Curator and choose its library, or enter the mappings manually. **Use source library** keeps the library the source gives each title. Only exact matches to already configured Curator roots are prefilled. Include profiles and history if wanted. Scryer supports title inventory only.
3. Choose **Preview library**. You can preview without root mappings to see the original paths. Review unresolved titles first. Search by title, folder or issue, filter to titles needing review, or page through 100 rows at a time. Download the complete report for larger libraries.
   To try one title first, select **Preview only this title** on a ready row, check the new report and import it. Profile import still copies the whole source profile catalogue if enabled. Choose **Preview library** again for the full list.
4. [Back up the Curator database and config](RECOVERY.md). Choose **Import ready titles**. If the inventory or conversion settings changed since the preview, Curator refuses the import and says what changed. Preview again. New episode files for a title that already had some don't count as a change. Reopen **Import library**, with the same manager chosen, to follow the latest job and download its report. Open **Previous imports and mappings** to revisit older reports or reuse the server, folder mappings and options. Enter the API key again and preview before retrying. Curator resumes from the last recorded title after a restart if the inventory still matches. If interrupted, rerun the preview and check existing-title warnings. Preview does not store the source key. The job encrypts it in Curator and deletes it at completion or final failure. Backups made during a job may retain the encrypted value.
5. Repeat for the other manager. Open **Migration checks** to compare counts, review missing files and profiles, and check for compatible indexers and clients per library. Compare with the source and test connections separately. Open each imported title to check its files, quality profile and recent source history. The report flags fewer recorded files than the Sonarr file count or a missing Radarr movie file. This count includes previously indexed files. It cannot verify that every episode matches. You can test a release without downloading it.

## Apply the imported library

A root folder that the import adds to Curator is **staged**: Curator records its titles and files but changes nothing on disk, and doesn't search for its titles. You can mount it read-only until you apply it. A root folder that Curator already had stays live.

1. Look through the staged library. Curator lists what needs you first, then each title's present and new names.
2. Correct what is wrong, then preview again.
3. Mount the folder with write access. If it is still read-only, Curator refuses to begin and names the compose lines to change. The staged library is kept when you recreate the container.
4. Apply all ready titles, or the ones you pick, with the new names or with the names they have. Each title goes live when its own files are done. You can stop between titles, and undo the last group as long as its titles have had no other changes.

## Switch managers

1. Let the old queues finish. Pause the old managers before sharing categories or monitoring the same folders. Existing downloads in those queues do not transfer to Curator. Keep the original configuration and back up media separately from the database.
2. Configure indexers and [download clients](#reuse-download-client-settings). Check categories, custom format scores, profile cutoffs and monitoring. Curator can make different release decisions from the source manager. Start with a single monitored test title and a release you have permission to download.
3. Use a separate download folder outside all library roots. For example, mount one parent containing `/data/downloads`, `/data/tv` and `/data/movies`. Every client needs a path mapping before it can receive releases. When the paths match, enter the client folder and choose **Use same path**. Map only a dedicated download folder. If the downloader reports `/completed`, map it to `/data/downloads` in Curator. With the fresh setup helper, change `read_only: true` on the media bind to `false` in `deploy/compose.override.yaml` only when ready. Run `docker --context default compose up -d --wait` from `deploy/`. Check the paths under **Download clients → Check storage and hardlinks** for saved mappings.
4. Choose **Copy** for the first test if you have room for another copy. This leaves the source in the client. Other modes can remove source files or stop seeding. Check tracker requirements before changing seeding goals or choosing **Import now**. Upgrades may move the previous library file into `.curator-recycle` even in copy mode. See **Replaced files** on the title for the recorded paths.
5. Open **Search releases → Choose releases** on the title. Review the decision, send one release and follow **Downloads**. Check that the correct file and episodes appear on the title, the media plays, and the client has the expected seeding or cleanup state. Look at **Needs attention** before retrying a blocked import. For an unclear send, check the client first to avoid duplicates.
6. Once the trial works, choose **Enable automatic searches** in **Downloads**. Keep the old managers paused. To switch back, disable automatic searches, check ongoing downloads and imports, and stop Curator before restarting the old managers. Rescan any changed folders there. Restoring a database does not undo filesystem changes.

### Duplicate season folders

Library migration leaves your folder names alone. When a new download is imported, Curator may combine duplicate folders for the same season, such as `Season 1` and `Season 01`. This can move existing files, including artwork and subtitles, even when you choose **Copy** for the download.

Open the series and expand **Season folder merges** to see the paths and any reason a move stopped. **Undo merge** queues a move back to the original folders. Curator checks for changed files and occupied paths first. Reopen the series to check progress. Undo only affects the folder merge. The imported download remains in the library.

## Connect one manager from the command line

Start Curator once to initialize its database and encryption key. Mount the media folders in the Curator container. For the first run you can mount them read-only. Set the TVDB key for Sonarr and TMDB key for Radarr as described in the [README](../README.md). The initial preview needs no provider keys or database connection.

From the deploy directory, create `config/sonarr.json` with your server URL, including any reverse proxy prefix. Each root maps the path **in Sonarr** to its mounted path **in Curator**.

```json
{
  "app": "sonarr",
  "url": "http://sonarr:8989",
  "roots": {"/tv": "/data/tv", "/anime": "/data/anime"},
  "rootLibraries": {"/tv": "source", "/anime": "anime"},
  "importProfiles": true,
  "importHistory": true
}
```

For `config/radarr.json` use your Radarr URL and movie folders.

```json
{
  "app": "radarr",
  "url": "http://radarr:7878",
  "roots": {"/movies": "/data/movies"},
  "rootLibraries": {"/movies": "movies"},
  "importProfiles": true,
  "importHistory": true
}
```

Use **Destination library** on each mapping to split one Radarr inventory into Movies and Anime Movies, or one Sonarr inventory into TV and Anime. The most specific mapped root wins. The CLI equivalent is `"rootLibraries": {"/films/animation": "anime_movies"}` with the same source key in `roots`. Every mapped root needs a choice. **Use source library** (`"source"`) keeps the source classification. Without a choice its titles need review. A CLI config can set one `"library"` for all roots instead.

For a wish list, enable **Include monitored titles with no files or folder** or add `"includeWanted": true` to the Sonarr or Radarr configuration. Curator requires an explicit zero episode file count or a movie with `hasFile: false`, a monitored title and a mounted parent folder. It records the title without creating a folder or scanning files. Unknown file counts stay in review.

Use names or addresses reachable from inside Curator. Use HTTPS over untrusted networks. Do not include an API key in a URL or JSON file. The examples below use Bash and the default container user IDs. Change the IDs to match your PUID and PGID.

```bash
cd deploy
read -rsp 'Sonarr API key: ' CURATOR_MIGRATION_KEY
echo
export CURATOR_MIGRATION_KEY
docker --context default compose exec -T --user 1000:1500 -e CURATOR_MIGRATION_KEY curator \
  curator -migrate-library /config/sonarr.json > sonarr-preview.jsonl
```

Each line describes one title. Check the destination folders, IDs and library. A ready title passed local path and identity checks. The source may still disagree with provider metadata or existing Curator records during apply. A review row explains the issue. If you do not know your source roots, preview with an empty roots object and inspect SourcePath. The longest matching mapping wins. You can set `"library": "anime_movies"` for a dedicated Radarr anime instance. Sonarr anime series are recognized by series type.

## Import the ready titles

Back up Curator's database and config together before applying. Pause changes to the source library during the run. Applying reads the source again and processes every ready title. It can add profiles even when no titles are ready.

```bash
docker --context default compose exec -T --user 1000:1500 -e CURATOR_MIGRATION_KEY curator \
  curator -migrate-library /config/sonarr.json -apply > sonarr-result.jsonl
unset CURATOR_MIGRATION_KEY
```

Repeat with the Radarr API key, config and separate output files. Protect these reports as library inventories. A nonzero exit can mean a partial import. Check Problem and Notes. Fix the reported issues and run again. Existing titles with the same folder and source ID are rescanned. Their monitoring and profile choices stay as they are. Missing files in a rescan may be marked missing, so check mounts first. A failed initial profile assignment or episode flag update needs manual review.

## What carries over

- A title needs a supported provider ID and an existing folder. Missing folders and conflicting IDs require review. So do all titles that share a provider ID or a folder with another title in the source, even if the other one is outside the mapped roots. Sonarr episode monitoring follows TVDB episode IDs when available. Curator also copies Sonarr’s choice to monitor all or none of the newly discovered episodes. Change that choice on the series page without changing existing episodes. Linked specials remain subject to Curator's linked-film rules.
- Optional profile import copies quality groups, ordering, cutoffs, format scores, language and custom format definitions. Copies are local and do not follow future guide changes. A conflicting local format or profile stops the copy transaction. You can turn off importProfiles to migrate titles independently. Source size limits, delay rules, tags and download clients are separate.
- Optional history import retains event type, time, release name and source identifiers for associated titles. It discards arbitrary event data and URLs. Repeating a run with the same source URL skips stored events. Keep the URL stable. The imported history is separate from Curator's decision traces.
- Scryer uses the [GraphQL inventory API](https://www.scryer.media/scryer/docs/guides/graphql/). Set app to scryer, use the base URL without /graphql and omit both import options. A key with library management visibility is needed for paths. The importer uses the first directory under the source root shared by the title's visible files. Check that each such directory belongs to exactly one title. Scryer profiles, episode flags and history are outside this importer.

## Review after a restart

If a run stops after adding a title, the profile and episode flags might still need to be set. A rerun checks existing titles for differences and leaves your choices untouched. Use the same import options to check profile assignments. When several libraries share a new root, RootLibrary shows the most common library among the ready rows and MixedRoot is true. The individual title keeps its own library. Existing roots retain their current settings.

A verified source tag in the folder takes priority. With several usable tags, Curator uses the configured provider order. Without a source tag it uses the library's usual source selection.

### Keep using Prowlarr

In **Indexers → Prowlarr sync**, enter the Prowlarr URL as Curator sees it, including any URL base. Create a sync key. Choose one setup method.

- To register automatically, enter the Curator address reachable from Prowlarr and the Prowlarr API key. Choose **Register both apps**. This tests both connections before saving. If one save fails, retry from the same panel. A retry updates matching Curator entries and preserves their sync settings.
- For manual setup, copy the one-time Curator sync key into two new Full Sync applications in Prowlarr. Choose Sonarr with the Curator address ending in `/sonarr` and Radarr with `/radarr`. Use the same Prowlarr URL as above. Container setups usually need service names in place of localhost.

Keep the original applications during verification. Check the feeds after Prowlarr syncs. Pauses and daily limits survive updates. Change categories and search flags in Prowlarr. The application test checks the pairing and indexer settings, without contacting a tracker. The compatibility routes only manage indexers.

Replacing a key requires updating both applications. Revoking it stops incoming changes and keeps the feeds and encrypted feed keys. To disconnect completely, remove the Curator applications from Prowlarr and remove the feeds in Curator. Remove old feeds before switching Prowlarr servers.

## Reuse download client settings

In **Download clients**, open **Copy client settings from Sonarr or Radarr**. Enter the manager address and API key and choose **Find clients**. For SABnzbd, NZBGet or qBittorrent, choose **Fill new client**. Verify the proposed server URL before entering a password or API key. Curator copies the name, address, qBittorrent username and the source TV or movie category into an editable form. It discards the source credentials and leaves the client password or API key blank.

Check all four categories, path mappings and import settings before **Test and add**. If the other manager uses the same client, edit the saved categories instead of adding the same server twice. Pause the old managers before Curator starts using their categories.
