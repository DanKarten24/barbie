"""Validate and assemble the indexed spec snapshot."""
import argparse
import hashlib
import json
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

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


def collect_sources(package):
    specs = package / "specs"
    index = specs / "index.yaml"
    sources = {
        path.relative_to(package).as_posix(): path.read_text("utf-8")
        for path in sorted(specs.rglob("*.yaml"))
        if path != index and "core_archive" not in path.relative_to(specs).parts
    }
    check_index(yaml.safe_load(index.read_text("utf-8")), {
        name: yaml.safe_load(source) for name, source in sources.items()
    })
    return sources


def encode_bundle(sources):
    payload = {"format_version": 1, "sources": sources}
    canonical = json.dumps(payload, sort_keys=True, ensure_ascii=False, separators=(",", ":"))
    canonical = canonical.replace("\u2028", r"\u2028").replace("\u2029", r"\u2029")
    payload["sha256"] = hashlib.sha256(canonical.encode("utf-8")).hexdigest()
    return json.dumps(payload, sort_keys=True, ensure_ascii=False, indent=2) + "\n"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.parse_args()
    with tempfile.TemporaryDirectory() as directory:
        snapshot = Path(directory)
        for name in ("schemas", "scripts", "specs"):
            shutil.copytree(PACKAGE / name, snapshot / name)
        for script in ("validate.py", "check-links.py"):
            subprocess.run(
                [sys.executable, "-X", "utf8", str(snapshot / "scripts" / script)],
                cwd=snapshot, stdout=sys.stderr, check=True,
            )
        sys.stdout.buffer.write(encode_bundle(collect_sources(snapshot)).encode("utf-8"))


if __name__ == "__main__":
    main()

