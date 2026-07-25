-- =====================================================================
-- AI Retail — Media Platform (ai-video-platform) — PostgreSQL schema
-- DB RIÊNG, tách khỏi Control Plane. Chỉ metadata + đường dẫn file.
-- KHÔNG lưu byte video/ảnh trong DB (để trên object storage/disk).
-- cameras ở đây là bản chiếu tối thiểu để relay stream; nguồn sự thật
-- về camera là Control Plane.
-- =====================================================================
--
-- ⚠️  FILE NÀY LÀ SCHEMA GỐC, KHÔNG PHẢI TRẠNG THÁI HIỆN TẠI CỦA DB.
--
-- Nội dung bên dưới tương đương migrations/0001_init.sql. Trạng thái thật của
-- DB là kết quả áp dụng TOÀN BỘ migrations/*.sql theo thứ tự. Đừng đọc file này
-- rồi kết luận về schema đang chạy.
--
-- Mở rộng đã được duyệt, mỗi migration do đúng một phase sở hữu:
--
--   0002_camera_state                        cameras.last_state, last_state_at
--   0003_signed_url_audits                   bảng signed_url_audits
--   0004_recording_policies_and_metadata_state
--                                            bảng recording_policies;
--                                            recordings.metadata_state,
--                                            UNIQUE(recordings.file_path)
--   0005_export_snapshot_expiry              exports.expires_at, snapshots.expires_at
--   0006_retention_tracking                  recordings.deleted_at, delete_error,
--                                            delete_attempts + partial index
--
-- Để dựng DB: chạy migration runner (media-api tự chạy lúc khởi động), KHÔNG
-- psql file này.
-- =====================================================================

CREATE EXTENSION IF NOT EXISTS "uuid-ossp";

CREATE TABLE cameras (
    id          UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    ext_id      TEXT NOT NULL,        -- camera id bên Control Plane
    code        TEXT NOT NULL,
    stream_url  TEXT NOT NULL,        -- rtsp gateway url (MediaMTX path)
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (ext_id)
);

CREATE TABLE recordings (
    id            UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    camera_id     UUID NOT NULL REFERENCES cameras(id),
    file_path     TEXT NOT NULL,
    start_time    TIMESTAMPTZ NOT NULL,
    end_time      TIMESTAMPTZ,
    duration      INT,                -- giây
    file_size     BIGINT,             -- bytes
    codec         TEXT,
    resolution    TEXT,
    fps           INT,
    recording_type TEXT CHECK (recording_type IN ('continuous','event','motion','schedule')),
    storage_type  TEXT CHECK (storage_type IN ('local','nas','minio','s3')),
    expires_at    TIMESTAMPTZ,        -- theo retention; job cleanup dựa vào cột này
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_rec_cam_time ON recordings(camera_id, start_time DESC);
CREATE INDEX idx_rec_expires ON recordings(expires_at);

CREATE TABLE snapshots (
    id          UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    camera_id   UUID NOT NULL REFERENCES cameras(id),
    image_path  TEXT NOT NULL,
    source      TEXT CHECK (source IN ('live','playback')),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_snap_camera ON snapshots(camera_id, created_at DESC);

CREATE TABLE exports (
    id          UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    camera_id   UUID REFERENCES cameras(id),
    start_time  TIMESTAMPTZ,
    end_time    TIMESTAMPTZ,
    format      TEXT DEFAULT 'mp4',
    job_status  TEXT NOT NULL DEFAULT 'queued'
                CHECK (job_status IN ('queued','processing','completed','failed')),
    output_path TEXT,
    error       TEXT,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE stream_sessions (
    id            UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    camera_id     UUID NOT NULL REFERENCES cameras(id),
    protocol      TEXT CHECK (protocol IN ('webrtc','hls','mp4')),
    viewer_count  INT NOT NULL DEFAULT 0,
    state         TEXT NOT NULL DEFAULT 'initializing'
                  CHECK (state IN ('initializing','online','offline','reconnecting','error')),
    started_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at    TIMESTAMPTZ
);
CREATE INDEX idx_sess_camera ON stream_sessions(camera_id);
