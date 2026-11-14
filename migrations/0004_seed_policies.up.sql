-- Casbin policies (PRD §6.2, §11.2): subjects {role}-{user type}, rows
-- (p, subject, route, method). Seeded here so they are versioned with the code;
-- there is no runtime policy editing. Login, refresh and the CSRF token routes
-- are public and are not listed. Row-level rules (own hospital only, no amounts
-- for hospital users) are enforced in the handlers.

-- Hospital uploader.
INSERT INTO api_rule_access (p_type, v0, v1, v2) VALUES
    ('p', 'uploader-portal', '/api/portal/me', '^GET$'),
    ('p', 'uploader-portal', '/api/portal/auth/logout', '^POST$'),
    ('p', 'uploader-portal', '/api/portal/auth/password', '^POST$'),
    ('p', 'uploader-portal', '/api/portal/files', '^(GET|POST)$'),
    ('p', 'uploader-portal', '/api/portal/files/{id}', '^GET$'),
    ('p', 'uploader-portal', '/api/portal/files/{id}/versions/{v}/pdf', '^GET$'),
    ('p', 'uploader-portal', '/api/portal/files/{id}/resend', '^POST$'),
    ('p', 'uploader-portal', '/api/portal/files/{id}/replace', '^POST$');

-- Finance and admin: the shared back-office routes.
INSERT INTO api_rule_access (p_type, v0, v1, v2)
SELECT 'p', s.subject, r.route, r.method
FROM (VALUES ('finance-office'), ('admin-office')) AS s (subject)
CROSS JOIN (VALUES
    ('/api/office/me', '^GET$'),
    ('/api/office/auth/logout', '^POST$'),
    ('/api/office/auth/password', '^POST$'),
    ('/api/office/dashboard', '^GET$'),
    ('/api/office/invoices', '^GET$'),
    ('/api/office/invoices/reprocess', '^POST$'),
    ('/api/office/invoices/{id}', '^GET$'),
    ('/api/office/invoices/{id}/candidates', '^GET$'),
    ('/api/office/invoices/{id}/versions/{v}/pdf', '^GET$'),
    ('/api/office/invoices/{id}/fields', '^PATCH$'),
    ('/api/office/invoices/{id}/confirm', '^POST$'),
    ('/api/office/invoices/{id}/return', '^POST$'),
    ('/api/office/hospitals', '^GET$'),
    ('/api/office/hospitals/{id}', '^GET$'),
    ('/api/office/wordings', '^(GET|POST)$'),
    ('/api/office/config-history', '^GET$'),
    ('/api/office/export', '^GET$')
) AS r (route, method);

-- Admin only.
INSERT INTO api_rule_access (p_type, v0, v1, v2) VALUES
    ('p', 'admin-office', '/api/office/invoices/{id}/reopen', '^POST$'),
    ('p', 'admin-office', '/api/office/hospitals', '^POST$'),
    ('p', 'admin-office', '/api/office/hospitals/{id}', '^PATCH$'),
    ('p', 'admin-office', '/api/office/hospitals/{id}/test', '^POST$'),
    ('p', 'admin-office', '/api/office/wordings/{id}', '^PATCH$'),
    ('p', 'admin-office', '/api/office/users', '^(GET|POST)$'),
    ('p', 'admin-office', '/api/office/users/{id}', '^(GET|PATCH)$'),
    ('p', 'admin-office', '/api/office/users/{id}/password', '^POST$'),
    ('p', 'admin-office', '/api/office/portal-users', '^(GET|POST)$'),
    ('p', 'admin-office', '/api/office/portal-users/{id}', '^(GET|PATCH)$'),
    ('p', 'admin-office', '/api/office/portal-users/{id}/password', '^POST$'),
    ('p', 'admin-office', '/api/office/alerts', '^GET$'),
    ('p', 'admin-office', '/api/office/alerts/{id}/ack', '^POST$');
