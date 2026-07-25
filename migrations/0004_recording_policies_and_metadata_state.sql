-- =====================================================================
-- 0004 — Chính sách recording + khả năng sửa metadata (Phase 3)
-- =====================================================================

CREATE TABLE recording_policies (
    camera_id             UUID PRIMARY KEY REFERENCES cameras(id) ON DELETE CASCADE,
    mode                  TEXT NOT NULL
                          CHECK (mode IN ('continuous','event','motion','schedule')),
    retention_days        INT,
    custom_retention_days INT,
    -- Ý ĐỊNH của Control Plane. Nơi dữ liệu THỰC SỰ nằm ghi ở recordings.storage_type.
    -- MVP chỉ có local disk; nhận giá trị khác để không mất thông tin cấu hình,
    -- nhưng không được để hai cột này lẫn vào nhau.
    storage_type          TEXT NOT NULL DEFAULT 'local'
                          CHECK (storage_type IN ('local','nas','minio','s3')),
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK (retention_days IS NOT NULL OR custom_retention_days IS NOT NULL)
);

-- Idempotent ingest: cùng một file không bao giờ tạo hai row.
ALTER TABLE recordings ADD CONSTRAINT recordings_file_path_key UNIQUE (file_path);

-- metadata_state cho phép SỬA metadata sai.
--
-- Không có nó, ON CONFLICT DO NOTHING biến quan sát đầu tiên thành sự thật vĩnh
-- viễn: camera treo giữa segment -> ffprobe đọc file đang mở -> duration=40s cho
-- segment sẽ là 10 phút -> lần ingest thật bị nuốt -> timeline lệch, export tính
-- offset sai, retention giải phóng sai dung lượng, và không cách nào sửa.
ALTER TABLE recordings
    ADD COLUMN metadata_state TEXT NOT NULL DEFAULT 'provisional'
        CHECK (metadata_state IN ('provisional','confirmed'));

COMMENT ON COLUMN recordings.metadata_state IS
    'provisional = quan sát đầu, có thể sai nếu segment còn đang ghi. confirmed = file đã đóng, số liệu chốt.';
COMMENT ON COLUMN recordings.storage_type IS
    'Nơi dữ liệu THỰC SỰ nằm. Khác với recording_policies.storage_type (ý định).';
