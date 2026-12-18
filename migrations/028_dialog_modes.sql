ALTER TABLE tenants
    ADD COLUMN dialog_bot_enabled boolean NOT NULL DEFAULT true,
    ADD COLUMN dialog_hints boolean NOT NULL DEFAULT true;

-- NULL inherits the organization default.
ALTER TABLE dialog_profiles ADD COLUMN hints_override boolean;
