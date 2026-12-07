#!/usr/bin/env python3
"""
KISS v2.1 Index Generator — генерирует specs/index.yaml из всех spec-файлов.
"""

import yaml
from pathlib import Path
from datetime import datetime, timezone


def generate_index(repo_root: Path):
    """Generate specs/index.yaml from all spec files."""
    specs_dir = repo_root / "specs"

    spec_files = list(specs_dir.rglob("*.yaml"))
    spec_files = [f for f in spec_files if f.name != "index.yaml"]

    index = {
        "generated": datetime.now(timezone.utc).isoformat(),
        "total_specs": 0,
        "specs": {
            "core": [],
            "matrices": [],
            "intent_modules": [],
            "shared_modules": [],
            "tools": [],
            "tests": [],
            "adapters": []
        },
        "status_summary": {
            "draft": 0,
            "approved": 0,
            "deprecated": 0,
            "review": 0,
            "blocked": 0,
            "needs_sync": 0
        }
    }

    for spec_file in sorted(spec_files):
        with open(spec_file) as f:
            spec = yaml.safe_load(f)
            if not spec or "id" not in spec:
                continue

            entry = {
                "id": spec["id"],
                "version": spec.get("version", ""),
                "status": spec.get("status", "draft"),
                "file": str(spec_file.relative_to(repo_root)),
                "updated": spec.get("metadata", {}).get("updated", spec.get("metadata", {}).get("created", ""))
            }

            # Categorize by path
            rel_path = str(spec_file.relative_to(specs_dir))
            if "core_archive" in rel_path:
                continue  # Skip archive
            if rel_path.startswith("core/"):
                index["specs"]["core"].append(entry)
            elif rel_path.startswith("matrices/"):
                index["specs"]["matrices"].append(entry)
            elif rel_path.startswith("modules/intent/"):
                index["specs"]["intent_modules"].append(entry)
            elif rel_path.startswith("modules/shared/"):
                index["specs"]["shared_modules"].append(entry)
            elif rel_path.startswith("tools/"):
                index["specs"]["tools"].append(entry)
            elif rel_path.startswith("tests/"):
                index["specs"]["tests"].append(entry)
            elif rel_path.startswith("adapters/"):
                index["specs"]["adapters"].append(entry)

            # Update status summary
            status = spec.get("status", "draft")
            if status in index["status_summary"]:
                index["status_summary"][status] += 1

    # Calculate total
    total = sum(len(v) for v in index["specs"].values())
    index["total_specs"] = total

    # Write index
    index_file = specs_dir / "index.yaml"
    with open(index_file, "w") as f:
        f.write("# Automatically generated - DO NOT EDIT MANUALLY\n")
        f.write(f"# Run: python scripts/generate-index.py\n\n")
        yaml.dump(index, f, default_flow_style=False, sort_keys=False, allow_unicode=True)

    print(f"✅ Generated {index_file}")
    print(f"   Total specs: {total}")
    print(f"   Status: {dict(index['status_summary'])}")


def main():
    repo_root = Path(__file__).parent.parent
    generate_index(repo_root)


if __name__ == "__main__":
    main()
