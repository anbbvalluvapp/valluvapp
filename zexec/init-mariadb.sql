-- Create application user
CREATE USER IF NOT EXISTS 'theapp'@'%' IDENTIFIED BY 'thepwd';

-- MYSQL doesn't have DB/Schema organization but all DB is theoretically schema
-- So this should help user be able to do all DDL and DML on the schema
GRANT ALL PRIVILEGES ON *.* TO 'theapp'@'%';
