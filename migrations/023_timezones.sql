ALTER TABLE tenants ADD COLUMN timezone text NOT NULL DEFAULT 'UTC' CHECK (length(timezone) BETWEEN 1 AND 100);
ALTER TABLE users ADD COLUMN timezone text NOT NULL DEFAULT 'auto' CHECK (length(timezone) BETWEEN 1 AND 100);

-- Only infer a common timezone when all branches agree.
UPDATE tenants t SET timezone = b.zone
FROM (SELECT tenant_id, min(timezone) AS zone FROM yclients_branches
      GROUP BY tenant_id HAVING count(DISTINCT timezone) = 1) b
WHERE b.tenant_id = t.id AND EXISTS (SELECT 1 FROM pg_timezone_names WHERE name = b.zone);
