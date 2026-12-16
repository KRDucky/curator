# Curator

[Curator](https://github.com/KRDucky/curator) manages TV, anime and movie libraries.
It finds releases, scores them with TRaSH-Guides (or Dictionarry) custom formats,
sends them to your download client and imports them. It replaces Sonarr and Radarr.

**Media and downloads:** add one dataset that holds both under Additional Storage
(for example at /data), so Curator can hardlink and move files instead of copying them.

**Config storage** holds secret.key, which decrypts the API keys stored in the database.
Back it up together with the PostgreSQL dataset; one without the other can't be restored.

**Metadata keys:** TMDB and TVDB need your own API keys. Enter them here or later in Settings.
AniList needs none.
