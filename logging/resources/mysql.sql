CREATE TABLE IF NOT EXISTS application_logs (
    id          BIGINT AUTO_INCREMENT PRIMARY KEY,
    timestamp   TIMESTAMP(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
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