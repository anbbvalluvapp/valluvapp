-- Create application user
CREATE USER IF NOT EXISTS 'theapplog'@'%' IDENTIFIED BY 'thepwd';
CREATE DATABASE theapplog;

-- MYSQL doesn't have DB/Schema organization but all DB is theoretically schema
-- So this should help user be able to do all DDL and DML on the schema
GRANT ALL ON *.* TO 'theapplog'@'%';



