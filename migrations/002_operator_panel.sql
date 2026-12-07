ALTER TABLE users ADD COLUMN password_hash text;
ALTER TABLE memberships DROP CONSTRAINT memberships_role_check;
ALTER TABLE memberships ADD CONSTRAINT memberships_role_check
    CHECK (role IN ('admin', 'operator')) NOT VALID;
