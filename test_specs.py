"""Run from the application root with python -m unittest -v test_specs."""
from pathlib import Path
import subprocess
import sys
import unittest

import yaml


PACKAGE = Path(__file__).resolve().parent / "chatbot-specs-main 12.11.2026" / "chatbot-specs-main"


def check_index(index, documents):
    rows = [row for group in index["specs"].values() for row in group]
    if not documents or len(rows) != index["total_specs"] or len(rows) != len(documents):
        raise ValueError("index.yaml: incorrect number of specifications")
    if {row["file"] for row in rows} != documents.keys():
        raise ValueError("index.yaml: file list differs from active specifications")
    for row in rows:
        for field in ("id", "status", "version"):
            if row[field] != documents[row["file"]][field]:
                raise ValueError(f"{row['file']}: index.yaml has a stale {field}")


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

    def test_index(self):
        specs = PACKAGE / "specs"
        index = specs / "index.yaml"
        documents = {
            path.relative_to(PACKAGE).as_posix(): yaml.safe_load(path.read_text("utf-8"))
            for path in specs.rglob("*.yaml")
            if path != index and "core_archive" not in path.relative_to(specs).parts
        }
        check_index(yaml.safe_load(index.read_text("utf-8")), documents)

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
