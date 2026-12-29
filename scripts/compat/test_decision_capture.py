import datetime as dt
import json
import sqlite3
import unittest
from unittest.mock import patch

from capture import ROOT
from decision_capture import api, seed, profile_payload, verify_profile, verify_offered_identity, verify_blocklist_offer


class DecisionCaptureTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.probe = json.loads((ROOT/"testdata/compat/decision-probe.json").read_text())["apps"]

    def test_release_endpoint_cannot_grab(self):
        with patch("decision_capture.docker_bytes") as docker:
            for path, method in (("release", "POST"), ("release", "PUT"),
                                 ("https://other.example", "GET"), ("command", "POST")):
                with self.subTest(path=path, method=method), self.assertRaises(RuntimeError):
                    api("fixture", "sonarr", "test", path, method, {})
            docker.assert_not_called()

    def test_seed_real_pinned_schemas_and_file_links(self):
        for app in ("sonarr", "radarr"):
            with self.subTest(app=app), sqlite3.connect(":memory:") as db:
                for ddl in self.probe[app]["tables"].values():
                    db.execute(ddl)
                c = dict(id="fixture", title="Curator Fixture AA", tvdb="9901111", tmdb="9902222",
                         imdb="tt9903333", mode="interactive", release="Candidate",
                         current="synthetic AV1-Fixture", current_quality="webdl-1080p",
                         blocked_by="failure", size=1 << 30)
                row = seed(db, app, c, 9, 60, None)
                self.assertGreater(row["file_id"], 0)
                if app == "sonarr":
                    self.assertEqual(db.execute("SELECT EpisodeFileId FROM Episodes ORDER BY Id").fetchall(),
                                     [(row["file_id"],), (0,)])
                else:
                    self.assertEqual(db.execute("SELECT MovieFileId FROM Movies").fetchone(), (row["file_id"],))
                self.assertEqual(db.execute("SELECT SourceTitle FROM Blocklist").fetchone(), ("Candidate",))
                failed, published = db.execute("SELECT Date, PublishedDate FROM Blocklist").fetchone()
                self.assertEqual(published, row["blocklist_published"])
                self.assertEqual(dt.datetime.fromisoformat(failed) - dt.datetime.fromisoformat(published),
                                 dt.timedelta(minutes=60))

    def test_offered_provider_ids_require_real_readback(self):
        for provider, field, value, actual in (("tvdb", "tvdbId", "9912345", 9912345),
                ("tmdb", "tmdbId", "9912346", 9912346), ("imdb", "imdbId", "tt9912347", 9912347)):
            with self.subTest(provider=provider):
                c = {"indexer_ids": [{"Provider": provider, "Value": value}]}
                verify_offered_identity(c, {field: actual})
                with self.assertRaises(RuntimeError):
                    verify_offered_identity(c, {})
                with self.assertRaises(RuntimeError):
                    verify_offered_identity(c, {field: 1})

    def test_blocklist_release_requires_exact_publication_date(self):
        for app, mapped in (("sonarr", "mappedSeriesId"), ("radarr", "mappedMovieId")):
            with self.subTest(app=app):
                row = {"title_id": 7, "blocklist": {"seeded_published": "2026-12-28T21:00:00+00:00",
                       "indexer": "Curator Fixture"}}
                r = {"publishDate": "2026-12-28T21:00:00Z", "indexer": "Curator Fixture",
                     "protocol": "usenet", mapped: 7}
                verify_blocklist_offer(app, row, r)
                for change in ({"publishDate": "2024-01-02T00:00:00Z"}, {"indexer": "Other"},
                               {"protocol": "torrent"}, {mapped: 8}):
                    with self.assertRaises(RuntimeError):
                        verify_blocklist_offer(app, row, dict(r, **change))


    def test_profile_deduplicates_grouped_qualities_and_sets_only_selected_scores(self):
        for app in ("sonarr", "radarr"):
            with self.subTest(app=app):
                schema = self.probe[app]["resources"]["qualityprofile/schema"]
                c = {"id": "test", "guide": "trash", "scores": {"av1": -10000},
                     "settings": {"qualities": [{"qualities": ["bluray-1080p"], "allowed": True},
                                                 {"qualities": ["webdl-1080p"], "allowed": True},
                                                 {"qualities": ["webdl-720p"], "allowed": False}],
                                  "upgrade_until": "bluray-1080p", "upgrades_allowed": True,
                                  "upgrade_until_score": 10000, "min_score":0, "min_upgrade_score":1,
                                  "language": "any"}}
                ids = {f"trash/{app}/av1": 1, f"dictionarry/{app}/av1": 2}
                p = profile_payload(app, schema, c, ids)
                self.assertEqual([x["quality"]["id"] for x in p["items"] if x["allowed"]], [3, 7])
                self.assertEqual(len(p["items"]), len(set(x["quality"]["id"] for x in p["items"])))
                self.assertEqual(p["formatItems"], [{"format":1,"score":-10000},{"format":2,"score":0}])
                verify_profile(p,p,app)
