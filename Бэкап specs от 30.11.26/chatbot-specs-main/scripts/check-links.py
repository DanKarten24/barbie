#!/usr/bin/env python3
"""
KISS v2.1 Link Checker — проверяет все cross-references между specs.
Поддерживает как старый spec-формат, так и новый runtime_contract-формат.
"""

import yaml
from pathlib import Path
from collections import defaultdict


def get_content(spec: dict) -> dict:
    """Get effective content — runtime_contract or spec wrapper."""
    if "runtime_contract" in spec:
        return spec
    return spec.get("spec", {})


def get_rc(spec: dict) -> dict:
    """Get runtime_contract if present."""
    content = get_content(spec)
    if "runtime_contract" in content:
        return content["runtime_contract"]
    return content


def check_links(repo_root: Path):
    """Check all links between specifications."""
    specs_dir = repo_root / "specs"

    # Load all specs
    all_specs = {}
    spec_files = list(specs_dir.rglob("*.yaml"))
    spec_files = [f for f in spec_files if f.name != "index.yaml"]

    for spec_file in spec_files:
        with open(spec_file) as f:
            spec = yaml.safe_load(f)
            if spec and "id" in spec:
                all_specs[spec["id"]] = {
                    "file": spec_file,
                    "spec": spec
                }

    print(f"📚 Loaded {len(all_specs)} specifications\n")

    # Known non-spec references (package names, adapter IDs, etc.)
    known_packages = {"normalization", "booking", "records", "promo_loyalty", "safety", "response"}
    known_adapters = {"yclients_adapter", "samosale_adapter", "umnico_adapter"}
    known_non_specs = known_packages | known_adapters

    # Check references
    broken_links = []
    dependency_graph = defaultdict(set)

    for spec_id, data in all_specs.items():
        spec = data["spec"]
        content = get_content(spec)
        rc = get_rc(spec)
        file_path = data["file"]

        # Skip archive specs
        if "core_archive" in str(file_path):
            continue

        # Collect all references
        refs = []

        # Related specs from metadata
        refs.extend(spec.get("metadata", {}).get("related_specs", []))

        # Tool usage
        tool_usage = rc.get("tool_usage", [])
        for tool in tool_usage:
            if isinstance(tool, dict):
                refs.append(tool.get("tool_id", tool.get("id", "")))
            else:
                refs.append(tool)

        # Required tools (KISS v2.1 canonical field)
        required_tools = rc.get("required_tools", [])
        for tool in required_tools:
            if isinstance(tool, dict):
                refs.append(tool.get("tool_id", tool.get("id", "")))
            else:
                # Strip conditional suffix, e.g. "client-lookup-by-phone if welcome verification is required"
                refs.append(tool.split(" if ")[0].strip() if isinstance(tool, str) else tool)

        # Shared module usage
        shared_usage = rc.get("shared_module_usage", [])
        for module in shared_usage:
            if isinstance(module, dict):
                refs.append(module.get("module_id", module.get("id", "")))
            else:
                refs.append(module)

        # Runtime packages (intent modules reference package names)
        runtime_packages = rc.get("runtime_packages", [])
        for pkg in runtime_packages:
            if isinstance(pkg, dict):
                refs.append(pkg.get("package_name", ""))
            else:
                refs.append(pkg)

        # Adapter integration
        adapter = rc.get("adapter_integration", {})
        if isinstance(adapter, dict):
            refs.append(adapter.get("adapter_id", ""))

        # Execution adapter
        execution = rc.get("execution", {})
        refs.append(execution.get("adapter_id", ""))

        # Provider adapter_used (tool specs)
        provider = rc.get("provider", {})
        if isinstance(provider, dict):
            refs.append(provider.get("adapter_used", ""))

        # Check each reference
        for ref_id in refs:
            if ref_id and ref_id not in known_non_specs:
                dependency_graph[spec_id].add(ref_id)

                if ref_id not in all_specs:
                    broken_links.append({
                        "from": spec_id,
                        "to": ref_id,
                        "file": file_path
                    })

    # Report broken links
    if broken_links:
        print(f"❌ Found {len(broken_links)} broken link(s):\n")
        for link in broken_links:
            print(f"  {link['from']} → {link['to']}")
            print(f"    in {link['file']}\n")
    else:
        print("✅ No broken links found\n")

    # Show dependency graph
    print("📊 Dependency graph:\n")
    for spec_id in sorted(dependency_graph.keys()):
        deps = dependency_graph[spec_id]
        if deps:
            print(f"  {spec_id}")
            for dep in sorted(deps):
                status = "✓" if dep in all_specs else "✗"
                print(f"    {status} → {dep}")
            print()

    return len(broken_links) == 0


def main():
    repo_root = Path(__file__).parent.parent
    success = check_links(repo_root)
    exit(0 if success else 1)


if __name__ == "__main__":
    main()
