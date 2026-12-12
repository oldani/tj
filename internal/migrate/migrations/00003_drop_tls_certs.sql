-- +goose Up

-- tj no longer terminates TLS; a reverse proxy does, so the certificate cache goes.
DROP TABLE IF EXISTS tj_tls_certs;
