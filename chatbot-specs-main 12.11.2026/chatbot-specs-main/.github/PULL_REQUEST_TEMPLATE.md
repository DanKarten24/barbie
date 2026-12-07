## Specification Change Request

### Change Summary
<!-- Brief description of what is being changed and why -->

### Changed Specifications
<!-- List all spec files being modified -->
- [ ] `specs/...`

### Change Type
- [ ] New specification
- [ ] Update existing specification
- [ ] Deprecate specification
- [ ] Fix/correction

### Impact Assessment

#### Affected Components
<!-- Which parts of the system are affected? -->
- [ ] Intent modules
- [ ] Shared modules
- [ ] Tools
- [ ] Adapters
- [ ] State schema
- [ ] Transition matrix
- [ ] Other: _______________

#### Breaking Changes
- [ ] No breaking changes
- [ ] Contains breaking changes (describe below)

<!-- If breaking changes, describe: -->

#### Related Specifications
<!-- List specs that may need updates due to this change -->
- Related spec ID: reason

### Validation Checklist

- [ ] All required fields are present
- [ ] Version number incremented appropriately
- [ ] Changelog updated with this change
- [ ] Cross-references are valid
- [ ] No forbidden patterns introduced
- [ ] Write operations have confirmation
- [ ] Write operations have idempotency
- [ ] State schema changes are backward compatible
- [ ] Examples updated if needed

### Testing

- [ ] Validated with `python scripts/validate.py`
- [ ] Checked cross-references with `python scripts/check-links.py`
- [ ] Regenerated index with `python scripts/generate-index.py`
- [ ] Tested with ChatGPT context (if applicable)

### Review Notes
<!-- Any additional context for reviewers -->

---

### For Reviewers

- [ ] Change aligns with project architecture
- [ ] No prompt/backend responsibility confusion
- [ ] Module contracts remain clear
- [ ] Tool contracts remain clear
- [ ] State schema compatibility maintained
- [ ] Transition rules are consistent
- [ ] Documentation is clear
- [ ] Ready to merge
- [ ] 
