# Specification Management Workflow

## Overview

This document describes how to work with specifications in the AI Chatbot project.

## Roles

### Prompt Engineer
- Creates and updates intent modules, shared modules
- Defines decision rules, handoff logic
- Works through ChatGPT interface
- Initiates specification changes

### Developer
- Reviews and approves specification changes
- Implements tools and adapters
- Maintains state schema and validation
- Merges approved changes

## Working with Specifications

### 1. Finding Specifications

```bash
# View all specifications
cat specs/index.yaml

# Find specific spec
grep -r "module_id: check-balance" specs/

# View spec details
```

2. Creating New Specification
```bash
# Copy template
cp templates/intent-module.yaml specs/modules/intent/my-new-module.yaml

# Edit specification
# - Set unique ID (without version)
# - Set version to 1.0.0
# - Set status to "draft"
# - Fill all required fields
# - Add to related specs

# Validate
python scripts/validate.py

# Create branch
git checkout -b spec/add-my-new-module

# Commit
git add specs/modules/intent/my-new-module.yaml
git commit -m "Add specification for my-new-module"

# Push and create PR
git push origin spec/add-my-new-module
```
3. Updating Existing Specification

```bash
# Create branch
git checkout -b spec/update-check-balance

# Edit specification
# - Increment version (follow semver)
# - Update status if needed
# - Add changelog entry
# - Update "updated" timestamp

# Validate
python scripts/validate.py
python scripts/check-links.py

# Regenerate index
python scripts/generate-index.py

# Commit
git add specs/modules/intent/check-balance.yaml specs/index.yaml
git commit -m "Update check-balance spec: add new validation rule"

# Push and create PR
git push origin spec/update-check-balance
```

4. Working with ChatGPT
Loading Context
```
Please load the current specification context for the AI Chatbot project.
I'll provide the context pack.

[Paste contents of context-pack.md or specific specs]
```

Requesting Changes
```
I need to update the check-balance module to add validation
for negative account numbers. 

Please:
1. Show me the current spec
2. Propose changes
3. Show me the diff
4. Prepare a patch
```

Reviewing Proposals

ChatGPT should respond with:
```MARKDOWN

## Current Specification

[Shows current version]

## Proposed Changes

**File**: `specs/modules/intent/check-balance.yaml`

**Changes**:
- Version: 1.2.0 → 1.3.0
- Added validation rule for negative account numbers
- Updated decision_rules
- Added error code ERR_INVALID_ACCOUNT

## Diff

```diff
- version: "1.2.0"
+ version: "1.3.0"

  validation_requirements:
    prompt_validation:
      - "User confirmed action"
+     - "Account number is positive"
```

Impact Assessment

    Affected specs: None
    Breaking changes: No
    Requires sync: validation module (optional enhancement)
```
