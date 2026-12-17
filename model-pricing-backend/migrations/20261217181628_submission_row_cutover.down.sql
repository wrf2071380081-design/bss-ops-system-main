-- The old tables do not receive writes after cutover. Rolling back requires restoring
-- the database backup or migrating subsequent writes back before starting the old binary.
DO $$ BEGIN
  RAISE EXCEPTION 'Submission cutover is not reversible without reconciling post-cutover writes';
END $$;
