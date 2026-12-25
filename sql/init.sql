-- Creates the demo database, schema and seed data for the user API.
-- Run against the Dockerised PostgreSQL: docker exec -i postgres psql -U postgres
SELECT 'CREATE DATABASE userdb'
WHERE NOT EXISTS (SELECT FROM pg_database WHERE datname = 'userdb')\gexec

\connect userdb

CREATE TABLE IF NOT EXISTS users (
    id         BIGSERIAL PRIMARY KEY,
    username   VARCHAR(64)  NOT NULL UNIQUE,
    email      VARCHAR(128) NOT NULL UNIQUE,
    full_name  VARCHAR(128) NOT NULL,
    role       VARCHAR(32)  NOT NULL DEFAULT 'user',
    created_at TIMESTAMPTZ  NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ  NOT NULL DEFAULT now()
);

INSERT INTO users (username, email, full_name, role) VALUES
    ('alice', 'alice@example.com', 'Alice Tan', 'admin'),
    ('bob',   'bob@example.com',   'Bob Lim', 'user'),
    ('carol', 'carol@example.com', 'Carol Wong', 'user'),
    ('dave',  'dave@example.com',  'Dave Chan', 'editor'),
    ('erin',  'erin@example.com',  'Erin Lee', 'user')
ON CONFLICT (username) DO NOTHING;
