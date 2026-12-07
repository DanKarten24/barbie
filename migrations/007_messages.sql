ALTER TABLE incoming_messages RENAME TO messages;
ALTER TABLE messages ADD COLUMN outgoing boolean NOT NULL DEFAULT false;
