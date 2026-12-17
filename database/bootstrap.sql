-- Один раз на выделенной БД от администратора. Пароли и LOGIN задаёт Platform.
BEGIN;
DO $$
BEGIN
    IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'vps_owner') THEN
        CREATE ROLE vps_owner NOLOGIN;
    END IF;
    IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'vps_migrator') THEN
        CREATE ROLE vps_migrator NOLOGIN;
    END IF;
    IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'vps_app') THEN
        CREATE ROLE vps_app NOLOGIN;
    END IF;
END;
$$;

GRANT vps_owner TO vps_migrator;
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
GRANT USAGE, CREATE ON SCHEMA public TO vps_owner;
GRANT USAGE ON SCHEMA public TO vps_app;
CREATE EXTENSION IF NOT EXISTS btree_gist WITH SCHEMA public;
COMMIT;
