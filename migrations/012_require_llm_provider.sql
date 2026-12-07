UPDATE tenant_llm_settings SET provider = 'polza' WHERE provider = 'local';

ALTER TABLE tenant_llm_settings DROP CONSTRAINT tenant_llm_settings_provider_check;
ALTER TABLE tenant_llm_settings ADD CONSTRAINT tenant_llm_settings_provider_check
    CHECK (provider IN ('polza'));
