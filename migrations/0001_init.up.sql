-- Hospital invoice extraction: baseline schema (PRD §12). Postgres 16 only.
-- The api owns every table, including the ones only the Python worker writes.

CREATE TABLE app_settings (
    id                   BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (id),
    config_version       INTEGER       NOT NULL DEFAULT 1,
    confidence_threshold NUMERIC(4,3)  NOT NULL DEFAULT 0.700,
    false_read_window    INTEGER       NOT NULL DEFAULT 50,   -- §14.2: last N extracted files
    false_read_limit     INTEGER       NOT NULL DEFAULT 2,    -- §14.2: corrections that switch always_review on
    updated_at           TIMESTAMPTZ   NOT NULL DEFAULT now()
);
INSERT INTO app_settings DEFAULT VALUES;

CREATE TABLE hospitals (
    id                BIGSERIAL PRIMARY KEY,
    code              TEXT          NOT NULL UNIQUE,
    name              TEXT          NOT NULL,
    is_active         BOOLEAN       NOT NULL DEFAULT TRUE,
    page              TEXT          NOT NULL DEFAULT 'any' CHECK (page IN ('any', 'last')),
    currency          TEXT          NOT NULL DEFAULT 'IDR',
    tolerance         NUMERIC(18,2) NOT NULL DEFAULT 1 CHECK (tolerance >= 0),
    review_if_derived BOOLEAN       NOT NULL DEFAULT TRUE,
    always_review     BOOLEAN       NOT NULL DEFAULT FALSE,
    always_review_auto BOOLEAN      NOT NULL DEFAULT FALSE,  -- set by the §14.2 safety switch
    created_at        TIMESTAMPTZ   NOT NULL DEFAULT now(),
    updated_at        TIMESTAMPTZ   NOT NULL DEFAULT now()
);

