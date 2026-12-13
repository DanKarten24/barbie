# AI Chatbot Specifications

This repository contains all specifications for the AI Chatbot Contact Center project.

## Как менять поведение Barbie

Для редактора спеков в режиме `draft_only`. Начните с того, что должно измениться в диалоге.

| Задача | Где искать |
|---|---|
| Изменить порядок вопросов, условия или передачу оператору | [Руководство по правилам](RUNTIME_GUIDE.md) |
| Проверить доступные факты, действия и ограничения | [Справочник всех точек из Go](CAPABILITIES.md) |
| Изменить формулировку или добавить инструкцию модели | [Промпты и этапы](PROMPT_GUIDE.md) |
| Посмотреть готовую правку и результат на сообщении клиента | [Примеры до и после](EXAMPLES.md) |
| Прогнать тесты, разобрать ошибку и опубликовать пакет | [Проверка и выпуск](VALIDATION.md) |

Приложение загружает пакет при запуске. Для быстрого знакомства откройте [пример с выбором первого вопроса](EXAMPLES.md#первый-вопрос) и найдите `after_initial_parameters` в [матрице](specs/matrices/transitions.yaml).

## 📋 Overview

This specification management system provides:

- **Structured specifications** for all chatbot components
- **Version control** for every specification
- **Automated validation** to maintain quality
- **ChatGPT integration** for easy updates
- **Developer-friendly** contracts for implementation

## 🗂️ Repository Structure

```markdown
chatbot-specs/
├── specs/ # All specifications
│ ├── modules/ # Intent and shared modules
│ ├── tools/ # Tool specifications
│ ├── adapters/ # External system adapters
│ ├── matrices/ # State transitions, required fields, etc.
│ └── core/ # Router, policies, schemas
├── templates/ # Spec templates for new components
├── schemas/ # JSON schemas for validation
└── scripts/ # Automation scripts
```


## 🚀 Quick Start

### For Prompt Engineers

1. **Find a specification:**
   ```bash
   cat specs/index.yaml

    Update a specification:
        Create branch: git checkout -b spec/update-module-name
        Edit spec file
        Increment version
        Update changelog
        Create Pull Request

    Work with ChatGPT:
        Load context pack: cat context-pack.md
        Ask ChatGPT to analyze/propose changes
        Review diff before applying
        Follow standard PR workflow

For Developers

    Clone repository:

    git clone <repository-url>
    cd chatbot-specs

    Install dependencies:

    pip install pyyaml jsonschema

    Validate specifications:

    python scripts/validate.py

    Review PR:
        Check validation passes
        Review specification changes
        Verify impact assessment
        Approve and merge

📚 Documentation

    WORKFLOW.md - Complete workflow guide
    schemas/validation-rules.md - Validation rules
    templates/ - Specification templates

🔧 Scripts
Validation
Bash

# Validate all specs
python scripts/validate.py

# Check cross-references
python scripts/check-links.py

# Validate PR changes only
python scripts/validate-pr-changes.py

Maintenance
Bash

# Regenerate index
python scripts/generate-index.py

# Create context pack for ChatGPT
python scripts/create-context-pack.py

# Create JSON context pack
python scripts/create-context-pack.py --format json

📝 Specification Types
Intent Modules

User-facing scenarios (e.g., check balance, transfer money)

Template: templates/intent-module.yaml
Shared Modules

Reusable logic (e.g., confirmation, validation)

Template: templates/shared-module.yaml
Tools

Backend operations (e.g., get-balance API call)

Template: templates/tool-spec.yaml
Adapters

External system integrations

Template: templates/adapter-spec.yaml
Matrices

System-wide rules (e.g., state transitions, required fields)

Template: templates/matrix-spec.yaml
✅ Validation Rules

All specifications must have:

    Unique, stable ID (without version)
    Semantic version number
    Type and status
    Complete metadata (author, purpose, dates)
    Properly formatted spec content
    Changelog with all modifications

Critical rules:

    ❌ No version in ID
    ✅ Write operations require confirmation
    ✅ Write operations have idempotency
    ✅ Backend validation stays in backend
    ✅ Cross-references must be valid

🔄 Pull Request Workflow

    Create branch from main
    Make changes to specifications
    Validate locally:

    python scripts/validate.py
    python scripts/check-links.py
    python scripts/generate-index.py

    Commit and push
    Create Pull Request using template
    Automated validation runs
    Developer reviews and approves
    Merge to main

🤖 Working with ChatGPT
Loading Context
Unknown

I'm working on the AI Chatbot specifications. 
Here's the current context pack:

[Paste context-pack.md or specific specs]

Requesting Changes
Unknown

Please update the check-balance module to add validation
for account number format. Show me:
1. Current spec
2. Proposed changes
3. Diff
4. Impact on related specs

Safety

    ChatGPT proposes changes, doesn't apply them
    All changes go through Git PR workflow
    Developer approval required for merge
    Full diff visible before accepting

📊 Current Status
Bash

# View status summary
cat specs/index.yaml | grep "status_summary" -A 10

# Find specs needing review
grep -r "status: review" specs/

🔐 Security

    No direct commits to main
    All changes via Pull Requests
    Validation required before merge
    Change history in Git
    Changelog for every modification

🛠️ Troubleshooting
Validation Fails
Bash

python scripts/validate.py
# Follow error messages to fix issues

Broken References
Bash

python scripts/check-links.py
# Update or add missing referenced specs

Merge Conflicts
Bash

# Resolve conflicts in specs manually
# Regenerate index after resolution
python scripts/generate-index.py

📞 Support

    Workflow questions: See WORKFLOW.md
    Validation errors: See schemas/validation-rules.md
    Template usage: See files in templates/

📜 License

[Your License]
🤝 Contributing

    Follow workflow guidelines
    Use provided templates
    Validate before submitting
    Write clear changelog entries
    Update related specs when needed

Current Version: 1.0.0
Last Updated: 2024-01-01
Maintainer: [Team Name]
Unknown


### schemas/validation-rules.md

```markdown
# Specification Validation Rules

## Required Fields

### All Specifications

Every specification file MUST contain:

```yaml
id: "stable-identifier"           # REQUIRED: Unique ID without version
version: "1.0.0"                   # REQUIRED: Semantic version
type: "intent-module"              # REQUIRED: Spec type
status: "approved"                 # REQUIRED: Current status
owner_role: "prompt-engineer"      # REQUIRED: Responsible role

metadata:                          # REQUIRED: Metadata block
  created: "2024-01-01T00:00:00Z"  # REQUIRED: Creation timestamp
  updated: "2024-01-01T00:00:00Z"  # REQUIRED: Last update timestamp
  author: "author-name"             # REQUIRED: Original author
  purpose: "What this spec does"    # REQUIRED: Brief purpose

spec:                              # REQUIRED: Type-specific content
  # ... type-specific fields

changelog:                         # REQUIRED: Change history
  - version: "1.0.0"
    date: "2024-01-01T00:00:00Z"
    author: "author-name"
    changes: "Initial version"
    reason: "Why this change"
```

Type-Specific Requirements
Intent Module
```yaml

spec:
  module_id: "same-as-id"          # REQUIRED
  purpose:                          # REQUIRED
    description: "..."
    user_intent: "..."
  inputs:                           # REQUIRED
    required: [...]
  outputs:                          # REQUIRED
    success: [...]
  decision_rules: [...]             # REQUIRED
  forbidden_actions: [...]          # REQUIRED
  error_handling: [...]             # REQUIRED
  transition_rules: [...]           # REQUIRED if affects state
  handoff_rules: [...]              # REQUIRED if can handoff
```

Shared Module
```yaml

spec:
  module_id: "same-as-id
 module_id: "same-as-id"          # REQUIRED
  purpose:                          # REQUIRED
    description: "..."
    scope: "..."
  inputs:                           # REQUIRED
    required: [...]
  behavior: [...]                   # REQUIRED: Step-by-step logic
  outputs: [...]                    # REQUIRED
  forbidden_actions: [...]          # REQUIRED
```

Tool
```yaml

spec:
  tool_id: "same-as-id"            # REQUIRED
  purpose:                          # REQUIRED
    description: "..."
    responsibility: "..."
  operation_type: "read|write"     # REQUIRED
  inputs:                           # REQUIRED
    parameters: [...]
  outputs:                          # REQUIRED
    success: {...}
    errors: [...]
  validation:                       # REQUIRED
    input_validation: [...]
    authorization: [...]
  confirmation_required: true       # REQUIRED for write operations
  idempotency:                      # REQUIRED for write operations
    enabled: true
    key_fields: [...]
```

Adapter
```yaml

spec:
  adapter_id: "same-as-id"         # REQUIRED
  purpose: "..."                    # REQUIRED
  external_system:                  # REQUIRED
    name: "..."
    type: "..."
  authentication:                   # REQUIRED
    method: "..."
  endpoints: [...]                  # REQUIRED
  error_mapping: [...]              # REQUIRED
  rate_limits: {...}                # REQUIRED
```

Matrix
```yaml

spec:
  matrix_id: "same-as-id"          # REQUIRED
  purpose: "..."                    # REQUIRED
  dimensions: [...]                 # REQUIRED
  rules: [...]                      # REQUIRED
  validation_logic: "..."           # REQUIRED
```

Validation Rules
Rule 1: Stable IDs

✅ VALID:
```yaml

id: "check-balance"
version: "1.2.3"
```

❌ INVALID:
```yaml

id: "check-balance-v1"      # Contains version
id: "check_balance_2.0"     # Contains version
id: "CheckBalance"          # Should be lowercase with hyphens

Rule 2: Semantic Versioning

✅ VALID:
```yaml

version: "1.0.0"
version: "2.15.3"

❌ INVALID:
```yaml

version: "1.0"              # Missing patch number
version: "v1.0.0"           # Don't prefix with 'v'
version: "1.0.0-beta"       # No pre-release tags in MVP

Rule 3: Status Values

✅ VALID VALUES:
```yaml

status: "draft"             # Being created
status: "review"            # Ready for review
status: "approved"          # Active and approved
status: "deprecated"        # No longer used
status: "blocked"           # Blocked by dependencies
status: "needs_sync"        # Requires sync with related specs

❌ INVALID:
```yaml

status: "pending"           # Use "review"
status: "active"            # Use "approved"
status: "in-progress"       # Use "draft"

Rule 4: Write Operations

For any tool with operation_type: "write":

✅ REQUIRED:
```yaml

spec:
  operation_type: "write"
  confirmation_required: true       # MUST be true
  validation:
    input_validation: [...]
    authorization: [...]
    idempotency:                    # MUST have idempotency
      enabled: true
      key_fields: ["transaction_id"]
      ttl: "24h"

❌ FORBIDDEN:
```yaml

spec:
  operation_type: "write"
  confirmation_required: false      # NEVER allow this
  # Missing idempotency              # ALWAYS required

Rule 5: Prompt vs Backend Responsibility

✅ CORRECT - Prompt Responsibility:
```yaml

decision_rules:
  - condition: "if user confirmed"
    action: "call transfer tool"
  - condition: "if missing account number"
    action: "request via validation module"

❌ INCORRECT - Backend in Prompt:
```yaml

decision_rules:
  - condition: "if account balance > 1000"     # Backend validation!
    action: "approve"
  - condition: "if account exists in database" # Backend check!
    action: "proceed"

✅ CORRECT - Backend Responsibility:
```yaml

# In tool spec:
validation:
  input_validation:
    - "Amount must be positive"
    - "Amount must not exceed balance"
  authorization:
    - "User owns source account"
    - "Account is active"

Rule 6: Cross-References

All referenced specs MUST exist:

✅ VALID:
```yaml

metadata:
  related_specs:
    - "confirmation"          # Must exist in specs/
    - "get-balance"           # Must exist in specs/

spec:
  tool_usage:
    - tool_id: "get-balance"  # Must exist in specs/tools/

❌ INVALID:
```yaml

metadata:
  related_specs:
    - "non-existent-module"   # Error: spec not found

Rule 7: Module Contract Consistency

Intent modules using shared modules MUST match their contracts:

✅ VALID:
```yaml

# In intent/transfer-money.yaml:
spec:
  shared_module_usage:
    - module_id: "confirmation"
      params:
        action_description: "transfer $100"  # Matches required input

❌ INVALID:
```yaml

# In intent/transfer-money.yaml:
spec:
  shared_module_usage:
    - module_id: "confirmation"
      params:
        description: "transfer"    # Wrong parameter name!

Rule 8: Forbidden Actions

Specifications MUST NOT:

❌ NEVER DO:
```yaml

# 1. Direct database access from prompt logic
decision_rules:
  - condition: "check database for user"
    action: "UPDATE users SET ..."

# 2. Skip confirmation for writes
spec:
  operation_type: "write"
  confirmation_required: false

# 3. Put business validation in prompt
decision_rules:
  - condition: "if balance >= amount + fee"
    action: "approve"

# 4. Make shared module intent-specific
id: "confirmation-for-transfers-only"

# 5. Hardcode client-specific rules
decision_rules:
  - condition: "if client is ACME Corp"
    action: "special handling"

Rule 9: Changelog Requirements

Every version MUST have changelog entry:

✅ VALID:
```yaml

version: "1.3.0"

changelog:
  - version: "1.3.0"                    # Matches spec version
    date: "2024-01-15T10:30:00Z"        # ISO 8601 timestamp
    author: "jane-engineer"              # Who made change
    reviewer: "john-developer"           # Who approved (if approved)
    changes: "Added account validation"  # What changed
    reason: "Customer reported bug"      # Why changed
    impact: "No breaking changes"        # Effect on system
    related_changes: []                  # Other affected specs

❌ INVALID:
```yaml

version: "1.3.0"

changelog:
  - version: "1.2.0"                    # Doesn't match current version!
    changes: "Updates"                  # Too vague
    reason: "Fix"                       # Not informative

Rule 10: State Schema Changes

Changes to state schema require special attention:

✅ SAFE CHANGES:
```yaml

changelog:
  - version: "2.1.0"
    changes: "Added optional field 'user_preferences'"
    reason: "New feature support"
    impact: "Backward compatible - existing state valid"
    migration: "None required - field is optional"

⚠️ BREAKING CHANGES:
```yaml

changelog:
  - version: "3.0.0"                    # Major version bump!
    changes: "Renamed 'account_no' to 'account_number'"
    reason: "Standardization"
    impact: "BREAKING - all modules must update"
    migration: "docs/migrations/v2-to-v3.md"
    related_changes:
      - "check-balance"                 # List all affected modules
      - "transfer-money"
      - "get-balance-tool"

