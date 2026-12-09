-- A protected environment asks for the name of an app before anything that
-- changes it is done, and is not deployed by a push.
ALTER TABLE environments ADD COLUMN protected INTEGER NOT NULL DEFAULT 0;
