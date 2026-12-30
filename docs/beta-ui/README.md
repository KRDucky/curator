# Functional beta UI handoff

This is a working review draft. Keep the next design pass behind functional acceptance of manual import, naming and probing. The reference screens in `design/source/` establish visual direction. Only server responses establish support and data.

## Screen inventory

| Entry | What works | Boundaries |
| --- | --- | --- |
| Sign in and Settings | Local administrator, sign out, filter sections, keyboard activation | Additional accounts and identity providers are planned |
| General | Opening shelf, time zone, numeric date style, 24-hour clock | Server-wide preferences save one field at a time. Log format, bind address, ports and storage are deployment settings |
| Files & folders | Root management, shared container picker, local NFO policy per library | Root operations validate paths independently. Backup and relocation forms await backend support |
| Metadata providers | Keys, provider order per library, pinned source change with preview and confirmation | A provider can fill gaps only through a linked ID. No title-name joins or automatic reassignment |
| Quality profiles and Custom formats & guides | Profiles, scores and default guide | Changing guide leaves existing scores intact |
| Indexers and Download clients | Existing indexer flows, Prowlarr, SABnzbd, qBittorrent, mapped local path browser | NZBGet or Weaver appears only with NZBGet defaults. Client priority determines client preference |
| Connections & notifications | Add, test, enable, disable, display last health, remove and recreate | One library and mapping per entry. Recreate the entry to change a credential |
| API access | Scope by app, optional additions, one-time copy, rotate, revoke, recent access | See [service contracts](contracts.md) |
| Users & security and Remote access | Signed-in administrator, sign out, trusted proxy count and deployment instructions | No role editor or built-in remote tunnel |
| Shelf and title detail | TV, Anime, Movies and Anime Movies share the stored title view, provider links, artwork choices, files, profile, monitoring, release search, decisions and history | Seasons and episode views require a series. Credits, ratings, descriptions and artwork depend on provider data. Filename quality is distinct from probing |
| Migrate | Existing source workflows, local destination picker | Source paths belong to the old server. Test the separate inventory changes before a real migration |
| Naming and Manual import | Client-side implementations behind server route checks | Browser contract fixtures only. No live rename, undo, transfer, correction or progress guarantee |
| Categories & tags, Import lists, External processing | Planned text only | Preserve M8 ownership of FileFlows |

## Workflows to preserve

1. Open **Settings → Files & folders → Root folders**. Select a mounted folder, inspect the chosen path, then explicitly add it. Repeat for each library. In migration choose the path inside Curator and preview before applying. Mapping does not relocate files.
2. Open a title, inspect its metadata and expand **Metadata & artwork**. Choose an alternate poster or restore source order. For identity changes, preview folder and episode impacts before confirming. Keep conflicts visible. Missing art, expired cache entries and unavailable providers must leave the underlying title usable.
3. Under **Download clients**, map the remote completion path to a local path. Only the local side gets Browse. Test before saving. Confirm the per-library categories, client order and import method.
4. Create a disabled connection, test it, then enable it. Testing a notification sends a message. Verify the mapping with a single import and inspect health before relying on retries.
5. Issue a separate service key for each tool. Show its value once, give copy feedback, then clear it on navigation. Rotation invalidates the old key immediately. Never use a key from a screenshot.
6. For manual import keep adopt-in-place distinct from copy, move and hardlink. Keep the source file hierarchy, title restriction, selection, destination, sidecars, unresolved rows, revision and confirmation visible. For naming, saving a format must never trigger a rename. Changes invalidate old impact previews. Test with disposable media when the engines land.

## Components and layout

Preserve Archive typography and bronze palette. Shared tokens live in `web/dist/archive.css`. Reuse the existing rail, mobile Menu, shelf tabs, dialog, field, choice, action, libraryPicker, localPath, artwork, sourceActions and displayDate helpers. Keep fetch and mutation handling in JavaScript modules and domain rules in Go. Use the existing CSP, text nodes, authenticated JSON requests and same-origin checks. Keep image fallbacks and avoid leaking referrers.

The picker is a separate modal. Arrow keys, Home and End move through rows. Enter opens typed paths. Escape returns to the invoking form. Filter before the 10,000-match cap. Eighty rows are returned per page. Test empty, unavailable, permission-denied and read-only directories separately. A shared device number alone never proves a hardlink will succeed.

## Review constraints

Preserve field names, route methods, error messages, confirmations, server revisions, accessibility labels, focus order, secret handling and keyboard paths. Do not remove an action for visual simplicity. Rerun the [verification plan](verification.md) after layout changes. Use synthetic data and mask all credentials. Desktop and tablet share the same data contracts as the phone.

Known issues include long scrolls on richly populated titles, repeated settings shortcuts in the rail, native confirmation prompts and no persistent deep links to subsections. Exercise large real libraries, unusual scripts, long paths and zoomed layouts before visual sign-off. No screen-reader, touch-device or Safari acceptance has been performed.

## Chromium captures

The images show a disposable account and synthetic records. The poster is an inline test fixture returned by the test browser. The picker shows the temporary test mount. No account keys appear.

| Workflow | Desktop | Tablet | Phone |
| --- | --- | --- | --- |
| Settings | [1440](screens/settings-1440.png) | [800](screens/settings-800.png) | [390](screens/settings-390.png) |
| General | [1440](screens/general-1440.png) | [800](screens/general-800.png) | [390](screens/general-390.png) |
| Picker | [1440](screens/picker-1440.png) | [800](screens/picker-800.png) | [390](screens/picker-390.png) |
| Movie | [1440](screens/movie-1440.png) | [800](screens/movie-800.png) | [390](screens/movie-390.png) |
| Episodes | [1440](screens/episodes-1440.png) | [800](screens/episodes-800.png) | [390](screens/episodes-390.png) |