-- Back-office accounts.
CREATE TABLE users (
    id                   BIGSERIAL PRIMARY KEY,
    username             TEXT        NOT NULL UNIQUE,
    full_name            TEXT        NOT NULL DEFAULT '',
    email                TEXT        NOT NULL DEFAULT '',
    password_hash        TEXT        NOT NULL,
    role                 TEXT        NOT NULL CHECK (role IN ('admin', 'finance')),
    is_active            BOOLEAN     NOT NULL DEFAULT TRUE,
    must_change_password BOOLEAN     NOT NULL DEFAULT TRUE,
    failed_logins        INTEGER     NOT NULL DEFAULT 0,
    locked_until         TIMESTAMPTZ,
    last_login_at        TIMESTAMPTZ,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Hospital portal accounts.
CREATE TABLE user_portals (
    id                   BIGSERIAL PRIMARY KEY,
    hospital_id          BIGINT      NOT NULL REFERENCES hospitals (id),
    username             TEXT        NOT NULL UNIQUE,
    full_name            TEXT        NOT NULL DEFAULT '',
    email                TEXT        NOT NULL DEFAULT '',
    password_hash        TEXT        NOT NULL,
    role                 TEXT        NOT NULL CHECK (role IN ('uploader')),
    is_active            BOOLEAN     NOT NULL DEFAULT TRUE,
    must_change_password BOOLEAN     NOT NULL DEFAULT TRUE,
    failed_logins        INTEGER     NOT NULL DEFAULT 0,
    locked_until         TIMESTAMPTZ,
    last_login_at        TIMESTAMPTZ,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX user_portals_hospital_idx ON user_portals (hospital_id);

-- go-api's Casbin policy table (Blank-Xu/sql-adapter layout). Rows are seeded
-- by migration 0004; the adapter's own CREATE TABLE IF NOT EXISTS is a no-op.
CREATE TABLE api_rule_access (
    p_type VARCHAR(32)  DEFAULT '' NOT NULL,
    v0     VARCHAR(255) DEFAULT '' NOT NULL,
    v1     VARCHAR(255) DEFAULT '' NOT NULL,
    v2     VARCHAR(255) DEFAULT '' NOT NULL,
    v3     VARCHAR(255) DEFAULT '' NOT NULL,
    v4     VARCHAR(255) DEFAULT '' NOT NULL,
    v5     VARCHAR(255) DEFAULT '' NOT NULL
);
CREATE INDEX idx_api_rule_access ON api_rule_access (p_type, v0, v1);

CREATE TABLE invoices (
    id                   BIGSERIAL PRIMARY KEY,
    hospital_id          BIGINT        NOT NULL REFERENCES hospitals (id),
    uploaded_by          BIGINT        NOT NULL REFERENCES user_portals (id),
    current_document_id  BIGINT,       -- FK added below (documents references invoices)
    status               TEXT          NOT NULL DEFAULT 'new' CHECK (status IN (
                             'new', 'processing', 'extracted', 'need_review', 'error',
                             'sent_to_hospital', 'sent_to_insurance')),
    reasons              TEXT[]        NOT NULL DEFAULT '{}',
    error_code           TEXT          CHECK (error_code IN ('pdf_unreadable', 'processing_failed')),
    return_category      TEXT          CHECK (return_category IN (
                             'wrong_document', 'unreadable', 'corrected_invoice_needed', 'other')),
    return_message       TEXT,
    resend_count         INTEGER       NOT NULL DEFAULT 0,
    total                NUMERIC(18,2),
    payment              NUMERIC(18,2),
    outstanding          NUMERIC(18,2),
    declared_total       NUMERIC(18,2),
    declared_payment     NUMERIC(18,2),
    declared_outstanding NUMERIC(18,2),
    currency             TEXT,
    number_format        TEXT          CHECK (number_format IN ('id', 'en', 'mixed')),
    fields_json          JSONB,
    candidates_json      JSONB,
    config_version       INTEGER,
    engine_status        TEXT          CHECK (engine_status IN ('extracted', 'need_review')),  -- first status the engine gave (§14.2)
    confirmed_by         BIGINT        REFERENCES users (id),
    confirmed_at         TIMESTAMPTZ,
    override_note        TEXT,
    idempotency_key      TEXT,
    created_at           TIMESTAMPTZ   NOT NULL DEFAULT now(),
    updated_at           TIMESTAMPTZ   NOT NULL DEFAULT now(),
    UNIQUE (uploaded_by, idempotency_key)
);
CREATE INDEX invoices_status_idx ON invoices (status, created_at);
CREATE INDEX invoices_hospital_status_idx ON invoices (hospital_id, status, created_at);
CREATE INDEX invoices_reasons_idx ON invoices USING GIN (reasons);

CREATE TABLE documents (
    id             BIGSERIAL PRIMARY KEY,
    invoice_id     BIGINT      NOT NULL REFERENCES invoices (id),
    version        INTEGER     NOT NULL CHECK (version >= 1),
    filename       TEXT        NOT NULL,
    storage_driver TEXT        NOT NULL DEFAULT 'local',
    storage_key    TEXT        NOT NULL,
    size_bytes     BIGINT      NOT NULL,
    page_count     INTEGER,
    has_watermark  BOOLEAN     NOT NULL DEFAULT FALSE,
    sha256         TEXT        NOT NULL,
    uploaded_by    BIGINT      NOT NULL REFERENCES user_portals (id),
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (invoice_id, version)
);

ALTER TABLE invoices
    ADD CONSTRAINT invoices_current_document_fk FOREIGN KEY (current_document_id) REFERENCES documents (id);

CREATE TABLE invoice_pages (
    id           BIGSERIAL PRIMARY KEY,
    document_id  BIGINT      NOT NULL REFERENCES documents (id),
    page_number  INTEGER     NOT NULL,
    source       TEXT        NOT NULL CHECK (source IN ('text_layer', 'ocr', 'ocr_vl')),
    skew_degrees REAL,
    lines_json   JSONB       NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (document_id, page_number)
);

CREATE TABLE invoice_status_history (
    id          BIGSERIAL PRIMARY KEY,
    invoice_id  BIGINT      NOT NULL REFERENCES invoices (id),
    from_status TEXT,
    to_status   TEXT        NOT NULL,
    actor_type  TEXT        NOT NULL CHECK (actor_type IN ('system', 'user', 'user_portal')),
    actor_id    BIGINT,
    note        TEXT,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX invoice_status_history_invoice_idx ON invoice_status_history (invoice_id, created_at);

CREATE TABLE invoice_field_audit (
    id             BIGSERIAL PRIMARY KEY,
    invoice_id     BIGINT        NOT NULL REFERENCES invoices (id),
    field          TEXT          NOT NULL,
    old_value      NUMERIC(18,2),
    new_value      NUMERIC(18,2),
    action         TEXT          NOT NULL CHECK (action IN ('correct', 'confirm', 'reopen', 'reprocess')),
    invoice_status TEXT          NOT NULL,   -- the invoice's status when the action happened (§14.2)
    user_id        BIGINT        REFERENCES users (id),
    created_at     TIMESTAMPTZ   NOT NULL DEFAULT now()
);
CREATE INDEX invoice_field_audit_invoice_idx ON invoice_field_audit (invoice_id, created_at);

CREATE TABLE field_wordings (
    id          BIGSERIAL PRIMARY KEY,
    field       TEXT        NOT NULL,   -- total / payment / outstanding / ignore; plain text, not an enum
    wording     TEXT        NOT NULL CHECK (btrim(wording) <> ''),
    hospital_id BIGINT      REFERENCES hospitals (id),   -- NULL = global
    language    TEXT        NOT NULL DEFAULT 'id' CHECK (language IN ('id', 'en')),
    is_active   BOOLEAN     NOT NULL DEFAULT TRUE,
    source      TEXT        NOT NULL DEFAULT 'admin' CHECK (source IN ('seed', 'admin', 'review')),
    created_by  BIGINT      REFERENCES users (id),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX field_wordings_unique_idx
    ON field_wordings (hospital_id, field, lower(wording)) NULLS NOT DISTINCT;

CREATE TABLE config_history (
    id             BIGSERIAL PRIMARY KEY,
    config_version INTEGER     NOT NULL,
    hospital_id    BIGINT      REFERENCES hospitals (id),   -- NULL = global change
    entity         TEXT        NOT NULL CHECK (entity IN ('wording', 'hospital_setting', 'app_setting')),
    old_value      JSONB,
    new_value      JSONB,
    user_id        BIGINT      REFERENCES users (id),
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX config_history_hospital_idx ON config_history (hospital_id, created_at);

-- §14.2: every false read is an alert to admins (no email in this version).
CREATE TABLE alerts (
    id              BIGSERIAL PRIMARY KEY,
    kind            TEXT        NOT NULL CHECK (kind IN ('false_read', 'always_review_switched')),
    hospital_id     BIGINT      REFERENCES hospitals (id),
    invoice_id      BIGINT      REFERENCES invoices (id),
    message         TEXT        NOT NULL,
    acknowledged_by BIGINT      REFERENCES users (id),
    acknowledged_at TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX alerts_open_idx ON alerts (acknowledged_at, created_at);
