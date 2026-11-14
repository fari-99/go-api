REVOKE ALL ON ALL TABLES IN SCHEMA public FROM invoice_worker;
REVOKE ALL ON ALL SEQUENCES IN SCHEMA public FROM invoice_worker;
REVOKE USAGE ON SCHEMA public FROM invoice_worker;
-- The role itself is left in place: it is cluster-wide and may own other grants.
