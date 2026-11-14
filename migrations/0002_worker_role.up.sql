-- The Python worker / engine connect as their own role, granted only what
-- PRD §10.4 allows. The role is created NOLOGIN here; the deployment gives it
-- LOGIN and a password (deploy/postgres/init-roles.sh) before migrations run.
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'invoice_worker') THEN
        CREATE ROLE invoice_worker NOLOGIN;
    END IF;
END
$$;

GRANT USAGE ON SCHEMA public TO invoice_worker;

-- Read only: configuration and the PDF versions.
GRANT SELECT ON app_settings, hospitals, field_wordings, documents TO invoice_worker;

-- Invoices: system transitions and extracted values only.
GRANT SELECT ON invoices TO invoice_worker;
GRANT UPDATE (status, reasons, error_code, total, payment, outstanding, currency, number_format,
              fields_json, candidates_json, config_version, engine_status, updated_at)
    ON invoices TO invoice_worker;
GRANT UPDATE (page_count) ON documents TO invoice_worker;

-- Page lines cache: written only by Python.
GRANT SELECT, INSERT, DELETE ON invoice_pages TO invoice_worker;
GRANT USAGE ON SEQUENCE invoice_pages_id_seq TO invoice_worker;

-- History for system actions and re-process.
GRANT SELECT, INSERT ON invoice_status_history TO invoice_worker;
GRANT USAGE ON SEQUENCE invoice_status_history_id_seq TO invoice_worker;
GRANT INSERT ON invoice_field_audit TO invoice_worker;
GRANT USAGE ON SEQUENCE invoice_field_audit_id_seq TO invoice_worker;
