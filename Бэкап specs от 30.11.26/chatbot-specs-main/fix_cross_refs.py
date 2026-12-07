#!/usr/bin/env python3
"""
Fix broken cross-references in spec files after KISS v2.1 tools patch.
Handles both:
  - Core specs: runtime_contract at top level
  - Tool/Module specs: spec.runtime_contract (nested)

Usage:
  python3 fix_cross_refs.py              # Fix files (write changes)
  python3 fix_cross_refs.py --dry-run    # Show what would be fixed
  python3 fix_cross_refs.py --check      # Only check for unresolved refs
"""

import argparse
import sys
import yaml
from pathlib import Path
from typing import Dict, List, Optional, Set, Tuple


def get_rc(spec: dict) -> dict:
    """Get runtime_contract regardless of nesting."""
    if "runtime_contract" in spec:
        return spec["runtime_contract"]
    inner = spec.get("spec", {})
    if isinstance(inner, dict) and "runtime_contract" in inner:
        return inner["runtime_contract"]
    return inner


# Map of old/incorrect names to correct spec IDs
# None = remove the reference entirely
RELATED_SPECS_FIX_MAP: Dict[str, Optional[str]] = {
    # Adapter names → adapter-spec
    "yclients-adapter": "adapter-spec",
    "samosale-adapter": "adapter-spec",
    "umnico-adapter": "adapter-spec",
    "adapter-specification": "adapter-spec",
    # Matrix names
    "transition-matrix": "transitions",
    # Core spec names
    "orchestrator": "orchestrator-spec",
    "handoff-spec": "handoff",
    "global-policy-layer-spec": "global_policy_layer",
    # Deprecated/removed
    "tool-contracts": None,
    "intent-*": None,
    "intent-modules-spec": None,
    "intent-check-balance": None,
    # Intent modules — old spec IDs → new unique spec IDs
    "booking-create": "intent-booking-create",
    "booking-reschedule": "intent-booking-reschedule",
    "booking-cancel": "intent-booking-cancel",
    # Shared modules (old prefix pattern)
    "shared-confirmation-step": "confirmation-step",
    "shared-handoff-necessity-check": "handoff-necessity-check",
    "shared-handoff-packet-builder": "handoff-packet-builder",
    "shared-intent-switch-detection": "intent-switch-detection",
    "shared-response-rendering-rules": "response-rendering-rules",
    "shared-booking-parameter-completeness-check": "booking-parameter-completeness-check",
    "shared-branch-normalization": "branch-normalization",
    "shared-client-identification": "client-identification",
    "shared-date-normalization": "date-normalization",
    "shared-service-normalization": "service-normalization",
    "shared-master-normalization": "master-normalization",
    "shared-slot-search-request-builder": "slot-search-request-builder",
    "shared-slot-candidate-prioritization": "slot-candidate-prioritization",
    "shared-slot-offer-formatting": "slot-offer-formatting",
    "shared-time-preference-extraction": "time-preference-extraction",
    "shared-loyalty-balance-check": "loyalty-balance-check",
    "shared-loyalty-registration-check": "loyalty-registration-check",
    "shared-loyalty-source-conflict-handling": "loyalty-source-conflict-handling",
    "shared-promo-applicability-check": "promo-applicability-check",
    "shared-welcome-eligibility-check": "welcome-eligibility-check",
    "shared-record-lookup-builder": "record-lookup-builder",
    "shared-record-disambiguation": "record-disambiguation",
    "shared-mixed-request-splitter": "mixed-request-splitter",
    "shared-service-bundle-interpretation": "service-bundle-interpretation",
    "shared-client-name-normalization": "client-name-normalization",
    "shared-no-slot-fallback-logic": "no-slot-fallback-logic",
    "shared-next-best-question-builder": "next-best-question-builder",
    "shared-error-and-uncertainty-handling": "error-and-uncertainty-handling",
}

