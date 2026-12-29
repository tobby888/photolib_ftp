CREATE TABLE IF NOT EXISTS ftp_account (
    subject VARCHAR(64) COLLATE utf8mb4_bin NOT NULL PRIMARY KEY,
    username VARCHAR(32) CHARACTER SET ascii COLLATE ascii_general_ci NOT NULL UNIQUE,
    password_hash CHAR(60) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    project_id BIGINT NOT NULL,
    project_title VARCHAR(512) NOT NULL,
    public_only BOOLEAN NOT NULL,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS ftp_upload (
    id CHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL PRIMARY KEY,
    subject VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
    username VARCHAR(32) NOT NULL,
    project_id BIGINT NOT NULL,
    project_title VARCHAR(512) NOT NULL,
    file_name VARCHAR(255) NOT NULL,
    size BIGINT NOT NULL,
    sha256 CHAR(64) CHARACTER SET ascii NOT NULL,
    ip VARCHAR(45) NOT NULL,
    status VARCHAR(16) NOT NULL DEFAULT 'QUEUED',
    message VARCHAR(512) NOT NULL DEFAULT '',
    photo_id BIGINT NOT NULL DEFAULT 0,
    attempts INT NOT NULL DEFAULT 0,
    next_attempt DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    KEY ix_owner (subject, created_at),
    KEY ix_queue (status, next_attempt),
    KEY ix_pending_digest (sha256, status, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS ftp_audit (
    id BIGINT AUTO_INCREMENT PRIMARY KEY,
    subject VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
    action VARCHAR(64) NOT NULL,
    detail VARCHAR(1024) NOT NULL,
    success BOOLEAN NOT NULL,
    ip VARCHAR(45) NOT NULL,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    KEY ix_owner (subject, id),
    KEY ix_created (created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
