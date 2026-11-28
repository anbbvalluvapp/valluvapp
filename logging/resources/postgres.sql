CREATE TABLE IF NOT EXISTS application_logs (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    timestamp   TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    tenant      VARCHAR(16) NOT NULL,
    level       VARCHAR(10) NOT NULL,
    caller      TEXT,
    namespace   VARCHAR(255),
    message_key VARCHAR(255),
    message     TEXT NOT NULL
);

-- Recommended index for fast log queries by time and level
CREATE INDEX IF NOT EXISTS appl_namespace_idx 
ON application_logs (namespace);

CREATE INDEX IF NOT EXISTS appl_namespace_key_idx 
ON application_logs (namespace, message_key);