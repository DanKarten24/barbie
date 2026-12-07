#!/usr/bin/env python3
"""
KISS v2.1 Validator — проверяет все specs на соответствие KISS-формату.
Поддерживает как старый spec-формат, так и новый runtime_contract-формат.
"""

import json
import re
import sys
from pathlib import Path
from typing import Dict, List, Set

import jsonschema
import yaml


def is_archive(file_path: Path) -> bool:
    """Check if a file is in the archive directory."""
    return "core_archive" in str(file_path)


class KissValidator:
    def __init__(self, repo_root: Path):
        self.repo_root = repo_root
        self.schemas_dir = repo_root / "schemas"
        self.specs_dir = repo_root / "specs"
        self.errors: List[str] = []
        self.warnings: List[str] = []

        # Load schemas
        self.base_schema = self._load_json(self.schemas_dir / "spec-schema.json")
        self.module_schema = self._load_json(self.schemas_dir / "module-schema.json")
        self.tool_schema = self._load_json(self.schemas_dir / "tool-schema.json")

    def _load_json(self, path: Path) -> dict:
        with open(path) as f:
            return json.load(f)

    def _load_yaml(self, path: Path) -> dict:
        with open(path) as f:
            return yaml.safe_load(f)

    def _get_content(self, spec: dict) -> dict:
        """Get the effective content — runtime_contract or spec wrapper."""
        if "runtime_contract" in spec:
            return spec
        return spec.get("spec", {})

    def _get_rc(self, spec: dict) -> dict:
        """Get runtime_contract if present.
        
        For KISS v2.1 format: runtime_contract is at top level.
        For legacy wrapper format: spec.runtime_contract (nested).
        """
        if "runtime_contract" in spec:
            return spec["runtime_contract"]
        legacy_spec = spec.get("spec", {})
        if isinstance(legacy_spec, dict) and "runtime_contract" in legacy_spec:
            return legacy_spec["runtime_contract"]
        return legacy_spec

    @staticmethod
    def _runtime_version_at_least(actual: str, minimum: str) -> bool:
        """Return True when a vN runtime/tool generation satisfies a historical baseline."""
        actual_match = re.fullmatch(r"v(\d+)", str(actual or ""))
        minimum_match = re.fullmatch(r"v(\d+)", str(minimum or ""))
        if not actual_match or not minimum_match:
            return False
        return int(actual_match.group(1)) >= int(minimum_match.group(1))

    def _get_required_adapter_boundary_correlation_fields(self) -> set:
        return {
            "tenant_id",
            "conversation_id",
            "trace_id",
            "tool_call_id",
            "external_request_id",
            "external_response_id",
            "raw_response_ref",
        }

    def validate_all(self) -> bool:
        """Validate all specs in repository."""
        print("🔍 KISS v2.1 Validation...\n")

        spec_files = list(self.specs_dir.rglob("*.yaml"))
        spec_files = [f for f in spec_files if f.name != "index.yaml"]

        print(f"Found {len(spec_files)} specification files\n")

        all_specs: Dict[str, dict] = {}
        all_ids: Set[str] = set()

        for spec_file in spec_files:
            spec = self._load_yaml(spec_file)
            if not spec:
                self.errors.append(f"{spec_file}: Empty or invalid YAML")
                continue

            # Skip archive specs for duplicate ID check
            if "core_archive" in str(spec_file):
                continue

            spec_id = spec.get("id", "unknown")
            if spec_id in all_ids:
                self.errors.append(f"Duplicate ID '{spec_id}' in {spec_file}")
            all_ids.add(spec_id)
            all_specs[spec_id] = {"file": spec_file, "spec": spec}

            self._validate_spec_file(spec_file, spec)

        # Cross-reference validation
        self._validate_cross_references(all_specs)

        # Version consistency
        self._validate_version_consistency(all_specs)

        # Deprecated entity check
        self._validate_deprecated_entities(all_specs)

        # PR-2 State and routing semantic checks
        self._validate_pr2_state_routing_contract(all_specs)

        # PR-3 Write action safety semantic checks
        self._validate_pr3_write_action_safety_contract(all_specs)

        # PR-4 Handoff and failure-mode semantic checks
        self._validate_pr4_handoff_failure_modes_contract(all_specs)

        # PR-5 Booking intent alignment semantic checks
        self._validate_pr5_booking_intent_alignment_contract(all_specs)

        # PR-6 Tool and adapter boundary semantic checks
        self._validate_pr6_tool_adapter_boundary_contract(all_specs)

        # PR-7 Write tool final alignment semantic checks
        self._validate_pr7_write_tools_final_alignment_contract(all_specs)

        # Print results
        self._print_results()
        return len(self.errors) == 0

    def _validate_spec_file(self, file_path: Path, spec: dict):
        """Validate single spec file."""
        spec_id = spec.get("id", "unknown")
        spec_type = spec.get("type", "unknown")

        # 1. Schema validation
        schema = self.base_schema
        if spec_type == "tool":
            schema = self.tool_schema
        elif spec_type in ("intent-module", "shared-module"):
            schema = self.module_schema

        try:
            jsonschema.validate(spec, schema)
        except jsonschema.ValidationError as e:
            self.errors.append(f"{file_path}: Schema validation failed: {e.message}")
            return

        # 2. Version format
        version = spec.get("version", "")
        if not re.match(r'^\d+\.\d+\.\d+', version):
            self.errors.append(f"{spec_id}: Invalid version format: {version}")

        # 3. ID must not contain version
        if re.search(r'v\d+\.\d+', spec_id.lower()):
            self.warnings.append(f"{spec_id}: ID should not contain version numbers")

        # 4. KISS v2.1 structure check
        has_rc = "runtime_contract" in spec
        has_spec = "spec" in spec

        # Reject legacy spec.runtime_contract wrapper for active (non-archive) specs
        if has_spec and not is_archive(file_path):
            inner = spec.get("spec", {})
            if isinstance(inner, dict) and "runtime_contract" in inner:
                self.errors.append(f"{spec_id}: Active spec uses legacy spec.runtime_contract wrapper. Must use top-level runtime_contract.")

        if has_rc:
            rc = spec["runtime_contract"]
            # Check module_id presence — only for module-type specs
            if spec_type in ("intent-module", "shared-module") and "module_id" not in rc:
                self.errors.append(f"{spec_id}: runtime_contract missing module_id")

            # Check tool_id presence for tools
            if spec_type == "tool" and "tool_id" not in rc:
                self.errors.append(f"{spec_id}: runtime_contract missing tool_id")

            # Check error_codes format
            error_codes = rc.get("error_codes", [])
            for ec in error_codes:
                if not isinstance(ec, str):
                    self.errors.append(f"{spec_id}: error_codes must be strings, got {type(ec).__name__}")

        # 5. Status validity
        status = spec.get("status")
        if status == "deprecated":
            # Check if there's a replacement reference
            content = self._get_content(spec)
            if "replacement" not in content and "replacement" not in spec.get("metadata", {}):
                self.warnings.append(f"{spec_id}: Deprecated spec should specify replacement")

        # 6. Type-specific validation
        self._validate_type_specific(spec_id, spec_type, spec)

    def _validate_type_specific(self, spec_id: str, spec_type: str, spec: dict):
        """Type-specific validation."""
        rc = self._get_rc(spec)

        if spec_type == "tool":
            op_type = rc.get("operation_type")
            if op_type == "write":
                execution = rc.get("execution", {})
                if not execution.get("confirmation_required"):
                    self.errors.append(f"{spec_id}: Write tool must have confirmation_required = true")
                idempotency = execution.get("idempotency", {})
                if not idempotency.get("required"):
                    self.errors.append(f"{spec_id}: Write tool must have idempotency.required = true")
                retry_policy = execution.get("retry_policy", {})
                if retry_policy.get("max_attempts") not in (0, "0"):
                    self.errors.append(f"{spec_id}: Write tool must not auto-retry before verification")
                statuses = rc.get("outputs", {}).get("statuses", [])
                if "unknown_result" not in statuses:
                    self.errors.append(f"{spec_id}: Write tool outputs.statuses must include unknown_result")

        elif spec_type == "shared-module":
            if "package_name" not in rc:
                self.warnings.append(f"{spec_id}: Shared module should specify package_name")
            if "runtime_function" not in rc:
                self.warnings.append(f"{spec_id}: Shared module should specify runtime_function")

    def _validate_cross_references(self, all_specs: Dict[str, dict]):
        """Validate references between specs."""
        print("🔗 Validating cross-references...")

        # Build ID map: spec_id -> file
        id_map = {sid: data["file"] for sid, data in all_specs.items()}

        # Known package names (not spec IDs)
        known_packages = {"normalization", "booking", "records", "promo_loyalty", "safety", "response"}

        # Known adapter IDs (from adapter.yaml)
        known_adapters = {"yclients_adapter", "samosale_adapter", "umnico_adapter"}

        for spec_id, data in all_specs.items():
            spec = data["spec"]
            rc = self._get_rc(spec)
            file_path = data["file"]

            # Skip archive specs
            if "core_archive" in str(file_path):
                continue

            # Check related_specs in metadata
            related = spec.get("metadata", {}).get("related_specs", [])
            for ref_id in related:
                if ref_id not in id_map:
                    self.errors.append(f"{spec_id} (in {file_path.name}): References non-existent spec '{ref_id}'")

            # Check tool_usage references
            tool_usage = rc.get("tool_usage", [])
            for tool in tool_usage:
                if isinstance(tool, dict):
                    tid = tool.get("tool_id", tool.get("id", ""))
                else:
                    tid = tool
                # Strip conditional suffix (e.g., "client-lookup-by-phone if welcome verification is required")
                tid_clean = tid.split(" if ")[0].strip() if tid else tid
                if tid_clean and tid_clean not in id_map:
                    self.errors.append(f"{spec_id} (in {file_path.name}): References non-existent tool '{tid_clean}'")

            # Check required_tools references (KISS v2.1 canonical field)
            required_tools = rc.get("required_tools", [])
            for tool in required_tools:
                if isinstance(tool, dict):
                    tid = tool.get("tool_id", tool.get("id", ""))
                else:
                    tid = tool
                tid_clean = tid.split(" if ")[0].strip() if tid else tid
                if tid_clean and tid_clean not in id_map:
                    self.errors.append(
                        f"{spec_id} (in {file_path.name}): required_tools references non-existent tool '{tid_clean}'"
                    )

            # Check shared_module_usage references
            shared_usage = rc.get("shared_module_usage", [])
            for module in shared_usage:
                if isinstance(module, dict):
                    mid = module.get("module_id", module.get("id", ""))
                else:
                    mid = module
                if mid and mid not in id_map and mid not in known_packages:
                    self.errors.append(f"{spec_id} (in {file_path.name}): References non-existent shared module '{mid}'")

            # Check runtime_packages against allowed package names
            runtime_packages = rc.get("runtime_packages", [])
            for package in runtime_packages:
                if isinstance(package, dict):
                    package_name = package.get("package_name", package.get("id", ""))
                else:
                    package_name = package
                package_name_clean = package_name.split(" if ")[0].strip() if package_name else package_name
                if package_name_clean and package_name_clean not in known_packages:
                    self.errors.append(
                        f"{spec_id} (in {file_path.name}): runtime_packages references unknown package '{package_name_clean}'"
                    )

            # Check adapter references
            adapter = rc.get("adapter_integration", {})
            if isinstance(adapter, dict):
                aid = adapter.get("adapter_id", "")
                if aid and aid not in id_map and aid not in known_adapters:
                    self.errors.append(f"{spec_id} (in {file_path.name}): References non-existent adapter '{aid}'")

            # Check execution adapter_id
            execution = rc.get("execution", {})
            eid = execution.get("adapter_id", "")
            if eid and eid not in id_map and eid not in known_adapters:
                self.errors.append(f"{spec_id} (in {file_path.name}): References non-existent adapter '{eid}'")

    def _validate_version_consistency(self, all_specs: Dict[str, dict]):
        """Check version consistency across specs."""
        print("📋 Checking version consistency...")
        versions = {}
        for spec_id, data in all_specs.items():
            spec = data["spec"]
            version = spec.get("version", "unknown")
            if version not in versions:
                versions[version] = []
            versions[version].append(spec_id)

        # Report version diversity
        if len(versions) > 5:
            self.warnings.append(f"High version diversity: {len(versions)} different versions across {len(all_specs)} specs")

    def _validate_deprecated_entities(self, all_specs: Dict[str, dict]):
        """Check that deprecated entities are not referenced by active specs."""
        print("🚫 Checking deprecated entity references...")
        deprecated_ids = {
            sid for sid, data in all_specs.items()
            if data["spec"].get("status") == "deprecated"
        }

        for spec_id, data in all_specs.items():
            spec = data["spec"]
            if spec.get("status") == "deprecated":
                continue
            file_path = data["file"]
            if "core_archive" in str(file_path):
                continue

            # Check related_specs
            related = spec.get("metadata", {}).get("related_specs", [])
            for ref_id in related:
                if ref_id in deprecated_ids:
                    self.warnings.append(f"{spec_id} (in {file_path.name}): References deprecated spec '{ref_id}'")

    def _validate_pr2_state_routing_contract(self, all_specs: Dict[str, dict]):
        """Minimal PR-2 semantic checks for executable State and Router fields.

        This check validates only executable state paths:
        - state_write.fields
        - routing_mapping.state_patch_projection values
        - state_patch_template values if present later

        It must not scan policy text, validation descriptions, notes or forbidden_paths,
        because those sections legitimately mention forbidden names as constraints.
        """
        print("🧭 Checking PR-2 state and routing contract...")

        state = all_specs.get("state-schema", {}).get("spec", {})
        state_rc = self._get_rc(state) if state else {}
        field_catalog = state_rc.get("field_catalog", {})
        forbidden_contexts = set(state_rc.get("forbidden_contexts", []))
        allowed_contexts = set(field_catalog.keys())

        if not field_catalog:
            self.errors.append("state-schema: field_catalog is required for PR-2")
            return

        def allowed_fields(context_name: str) -> Set[str]:
            context_spec = field_catalog.get(context_name, {})
            return set(context_spec.get("required_fields", [])) | set(context_spec.get("optional_fields", []))

        def normalize_state_path(path: str) -> str:
            return str(path).strip().strip('"').strip("'")

        def looks_like_state_path(path: str) -> bool:
            if not isinstance(path, str) or "." not in path:
                return False
            context_name = path.split(".", 1)[0]
            return context_name in allowed_contexts or context_name in forbidden_contexts

        def validate_state_path(spec_id: str, path: str):
            path = normalize_state_path(path)
            if not looks_like_state_path(path):
                return

            context_name, field_name = path.split(".", 1)
            field_name = field_name.replace(".*", "")

            if context_name in forbidden_contexts:
                self.errors.append(
                    f"{spec_id}: uses forbidden State context '{context_name}' in executable state path '{path}'"
                )
                return

            if context_name not in field_catalog:
                self.errors.append(
                    f"{spec_id}: executable state path '{path}' uses unknown context '{context_name}'"
                )
                return

            if context_name == "task_context" and field_name == "previous_intent":
                self.errors.append(f"{spec_id}: uses task_context.previous_intent; use task_context.paused_intent")
                return

            if field_name and field_name not in allowed_fields(context_name):
                self.errors.append(
                    f"{spec_id}: executable state path '{path}' is absent from state-schema.field_catalog"
                )

        def collect_state_patch_template_paths(value):
            paths = []
            if isinstance(value, dict):
                for key, item in value.items():
                    if key in ("target_context", "field") and isinstance(item, str):
                        continue
                    paths.extend(collect_state_patch_template_paths(item))
            elif isinstance(value, list):
                for item in value:
                    paths.extend(collect_state_patch_template_paths(item))
            elif isinstance(value, str) and looks_like_state_path(value):
                paths.append(value)
            return paths

        if "task_context" not in field_catalog:
            self.errors.append("state-schema: field_catalog missing task_context")
        else:
            task_fields = allowed_fields("task_context")
            if "paused_intent" not in task_fields:
                self.errors.append("state-schema: task_context.paused_intent is required for PR-2")
            if "previous_intent" in task_fields:
                self.errors.append("state-schema: task_context.previous_intent is forbidden; use paused_intent")

        if "welcome_context" not in forbidden_contexts or "promo_context" not in forbidden_contexts:
            self.errors.append("state-schema: welcome_context and promo_context must be listed as forbidden_contexts")

        for spec_id, data in all_specs.items():
            rc = self._get_rc(data["spec"])

            state_write = rc.get("state_write", {})
            if isinstance(state_write, dict):
                for path in state_write.get("fields", []):
                    validate_state_path(spec_id, path)

            routing_mapping = rc.get("routing_mapping", {})
            if isinstance(routing_mapping, dict):
                projection = routing_mapping.get("state_patch_projection", {})
                if isinstance(projection, dict):
                    for path in projection.values():
                        validate_state_path(spec_id, path)

            for path in collect_state_patch_template_paths(rc.get("state_patch_template", {})):
                validate_state_path(spec_id, path)

        router = all_specs.get("router", {}).get("spec", {})
        router_rc = self._get_rc(router) if router else {}
        routing_enum = router_rc.get("outputs", {}).get("required", {}).get("routing_decision", {}).get("enum", [])
        if "return_to_paused_intent" not in routing_enum:
            self.errors.append("router: routing_decision enum must include return_to_paused_intent")
        if "return_to_previous_intent" in routing_enum:
            self.errors.append("router: routing_decision enum must not include return_to_previous_intent")

    def _validate_pr3_write_action_safety_contract(self, all_specs: Dict[str, dict]):
        """PR-3 semantic checks for high-risk write tools."""
        print("🔐 Checking PR-3 write action safety contract...")

        write_tool_ids = {"booking-create", "booking-reschedule", "booking-cancel"}
        required_policy_groups = {
            "POLICY_WRITE_ACTION_CONFIRMATION",
            "POLICY_WRITE_ACTION_IDEMPOTENCY",
            "POLICY_WRITE_ACTION_VERIFY_UNKNOWN_RESULT",
            "POLICY_CONTROLLED_HANDOFF_REQUIRED",
        }
        required_write_errors = {
            "WRITE_CONFIRMATION_REQUIRED",
            "WRITE_IDEMPOTENCY_REQUIRED",
            "WRITE_TIMEOUT_UNKNOWN_RESULT",
            "WRITE_CONFIRMATION_FINGERPRINT_MISMATCH",
            "WRITE_CONFIRMATION_EXPIRED",
            "WRITE_IDEMPOTENCY_SCOPE_INVALID",
        }

        for tool_id in write_tool_ids:
            spec = all_specs.get(tool_id, {}).get("spec")
            if not spec:
                self.errors.append(f"PR-3: missing write tool spec '{tool_id}'")
                continue
            rc = self._get_rc(spec)
            inputs = rc.get("inputs", {})
            required_inputs = set(inputs.get("required", {}).keys())
            optional_inputs = set(inputs.get("optional", {}).keys())
            execution = rc.get("execution", {})
            safety = rc.get("safety", {})
            outputs = rc.get("outputs", {})
            raw_errors = rc.get("error_codes", {})
            error_codes = set(raw_errors.keys()) if isinstance(raw_errors, dict) else set(raw_errors)

            if rc.get("operation_type") != "write" or rc.get("access_mode") != "write":
                self.errors.append(f"{tool_id}: PR-3 write tool must have operation_type=write and access_mode=write")
            for field in {"confirmation_token", "confirmation_action_fingerprint", "confirmation_state_version", "idempotency_key", "idempotency_scope"}:
                if field not in required_inputs:
                    self.errors.append(f"{tool_id}: required input '{field}' is missing")
            for forbidden in {"welcome_context", "promo_context"}:
                if forbidden in optional_inputs:
                    self.errors.append(f"{tool_id}: optional input '{forbidden}' is forbidden; use booking_context canonical fields")
            if not execution.get("confirmation_required"):
                self.errors.append(f"{tool_id}: confirmation_required must be true")
            if not execution.get("idempotency", {}).get("required"):
                self.errors.append(f"{tool_id}: idempotency.required must be true")
            if not execution.get("write_safety", {}).get("unknown_result_verification", {}).get("required"):
                self.errors.append(f"{tool_id}: write_safety.unknown_result_verification.required must be true")
            for status in {"success", "conflict", "unknown_result", "failed"}:
                if status not in set(outputs.get("statuses", [])):
                    self.errors.append(f"{tool_id}: output status '{status}' is required")
            missing_policies = required_policy_groups - set(safety.get("applied_policy_groups", []))
            if missing_policies:
                self.errors.append(f"{tool_id}: missing policy groups {sorted(missing_policies)}")
            missing_errors = required_write_errors - error_codes
            if missing_errors:
                self.errors.append(f"{tool_id}: missing write safety error codes {sorted(missing_errors)}")

        confirmation = all_specs.get("confirmation-step", {}).get("spec", {})
        confirmation_rc = self._get_rc(confirmation) if confirmation else {}
        confirmation_outputs = set(confirmation_rc.get("outputs", []))
        for field in {"confirmation_token_hash", "confirmation_action_fingerprint", "confirmation_state_version", "confirmation_expires_at"}:
            if field not in confirmation_outputs:
                self.errors.append(f"confirmation-step: output '{field}' is required for PR-3")

    def _validate_pr4_handoff_failure_modes_contract(self, all_specs: Dict[str, dict]):
        """PR-4 semantic checks for controlled handoff and failure modes."""
        print("🧯 Checking PR-4 handoff and failure modes contract...")

        handoff = all_specs.get("handoff", {}).get("spec", {})
        handoff_rc = self._get_rc(handoff) if handoff else {}
        reason_codes = set(handoff_rc.get("reason_codes", []))
        required_reasons = {
            "complaint", "redo_or_quality_issue", "refund_request", "legal_threat", "urgent_health",
            "critical_tool_failure", "unknown_write_result", "source_conflict", "loyalty_conflict",
            "welcome_eligibility_conflict", "client_requested_human", "repeated_uncertainty", "human_takeover",
        }
        missing_reasons = required_reasons - reason_codes
        if missing_reasons:
            self.errors.append(f"handoff: missing PR-4 reason_codes {sorted(missing_reasons)}")

        packet = handoff_rc.get("handoff_packet", {})
        optional_packet_fields = set(packet.get("optional_fields", []))
        for forbidden in {"welcome_context", "promo_context"}:
            if forbidden in optional_packet_fields:
                self.errors.append(f"handoff: packet optional field '{forbidden}' is forbidden; use canonical booking_context fields")

        event_schema = all_specs.get("event-schema", {}).get("spec", {})
        event_rc = self._get_rc(event_schema) if event_schema else {}
        events = set(event_rc.get("required_mvp_events", []))
        for event_name in {"handoff_created", "handoff_packet_created", "handoff_sent_to_operator", "handoff_failed", "human_takeover_started"}:
            if event_name not in events:
                self.errors.append(f"event-schema: required handoff event '{event_name}' is missing")

        state = all_specs.get("state-schema", {}).get("spec", {})
        state_rc = self._get_rc(state) if state else {}
        handoff_context = state_rc.get("field_catalog", {}).get("handoff_context", {})
        handoff_fields = set(handoff_context.get("required_fields", [])) | set(handoff_context.get("optional_fields", []))
        for field in {"handoff_packet_status", "handoff_queue_status", "handoff_failure_code", "automation_stop_reason", "last_safe_automation_step"}:
            if field not in handoff_fields:
                self.errors.append(f"state-schema: handoff_context.{field} is required for PR-4")

        orchestrator = all_specs.get("orchestrator-spec", {}).get("spec", {})
        orchestrator_rc = self._get_rc(orchestrator) if orchestrator else {}
        handoff_policy = orchestrator_rc.get("handoff_policy", {})
        if not self._runtime_version_at_least(orchestrator_rc.get("module_version"), "v4"):
            self.errors.append("orchestrator-spec: module_version must be v4 or later for PR-4 baseline compatibility")
        if not handoff_policy:
            self.errors.append("orchestrator-spec: handoff_policy is required for PR-4")
        elif "hard_stop_rule" not in handoff_policy:
            self.errors.append("orchestrator-spec: handoff_policy.hard_stop_rule is required for PR-4")

        if not self._runtime_version_at_least(state_rc.get("module_version"), "v4"):
            self.errors.append("state-schema: module_version must be v4 or later for PR-4 baseline compatibility")

        required_shared_module_versions = {
            "handoff-necessity-check": "v2",
            "handoff-packet-builder": "v2",
            "error-and-uncertainty-handling": "v2",
        }
        for shared_id in {"handoff-necessity-check", "handoff-packet-builder", "error-and-uncertainty-handling"}:
            spec = all_specs.get(shared_id, {}).get("spec", {})
            if not spec:
                self.errors.append(f"PR-4: missing shared module '{shared_id}'")
                continue
            if spec.get("status") != "review":
                self.errors.append(f"{shared_id}: status must be review for PR-4")
            rc = self._get_rc(spec)
            if not rc.get("module_version"):
                self.errors.append(f"{shared_id}: module_version is required")
            elif not self._runtime_version_at_least(rc.get("module_version"), required_shared_module_versions[shared_id]):
                self.errors.append(f"{shared_id}: module_version must be {required_shared_module_versions[shared_id]} or later for PR-4 baseline compatibility")

    def _validate_pr5_booking_intent_alignment_contract(self, all_specs: Dict[str, dict]):
        """PR-5 semantic checks for booking intent modules aligned with PR-2, PR-3 and PR-4."""
        print("📅 Checking PR-5 booking intent alignment contract...")

        booking_intents = {
            "intent-booking-create": "intent_booking_create",
            "intent-booking-reschedule": "intent_booking_reschedule",
            "intent-booking-cancel": "intent_booking_cancel",
        }
        required_policy_groups = {
            "POLICY_WRITE_ACTION_CONFIRMATION",
            "POLICY_WRITE_ACTION_IDEMPOTENCY",
            "POLICY_WRITE_ACTION_VERIFY_UNKNOWN_RESULT",
            "POLICY_CONTROLLED_HANDOFF_REQUIRED",
        }
        required_state_write_fields = {
            "booking_context.confirmation_status",
            "booking_context.confirmation_token_hash",
            "booking_context.confirmation_action_fingerprint",
            "booking_context.confirmation_state_version",
            "booking_context.idempotency_key_hash",
            "booking_context.idempotency_scope",
            "booking_context.write_action_status",
            "booking_context.write_result_status",
            "booking_context.write_verification_status",
        }
        required_errors = {
            "CONFIRMATION_REQUIRED",
            "IDEMPOTENCY_KEY_MISSING",
            "CONFIRMATION_FINGERPRINT_MISMATCH",
            "CONFIRMATION_EXPIRED",
            "IDEMPOTENCY_SCOPE_INVALID",
            "UNKNOWN_WRITE_RESULT",
            "MODULE_HANDOFF_REQUIRED",
        }

        for spec_id, expected_module_id in booking_intents.items():
            spec = all_specs.get(spec_id, {}).get("spec", {})
            if not spec:
                self.errors.append(f"PR-5: missing booking intent spec '{spec_id}'")
                continue

            metadata = spec.get("metadata", {})
            rc = self._get_rc(spec)
            if spec.get("status") != "review":
                self.errors.append(f"{spec_id}: status must be review for PR-5")
            if rc.get("module_id") != expected_module_id:
                self.errors.append(f"{spec_id}: module_id mismatch for PR-5")
            if not self._runtime_version_at_least(rc.get("module_version"), "v2"):
                self.errors.append(f"{spec_id}: module_version must be v2 or later for PR-5 baseline compatibility")

            optional_inputs = set(rc.get("inputs", {}).get("optional", []))
            if "promo_context" in optional_inputs or "welcome_context" in optional_inputs:
                self.errors.append(f"{spec_id}: promo_context/welcome_context inputs are forbidden; use canonical booking_context fields")

            state_write = rc.get("state_write", {})
            state_fields = set(state_write.get("fields", [])) if isinstance(state_write, dict) else set()
            missing_state_fields = required_state_write_fields - state_fields
            if missing_state_fields:
                self.errors.append(f"{spec_id}: missing PR-5 state_write fields {sorted(missing_state_fields)}")

            policies = set(rc.get("applied_policy_groups", []))
            missing_policies = required_policy_groups - policies
            if missing_policies:
                self.errors.append(f"{spec_id}: missing PR-5 policy groups {sorted(missing_policies)}")

            error_codes = set(rc.get("error_codes", []))
            missing_errors = required_errors - error_codes
            if missing_errors:
                self.errors.append(f"{spec_id}: missing PR-5 error codes {sorted(missing_errors)}")

    def _validate_pr6_tool_adapter_boundary_contract(self, all_specs: Dict[str, dict]):
        """PR-6 semantic checks for read tool and adapter boundary alignment."""
        print("🔌 Checking PR-6 tool and adapter boundary contract...")

        adapter_spec = all_specs.get("adapter-spec", {}).get("spec", {})
        adapter_rc = self._get_rc(adapter_spec) if adapter_spec else {}
        if not adapter_spec:
            self.errors.append("PR-6: adapter-spec is required")
        else:
            if adapter_spec.get("status") != "review":
                self.errors.append("adapter-spec: status must be review for PR-6")
            if not self._runtime_version_at_least(adapter_rc.get("module_version"), "v2"):
                self.errors.append("adapter-spec: module_version must be v2 or later for PR-6 baseline compatibility")
            if "tool_adapter_boundary_contract" not in adapter_rc:
                self.errors.append("adapter-spec: tool_adapter_boundary_contract is required for PR-6")

        required_read_tools = {
            "slot-search": {
                "tool_id": "yclients.slot_search",
                "required_statuses": {"success", "empty_result", "failed"},
                "required_payload": {"search_request_hash", "final_service_id", "slots", "raw_response_ref"},
            },
            "appointment-lookup": {
                "tool_id": "yclients.appointment_lookup",
                "required_statuses": {"success", "multiple_matches", "empty_result", "failed"},
                "required_payload": {"match_status", "appointments", "result_count", "raw_response_ref"},
            },
            "client-lookup-by-phone": {
                "tool_id": "yclients.client_lookup_by_phone",
                "required_statuses": {"success", "partial_success", "empty_result", "failed"},
                "required_payload": {"lookup_phone_masked", "match_status", "clients", "raw_response_ref"},
            },
            "service-catalog-read": {
                "tool_id": "yclients.service_catalog_read",
                "required_statuses": {"success", "partial_success", "empty_result", "failed"},
                "required_payload": {"catalog_version", "categories", "services", "raw_response_ref"},
            },
        }

        for spec_id, requirements in required_read_tools.items():
            spec = all_specs.get(spec_id, {}).get("spec", {})
            if not spec:
                self.errors.append(f"PR-6: missing read tool spec '{spec_id}'")
                continue
            metadata = spec.get("metadata", {})
            rc = self._get_rc(spec)
            if spec.get("status") != "review":
                self.errors.append(f"{spec_id}: status must be review for PR-6")
            if rc.get("tool_id") != requirements["tool_id"]:
                self.errors.append(f"{spec_id}: tool_id mismatch for PR-6")
            if not self._runtime_version_at_least(rc.get("tool_version"), "v2"):
                self.errors.append(f"{spec_id}: tool_version must be v2 or later for PR-6 baseline compatibility")
            if rc.get("operation_type") != "read" or rc.get("access_mode") != "read-only":
                self.errors.append(f"{spec_id}: PR-6 read tool must have operation_type=read and access_mode=read-only")
            if rc.get("provider", {}).get("adapter_used") != "yclients_adapter":
                self.errors.append(f"{spec_id}: provider.adapter_used must be yclients_adapter")
            if not rc.get("adapter_boundary"):
                self.errors.append(f"{spec_id}: adapter_boundary is required for PR-6")
            boundary_correlation_fields = set(rc.get("adapter_boundary", {}).get("required_correlation_fields", []))
            missing_boundary_fields = self._get_required_adapter_boundary_correlation_fields() - boundary_correlation_fields
            if missing_boundary_fields:
                self.errors.append(f"{spec_id}: missing PR-6 adapter boundary correlation fields {sorted(missing_boundary_fields)}")

            output_statuses = set(rc.get("outputs", {}).get("statuses", []))
            if requirements["required_statuses"] - output_statuses:
                self.errors.append(f"{spec_id}: missing PR-6 output statuses {sorted(requirements['required_statuses'] - output_statuses)}")
            payload_fields = set(rc.get("outputs", {}).get("payload", {}).keys())
            if requirements["required_payload"] - payload_fields:
                self.errors.append(f"{spec_id}: missing PR-6 payload fields {sorted(requirements['required_payload'] - payload_fields)}")

    def _validate_pr7_write_tools_final_alignment_contract(self, all_specs: Dict[str, dict]):
        """PR-7 semantic checks for final write tool alignment."""
        print("✍️ Checking PR-7 write tool final alignment contract...")

        required_write_tools = {
            "booking-create": {
                "tool_id": "yclients.booking_create",
                "adapter_method": "yclients.create_booking",
                "required_inputs": {
                    "confirmation_token",
                    "confirmation_action_fingerprint",
                    "confirmation_state_version",
                    "idempotency_key",
                    "idempotency_scope",
                    "selected_slot_id",
                },
            },
            "booking-reschedule": {
                "tool_id": "yclients.booking_reschedule",
                "adapter_method": "yclients.reschedule_booking",
                "required_inputs": {
                    "appointment_id",
                    "expected_current_state_hash",
                    "confirmation_token",
                    "confirmation_action_fingerprint",
                    "confirmation_state_version",
                    "idempotency_key",
                    "idempotency_scope",
                    "new_selected_slot_id",
                },
            },
            "booking-cancel": {
                "tool_id": "yclients.booking_cancel",
                "adapter_method": "yclients.cancel_booking",
                "required_inputs": {
                    "appointment_id",
                    "expected_current_state_hash",
                    "confirmation_token",
                    "confirmation_action_fingerprint",
                    "confirmation_state_version",
                    "idempotency_key",
                    "idempotency_scope",
                },
            },
        }

        required_policies = {
            "POLICY_YCLIENTS_SOURCE_OF_TRUTH",
            "POLICY_WRITE_ACTION_CONFIRMATION",
            "POLICY_WRITE_ACTION_IDEMPOTENCY",
            "POLICY_WRITE_ACTION_VERIFY_UNKNOWN_RESULT",
            "POLICY_CONTROLLED_HANDOFF_REQUIRED",
        }
        required_statuses = {"success", "conflict", "unknown_result", "failed"}
        required_errors = {
            "WRITE_CONFIRMATION_FINGERPRINT_MISMATCH",
            "WRITE_CONFIRMATION_EXPIRED",
            "WRITE_IDEMPOTENCY_SCOPE_INVALID",
            "WRITE_UNKNOWN_RESULT",
            "WRITE_TIMEOUT_UNKNOWN_RESULT",
            "WRITE_CONTRACT_MISMATCH",
        }
        required_events = {
            "write_action_validation_passed",
            "write_action_started",
            "tool_call_completed",
            "tool_call_failed",
            "write_result_verified",
            "handoff_created",
            "state_updated",
        }

        for spec_id, requirements in required_write_tools.items():
            spec = all_specs.get(spec_id, {}).get("spec", {})
            if not spec:
                self.errors.append(f"PR-7: missing write tool spec '{spec_id}'")
                continue
            metadata = spec.get("metadata", {})
            rc = self._get_rc(spec)
            if spec.get("status") != "review":
                self.errors.append(f"{spec_id}: status must be review for PR-7")
            if rc.get("tool_id") != requirements["tool_id"]:
                self.errors.append(f"{spec_id}: tool_id mismatch for PR-7")
            if not self._runtime_version_at_least(rc.get("tool_version"), "v3"):
                self.errors.append(f"{spec_id}: tool_version must be v3 or later for PR-7 baseline compatibility")
            if rc.get("operation_type") != "write" or rc.get("access_mode") != "write":
                self.errors.append(f"{spec_id}: PR-7 write tool must have operation_type=write and access_mode=write")
            adapter_boundary = rc.get("adapter_boundary", {})
            if adapter_boundary.get("adapter_method") != requirements["adapter_method"]:
                self.errors.append(f"{spec_id}: adapter_boundary.adapter_method must be {requirements['adapter_method']}")
            if rc.get("execution", {}).get("confirmation_required") is not True:
                self.errors.append(f"{spec_id}: confirmation_required must be true")
            if rc.get("execution", {}).get("idempotency", {}).get("required") is not True:
                self.errors.append(f"{spec_id}: idempotency.required must be true")
            if rc.get("execution", {}).get("retry_policy", {}).get("max_attempts") != 0:
                self.errors.append(f"{spec_id}: write retry_policy.max_attempts must be 0")
            required_inputs = set(rc.get("inputs", {}).get("required", {}).keys())
            missing_inputs = requirements["required_inputs"] - required_inputs
            if missing_inputs:
                self.errors.append(f"{spec_id}: missing PR-7 required inputs {sorted(missing_inputs)}")
            statuses = set(rc.get("outputs", {}).get("statuses", []))
            if required_statuses - statuses:
                self.errors.append(f"{spec_id}: missing PR-7 output statuses {sorted(required_statuses - statuses)}")
            policies = set(rc.get("safety", {}).get("applied_policy_groups", []))
            if required_policies - policies:
                self.errors.append(f"{spec_id}: missing PR-7 policies {sorted(required_policies - policies)}")
            error_codes = set(rc.get("error_codes", {}).keys())
            if required_errors - error_codes:
                self.errors.append(f"{spec_id}: missing PR-7 error codes {sorted(required_errors - error_codes)}")
            events = set(rc.get("event_log_impact", {}).get("required_events", []))
            if required_events - events:
                self.errors.append(f"{spec_id}: missing PR-7 event log requirements {sorted(required_events - events)}")

    def _print_results(self):
        """Print validation results."""
        print("\n" + "=" * 60)

        if self.errors:
            print(f"\n❌ {len(self.errors)} ERROR(S) FOUND:\n")
            for error in self.errors:
                print(f"  • {error}")

        if self.warnings:
            print(f"\n⚠️  {len(self.warnings)} WARNING(S):\n")
            for warning in self.warnings:
                print(f"  • {warning}")

        if not self.errors and not self.warnings:
            print("\n✅ All specifications are valid!")

        print("=" * 60)


def main():
    repo_root = Path(__file__).parent.parent
    validator = KissValidator(repo_root)
    success = validator.validate_all()
    sys.exit(0 if success else 1)


if __name__ == "__main__":
    main()
