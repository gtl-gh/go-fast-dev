-- go-fast-dev 分片上传参考 DDL（PostgreSQL 方言，联合主键，创建即 UPLOADING，无冗余 INIT 状态）

CREATE TABLE upload_session (
    upload_id        VARCHAR(64)  PRIMARY KEY,
    tenant_id        BIGINT       NOT NULL DEFAULT 0,
    uploader_id      BIGINT       NOT NULL,
    file_name        VARCHAR(255) NOT NULL,
    storage_ext      VARCHAR(16)  NOT NULL,
    file_size        BIGINT       NOT NULL,
    chunk_size       INT          NOT NULL,
    total_parts      INT          NOT NULL,
    expected_sha256  CHAR(64)     NULL,
    status           VARCHAR(16)  NOT NULL, -- UPLOADING / MERGING / COMPLETED / FAILED / CANCELLED
    version          BIGINT       NOT NULL DEFAULT 0,
    merge_started_at TIMESTAMPTZ  NULL,
    expire_at        TIMESTAMPTZ  NOT NULL,
    final_file_id    VARCHAR(64)  NULL,
    created_at       TIMESTAMPTZ  NOT NULL,
    updated_at       TIMESTAMPTZ  NOT NULL
);

CREATE INDEX idx_upload_session_status_expire ON upload_session (status, expire_at);
CREATE INDEX idx_upload_session_uploader ON upload_session (tenant_id, uploader_id);

CREATE TABLE upload_session_part (
    upload_id   VARCHAR(64)  NOT NULL,
    part_number INT          NOT NULL,
    part_size   INT          NOT NULL,
    sha256      CHAR(64)     NOT NULL,
    etag        VARCHAR(128) NOT NULL,
    storage_key VARCHAR(512) NOT NULL,
    created_at  TIMESTAMPTZ  NOT NULL,
    PRIMARY KEY (upload_id, part_number)
);
