├── README.md
├── WORKFLOW.md
├── structure.md
├── .github/
│   ├── workflows/
│   │   └── validate-specs.yml
│   └── PULL_REQUEST_TEMPLATE.md
├── schemas/
│   ├── spec-schema.json
│   ├── module-schema.json
│   ├── tool-schema.json
│   └── validation-rules.md
├── templates/
│   ├── intent-module.yaml
│   ├── shared-module.yaml
│   ├── tool-spec.yaml
│   ├── adapter-spec.yaml
│   └── matrix-spec.yaml
├── specs/
│   ├── index.yaml
│   ├── project/
│   │   ├── charter.yaml
│   │   └── architecture.yaml
│   ├── core/
│   │   ├── router.yaml
│   │   ├── global-policy.yaml
│   │   ├── state-schema.yaml
│   │   ├── event-schema.yaml
│   │   └── handoff-logic.yaml
│   ├── modules/
│   │   ├── intent/
│   │   │   ├── appointment-check.yaml
│   │   │   ├── booking-cancel.yaml
│   │   │   ├── booking-create.yaml
│   │   │   ├── booking-reschedule.yaml
│   │   │   ├── branch-hours.yaml
│   │   │   ├── complaint-postservice.yaml
│   │   │   ├── consultation.yaml
│   │   │   ├── loyalty-samosale.yaml
│   │   │   ├── promo-welcome.yaml
│   │   │   └── ...
│   │   └── shared/
│   │       ├── booking-parameter-completeness-check.yaml
│   │       ├── branch-normalization.yaml
│   │       ├── client-identification.yaml
│   │       ├── client-name-normalization.yaml
│   │       ├── date-normalization.yaml
│   │       ├── master-normalization.yaml
│   │       ├── next-best-question-builder.yaml
│   │       ├── no-slot-fallback-logic.yaml
│   │       ├── service-bundle-interpretation.yaml
│   │       ├── service-normalization.yaml
│   │       ├── slot-candidate-prioritization.yaml
│   │       ├── slot-offer-formatting.yaml
│   │       ├── slot-search-request-builder.yaml
│   │       ├── time-preference-extraction.yaml
│   │       ├── validation.yaml
│   │       └── ...
│   ├── tools/
│   │   ├── get-balance.yaml
│   │   ├── execute-transfer.yaml
│   │   └── ...
│   ├── adapters/
│   │   ├── banking-api.yaml
│   │   └── ...
│   ├── matrices/
│   │   ├── transitions.yaml
│   │   ├── required-fields.yaml
│   │   └── forbidden-actions.yaml
│   ├── examples/
│   │   └── ...
│   └── edge-cases/
│       └── ...
├── scripts/
│   ├── validate.py
│   ├── generate-index.py
│   ├── check-links.py
│   └── create-context-pack.py
└── CHANGELOG.md
