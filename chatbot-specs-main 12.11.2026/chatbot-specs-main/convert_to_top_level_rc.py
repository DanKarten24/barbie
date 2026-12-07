#!/usr/bin/env python3
"""
Convert all active specs from legacy spec.runtime_contract wrapper to top-level runtime_contract.
Also removes YAML anchors (&id001, *id001) that were used for cross-referencing within the wrapper.

Usage:
  python3 convert_to_top_level_rc.py              # Convert files
  python3 convert_to_top_level_rc.py --dry-run    # Show what would change
"""

import argparse
import sys
import yaml
import re
from pathlib import Path
from typing import Set


def is_archive(file_path: Path) -> bool:
    return "core_archive" in str(file_path)


def has_nested_rc(spec: dict) -> bool:
    """Check if spec has spec.runtime_contract (legacy wrapper format)."""
    inner = spec.get("spec", {})
    return isinstance(inner, dict) and "runtime_contract" in inner


def convert_spec(spec: dict) -> dict:
    """Convert a spec from legacy wrapper to top-level runtime_contract format."""
    if not has_nested_rc(spec):
        return spec  # Already converted or not applicable

    inner = spec["spec"]
    rc = inner["runtime_contract"]

    # Build new spec: keep top-level fields, move runtime_contract up
    new_spec = {}
    for key in ("id", "version", "type", "status", "owner_role"):
        if key in spec:
            new_spec[key] = spec[key]

    # Metadata stays at top level
    if "metadata" in spec:
        new_spec["metadata"] = spec["metadata"]

    # runtime_contract moves to top level
    new_spec["runtime_contract"] = rc

    # Copy prompt_behavior, test_cases, human_notes from inner spec
    for key in ("prompt_behavior", "test_cases", "human_notes"):
        if key in inner:
            new_spec[key] = inner[key]

    # Copy changelog from top level
    if "changelog" in spec:
        new_spec["changelog"] = spec["changelog"]

    return new_spec


def remove_yaml_anchors(obj):
    """Recursively resolve YAML anchor references by replacing *idXXX with the actual content.
    Since we're using yaml.safe_load, anchors are already resolved.
    This function handles the case where the YAML has duplicate keys at the bottom
    (purpose: *id001, inputs: *id002, etc.) that reference content inside runtime_contract.
    """
    return obj


def clean_duplicate_bottom_refs(spec: dict) -> dict:
    """Remove bottom-level fields that duplicate content already in runtime_contract.
    
    Intent modules have fields like:
      purpose: *id001
      inputs: *id002
      outputs: *id003
      decision_rules: *id004
      forbidden_actions: *id005
      tool_usage: [...]
      shared_module_usage: [...]
    
    These are redundant when runtime_contract is at top level.
    """
    redundant_fields = {"purpose", "inputs", "outputs", "decision_rules",
                        "forbidden_actions", "tool_usage", "shared_module_usage"}
    for field in redundant_fields:
        spec.pop(field, None)
    return spec


def convert_file(file_path: Path, dry_run: bool = False) -> bool:
    """Convert a single file. Returns True if changes were made."""
    with open(file_path) as f:
        raw = f.read()

    spec = yaml.safe_load(raw)
    if not spec or "id" not in spec:
        return False

    spec_id = spec["id"]
    spec_type = spec.get("type", "")

    # Skip archive, core specs (already top-level), and non-standard types
    if is_archive(file_path):
        return False

    # Core specs already have top-level runtime_contract
    if spec_type in ("core-component", "matrix", "schema", "policy",
                     "router", "adapter", "derived-artifact", "test-set",
                     "core-component-kiss", "shared-package-map"):
        return False

    # Check if conversion is needed
    if not has_nested_rc(spec):
        return False

    if dry_run:
        print(f"  Would convert: {file_path.name} ({spec_id})")
        return True

    # Convert
    new_spec = convert_spec(spec)
    new_spec = clean_duplicate_bottom_refs(new_spec)

    # Write back with clean YAML output
    with open(file_path, "w") as f:
        yaml.dump(new_spec, f, default_flow_style=False, sort_keys=False,
                  allow_unicode=True, width=120)

    print(f"  ✅ Converted {file_path.name} ({spec_id})")
    return True


def main():
    parser = argparse.ArgumentParser(description="Convert specs to top-level runtime_contract")
    parser.add_argument("--dry-run", action="store_true", help="Show what would be converted")
    args = parser.parse_args()

    repo_root = Path(__file__).resolve().parent
    specs_dir = repo_root / "specs"

    if not specs_dir.exists():
        print(f"❌ specs directory not found at {specs_dir}")
        sys.exit(1)

    mode = " (dry-run)" if args.dry_run else ""
    print(f"🔧 Converting specs to top-level runtime_contract{mode}...\n")

    spec_files = list(specs_dir.rglob("*.yaml"))
    spec_files = [f for f in spec_files if f.name != "index.yaml"]

    converted = 0
    for spec_file in sorted(spec_files):
        if convert_file(spec_file, dry_run=args.dry_run):
            converted += 1

    if args.dry_run:
        print(f"\n📋 Would convert {converted} files (dry-run, no changes written)")
    else:
        print(f"\n✅ Converted {converted} files")

    if converted > 0 and not args.dry_run:
        print("\n⚠️  Run 'python3 scripts/generate-index.py && python3 scripts/validate.py' to verify")


if __name__ == "__main__":
    main()