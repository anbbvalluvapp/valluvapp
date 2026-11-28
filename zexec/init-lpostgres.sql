-- 1. Create application user and database (Executed as superuser 'postgres')
CREATE USER theapplog WITH PASSWORD 'thepwd';

-- 2. Create theapp db and make theapp the owner.  All DDL/DML within theapp
-- should be possible/granted to theapp.  Thats the expectation
CREATE DATABASE theapplog OWNER theapplog;