# Package names → individual module IDs (for shared_module_usage expansion)
PACKAGE_TO_MODULES: Dict[str, List[str]] = {
    "normalization": [
        "shared.client_identification",
        "shared.client_name_normalization",
        "shared.service_normalization",
        "shared.service_bundle_interpretation",
        "shared.branch_normalization",
        "shared.master_normalization",
        "shared.date_normalization",
        "shared.time_preference_extraction",
        "shared.booking_parameter_completeness_check",
    ],
    "booking": [
        "shared.next_best_question_builder",
        "shared.slot_search_request_builder",
        "shared.slot_candidate_prioritization",
        "shared.slot_offer_formatting",
        "shared.no_slot_fallback_logic",
        "shared.confirmation_step",
    ],
    "records": [
        "shared.record_lookup_builder",
        "shared.record_disambiguation",
    ],
    "promo_loyalty": [
        "shared.welcome_eligibility_check",
        "shared.promo_applicability_check",
        "shared.loyalty_registration_check",
        "shared.loyalty_balance_check",
        "shared.loyalty_source_conflict_handling",
    ],
    "safety": [
        "shared.intent_switch_detection",
        "shared.mixed_request_splitter",
        "shared.handoff_necessity_check",
        "shared.handoff_packet_builder",
        "shared.error_and_uncertainty_handling",
    ],
    "response": [
        "shared.response_rendering_rules",
    ],
}


def build_known_specs(specs_dir: Path) -> Set[str]:
    """Build a set of all known spec IDs from the repository."""
    known = set()
    for f in sorted(specs_dir.rglob("*.yaml")):
        if "core_archive" in str(f) or f.name == "index.yaml":
            continue
        try:
            with open(f) as fh:
                spec = yaml.safe_load(fh)
            if spec and "id" in spec:
                known.add(spec["id"])
        except Exception:
            pass
    return known


def fix_related_specs(spec: dict, spec_id: str, dry_run: bool = False) -> Tuple[bool, List[str]]:
    """Fix related_specs references in metadata. Returns (changed, messages)."""
    changed = False
    messages: List[str] = []
    metadata = spec.get("metadata", {})
    if not isinstance(metadata, dict):
        return changed, messages

    related = metadata.get("related_specs", [])
    if not related:
        return changed, messages

    new_related = []
    for ref in related:
        if ref in RELATED_SPECS_FIX_MAP:
            fixed = RELATED_SPECS_FIX_MAP[ref]
            if fixed is None:
                msg = f"  {spec_id}: Removing related_spec '{ref}'"
                messages.append(msg)
                if not dry_run:
                    print(msg)
                changed = True
                continue
            if fixed != ref:
                msg = f"  {spec_id}: Fixing related_spec '{ref}' -> '{fixed}'"
                messages.append(msg)
                if not dry_run:
                    print(msg)
                changed = True
                new_related.append(fixed)
            else:
                new_related.append(ref)
        else:
            new_related.append(ref)

    if changed and not dry_run:
        spec["metadata"]["related_specs"] = new_related

    return changed, messages


def fix_shared_module_usage(spec: dict, spec_id: str, dry_run: bool = False) -> Tuple[bool, List[str]]:
    """Fix shared_module_usage references that point to package names."""
    changed = False
    messages: List[str] = []
    rc = get_rc(spec)
    if not isinstance(rc, dict):
        return changed, messages

    shared_usage = rc.get("shared_module_usage", [])
    if not shared_usage:
        return changed, messages

    new_usage = []
    for module in shared_usage:
        if isinstance(module, dict):
            mid = module.get("module_id", "")
            if mid in PACKAGE_TO_MODULES:
                msg = f"  {spec_id}: Expanding package ref '{mid}' -> individual modules"
                messages.append(msg)
                if not dry_run:
                    print(msg)
                changed = True
                for actual_mid in PACKAGE_TO_MODULES[mid]:
                    new_entry = dict(module)
                    new_entry["module_id"] = actual_mid
                    new_usage.append(new_entry)
            else:
                new_usage.append(module)
        else:
            if module in PACKAGE_TO_MODULES:
                msg = f"  {spec_id}: Expanding package ref '{module}' -> individual modules"
                messages.append(msg)
                if not dry_run:
                    print(msg)
                changed = True
                for actual_mid in PACKAGE_TO_MODULES[module]:
                    new_usage.append(actual_mid)
            else:
                new_usage.append(module)

    if changed and not dry_run:
        rc["shared_module_usage"] = new_usage

    return changed, messages


