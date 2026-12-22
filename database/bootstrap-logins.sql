\ir bootstrap.sql

\getenv migrator_password MIGRATOR_PASSWORD
\getenv app_password APP_PASSWORD
\getenv monitor_password MONITOR_PASSWORD

BEGIN;

SELECT 'CREATE ROLE vps_app_login LOGIN'
WHERE NOT EXISTS (
    SELECT 1
    FROM pg_roles
    WHERE rolname = 'vps_app_login'
)
\gexec

SELECT 'CREATE ROLE vps_migrator_login LOGIN'
WHERE NOT EXISTS (
    SELECT 1
    FROM pg_roles
    WHERE rolname = 'vps_migrator_login'
)
\gexec

SELECT 'CREATE ROLE vps_monitor_login LOGIN'
WHERE NOT EXISTS (
    SELECT 1
    FROM pg_roles
    WHERE rolname = 'vps_monitor_login'
)
\gexec

ALTER ROLE vps_app_login
    LOGIN
    INHERIT
    NOSUPERUSER
    NOCREATEDB
    NOCREATEROLE
    NOREPLICATION
    NOBYPASSRLS
    PASSWORD :'app_password';

ALTER ROLE vps_migrator_login
    LOGIN
    INHERIT
    NOSUPERUSER
    NOCREATEDB
    NOCREATEROLE
    NOREPLICATION
    NOBYPASSRLS
    PASSWORD :'migrator_password';

ALTER ROLE vps_monitor_login
    LOGIN
    INHERIT
    NOSUPERUSER
    NOCREATEDB
    NOCREATEROLE
    NOREPLICATION
    NOBYPASSRLS
    PASSWORD :'monitor_password';

GRANT vps_app TO vps_app_login;
GRANT vps_migrator TO vps_migrator_login;
GRANT pg_monitor TO vps_monitor_login;

COMMIT;