"""Run from the application root with python -m unittest -v test_specs."""
import subprocess
import sys
import unittest

import json

from build_spec_bundle import PACKAGE, check_index, collect_sources, encode_bundle


class SpecTests(unittest.TestCase):
    def run_script(self, name):
        result = subprocess.run(
            [sys.executable, "-X", "utf8", str(PACKAGE / "scripts" / name)],
            cwd=PACKAGE, capture_output=True, encoding="utf-8",
        )
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)

    def test_contracts(self):
        self.run_script("validate.py")

    def test_links(self):
        self.run_script("check-links.py")

    def test_bundle_contains_the_indexed_sources(self):
        sources = collect_sources(PACKAGE)
        bundle = json.loads(encode_bundle(sources))
        self.assertEqual(bundle["sources"], sources)

    def test_bundle_hash_is_reproducible_and_tracks_changes(self):
        sources = {"specs/b.yaml": "status: draft", "specs/a.yaml": "status: review"}
        self.assertEqual(encode_bundle(sources), encode_bundle(dict(reversed(list(sources.items())))))
        before = json.loads(encode_bundle(sources))["sha256"]
        sources["specs/b.yaml"] += "\nversion: 1.0.0"
        self.assertNotEqual(before, json.loads(encode_bundle(sources))["sha256"])


    def test_index_accepts_draft_and_review(self):
        documents = {
            "specs/core/router.yaml": {"id": "router", "version": "1.7.0", "status": "review"},
            "specs/core/ux.yaml": {"id": "ux", "version": "1.1.2", "status": "draft"},
        }
        rows = [{"file": path, **spec} for path, spec in documents.items()]
        check_index({"total_specs": 2, "specs": {"core": rows}}, documents)

    def test_index_rejects_stale_version_and_wrong_path(self):
        spec = {"id": "router", "version": "1.0.0", "status": "review"}
        path = "specs/core/router.yaml"
        for change in ({"version": "0.9.0"}, {"file": "missing.yaml"}):
            with self.subTest(change=change), self.assertRaises(ValueError):
                row = {**spec, "file": path, **change}
                check_index({"total_specs": 1, "specs": {"core": [row]}}, {path: spec})