def check_unresolved_refs(specs_dir: Path) -> List[str]:
    """Check for related_specs entries that don't resolve to known spec IDs."""
    known = build_known_specs(specs_dir)
    issues: List[str] = []

    for f in sorted(specs_dir.rglob("*.yaml")):
        if "core_archive" in str(f) or f.name == "index.yaml":
            continue
        try:
            with open(f) as fh:
                spec = yaml.safe_load(fh)
        except Exception:
            continue
        if not spec or "id" not in spec:
            continue

        spec_id = spec["id"]
        metadata = spec.get("metadata", {})
        if not isinstance(metadata, dict):
            continue

        related = metadata.get("related_specs", [])
        for ref in related:
            # Skip refs that are in the fix_map (they'll be fixed)
            if ref in RELATED_SPECS_FIX_MAP:
                continue
            # Skip refs that are known spec IDs
            if ref in known:
                continue
            issues.append(f"  {f.name} ({spec_id}): UNRESOLVED ref '{ref}'")

    return issues


def fix_file(file_path: Path, dry_run: bool = False) -> bool:
    """Fix references in a single spec file. Returns True if changes were made."""
    with open(file_path) as f:
        spec = yaml.safe_load(f)

    if not spec or "id" not in spec:
        return False

    spec_id = spec["id"]
    changed = False

    # Skip archive specs
    if "core_archive" in str(file_path):
        return False

    # Fix related_specs
    rc_changed, rc_msgs = fix_related_specs(spec, spec_id, dry_run)
    if rc_changed:
        changed = True

    # Fix shared_module_usage
    smu_changed, smu_msgs = fix_shared_module_usage(spec, spec_id, dry_run)
    if smu_changed:
        changed = True

    if changed and not dry_run:
        with open(file_path, "w") as f:
            yaml.dump(spec, f, default_flow_style=False, sort_keys=False, allow_unicode=True)
        print(f"  ✅ Updated {file_path}")

    return changed


def main():
    parser = argparse.ArgumentParser(description="Fix cross-references in spec files")
    parser.add_argument("--dry-run", action="store_true", help="Show what would be fixed without writing")
    parser.add_argument("--check", action="store_true", help="Only check for unresolved references")
    args = parser.parse_args()

    repo_root = Path(__file__).resolve().parent
    specs_dir = repo_root / "specs"

    if not specs_dir.exists():
        print(f"❌ specs directory not found at {specs_dir}")
        sys.exit(1)

    if args.check:
        print("🔍 Checking for unresolved references...\n")
        issues = check_unresolved_refs(specs_dir)
        if issues:
            print(f"Found {len(issues)} unresolved reference(s):\n")
            for issue in issues:
                print(issue)
            print(f"\n❌ {len(issues)} unresolved reference(s) found")
            sys.exit(1)
        else:
            print("✅ All references resolve to known spec IDs")
            return

    mode = " (dry-run)" if args.dry_run else ""
    print(f"🔧 Fixing cross-references{mode}...\n")

    spec_files = list(specs_dir.rglob("*.yaml"))
    spec_files = [f for f in spec_files if f.name != "index.yaml"]

    fixed_count = 0
    for spec_file in sorted(spec_files):
        if fix_file(spec_file, dry_run=args.dry_run):
            fixed_count += 1

    if args.dry_run:
        print(f"\n📋 Would fix {fixed_count} files (dry-run, no changes written)")
    else:
        print(f"\n✅ Fixed {fixed_count} files")


if __name__ == "__main__":
    main()