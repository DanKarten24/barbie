#!/usr/bin/env python3
"""
KISS v2.1 Compact Runtime Packet Generator.
Генерирует минимальный набор файлов для runtime из активных spec-файлов.
"""

import yaml
import json
from pathlib import Path
from datetime import datetime, timezone
from typing import Dict, List, Set


def load_all_specs(specs_dir: Path) -> Dict[str, dict]:
    """Load all non-archive specs."""
    all_specs = {}
    spec_files = list(specs_dir.rglob("*.yaml"))
    spec_files = [f for f in spec_files if f.name != "index.yaml" and "core_archive" not in str(f)]

    for spec_file in spec_files:
        with open(spec_file) as f:
            spec = yaml.safe_load(f)
            if spec and "id" in spec:
                all_specs[spec["id"]] = {
                    "file": spec_file,
                    "spec": spec
                }
    return all_specs


def get_runtime_contract(spec: dict) -> dict:
    """Extract runtime contract from spec."""
    if "runtime_contract" in spec:
        return spec["runtime_contract"]
    return spec.get("spec", {})


def build_runtime_packet(repo_root: Path, output_dir: Path):
    """Build compact runtime packet."""
    specs_dir = repo_root / "specs"
    all_specs = load_all_specs(specs_dir)

    print(f"📦 Building compact runtime packet...")
    print(f"   Loaded {len(all_specs)} specs\n")

    # Core runtime contracts
    core_ids = [
        "state-schema", "event-schema", "global-policy-layer",
        "orchestrator-spec", "router", "handoff",
        "adapter-spec", "data-source-spec",
        "conversation-ux-layer-spec", "shared-modules-package-map"
    ]

    runtime = {
        "generated": datetime.now(timezone.utc).isoformat(),
        "core": {},
        "intent_modules": {},
        "shared_modules": {},
        "tools": {},
        "matrices": {},
        "policies": {},
        "state_contexts": [],
        "event_types": []
    }

    # Extract core contracts
    for cid in core_ids:
        if cid in all_specs:
            spec = all_specs[cid]["spec"]
            rc = get_runtime_contract(spec)
            prompt = spec.get("prompt_behavior", {})
            runtime["core"][cid] = {
                "module_id": rc.get("module_id", cid),
                "purpose": rc.get("purpose", {}),
                "error_codes": rc.get("error_codes", []),
                "prompt_rules": prompt.get("rules", []) if isinstance(prompt, dict) else []
            }

    # Extract intent module contracts
    for sid, data in all_specs.items():
        file_path = data["file"]
        if "modules/intent" not in str(file_path):
            continue
        spec = data["spec"]
        rc = get_runtime_contract(spec)
        runtime["intent_modules"][sid] = {
            "module_id": rc.get("module_id", sid),
            "purpose": rc.get("purpose", {}),
            "inputs": rc.get("inputs", {}),
            "outputs": rc.get("outputs", {}),
            "decision_rules": rc.get("decision_rules", []),
            "forbidden_actions": rc.get("forbidden_actions", []),
            "tool_usage": rc.get("tool_usage", []),
            "shared_module_usage": rc.get("shared_module_usage", []),
            "state_write": rc.get("state_write", {}),
            "error_codes": rc.get("error_codes", []),
            "blocking_rules": rc.get("blocking_rules", []),
            "prompt_rules": spec.get("prompt_behavior", {}).get("rules", []) if isinstance(spec.get("prompt_behavior"), dict) else []
        }

    # Extract shared module contracts
    for sid, data in all_specs.items():
        file_path = data["file"]
        if "modules/shared" not in str(file_path):
            continue
        spec = data["spec"]
        rc = get_runtime_contract(spec)
        runtime["shared_modules"][sid] = {
            "module_id": rc.get("module_id", sid),
            "package_name": rc.get("package_name", ""),
            "runtime_function": rc.get("runtime_function", ""),
            "purpose": rc.get("purpose", {}),
            "inputs": rc.get("inputs", {}),
            "outputs": rc.get("outputs", {}),
            "error_codes": rc.get("error_codes", []),
            "prompt_rules": spec.get("prompt_behavior", {}).get("rules", []) if isinstance(spec.get("prompt_behavior"), dict) else []
        }

    # Extract tool contracts
    for sid, data in all_specs.items():
        file_path = data["file"]
        if "tools/" not in str(file_path):
            continue
        spec = data["spec"]
        rc = get_runtime_contract(spec)
        runtime["tools"][sid] = {
            "module_id": rc.get("module_id", sid),
            "purpose": rc.get("purpose", {}),
            "operation_type": rc.get("operation_type", ""),
            "inputs": rc.get("inputs", {}),
            "outputs": rc.get("outputs", {}),
            "execution": rc.get("execution", {}),
            "error_codes": rc.get("error_codes", []),
            "prompt_rules": spec.get("prompt_behavior", {}).get("rules", []) if isinstance(spec.get("prompt_behavior"), dict) else []
        }

    # Extract matrices
    for sid, data in all_specs.items():
        file_path = data["file"]
        if "matrices/" not in str(file_path):
            continue
        spec = data["spec"]
        rc = get_runtime_contract(spec)
        runtime["matrices"][sid] = {
            "purpose": rc.get("purpose", {}),
            "rules": rc.get("rules", rc.get("transition_rules", []))
        }

    # Extract policies
    for sid, data in all_specs.items():
        spec = data["spec"]
        if spec.get("id") == "global-policy-layer":
            rc = get_runtime_contract(spec)
            runtime["policies"] = {
                "application_order": rc.get("policy_application_order", {}),
                "groups": rc.get("policy_groups", [])
            }

    # Collect state contexts
    state_spec = all_specs.get("state-schema", {})
    if state_spec:
        rc = get_runtime_contract(state_spec.get("spec", {}))
        runtime["state_contexts"] = rc.get("contexts", [])

    # Collect event types
    event_spec = all_specs.get("event-schema", {})
    if event_spec:
        rc = get_runtime_contract(event_spec.get("spec", {}))
        runtime["event_types"] = rc.get("required_mvp_events", [])

    # Write output
    output_dir.mkdir(parents=True, exist_ok=True)
    output_file = output_dir / "runtime_packet.json"

    with open(output_file, "w") as f:
        json.dump(runtime, f, indent=2, ensure_ascii=False)

    # Print summary
    print(f"✅ Runtime packet written to {output_file}")
    print(f"\n📊 Runtime surface:")
    print(f"   Core contracts:     {len(runtime['core'])}")
    print(f"   Intent modules:     {len(runtime['intent_modules'])}")
    print(f"   Shared modules:     {len(runtime['shared_modules'])}")
    print(f"   Tools:              {len(runtime['tools'])}")
    print(f"   Matrices:           {len(runtime['matrices'])}")
    print(f"   Policy groups:      {len(runtime['policies'].get('groups', []))}")
    print(f"   State contexts:     {len(runtime['state_contexts'])}")
    print(f"   Event types:        {len(runtime['event_types'])}")

    total_size = len(json.dumps(runtime, ensure_ascii=False))
    print(f"\n📏 Runtime packet size: {total_size} bytes ({total_size/1024:.1f} KB)")


def main():
    repo_root = Path(__file__).parent.parent
    output_dir = repo_root / "runtime"
    build_runtime_packet(repo_root, output_dir)


if __name__ == "__main__":
    main()
