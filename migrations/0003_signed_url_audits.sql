-- =====================================================================
-- 0003 — Audit cấp phát signed URL (Phase 2: Live)
--
-- CLAUDE.md yêu cầu "audit lần cấp phát" nhưng schema gốc không có bảng nào.
-- Ghi vào log file thì không truy vấn được và mất khi log xoay vòng.
--
-- KHÔNG lưu chính token: nó dùng lại được cho tới khi hết hạn, nên một bảng
-- audit chứa token là một kho token dùng được. Lưu streamId để đối chiếu —
-- nó vốn đã nằm trong payload token.
-- =====================================================================

CREATE TABLE signed_url_audits (
    id          UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    stream_id   UUID NOT NULL,
    camera_id   UUID NOT NULL REFERENCES cameras(id) ON DELETE CASCADE,
    subject     TEXT NOT NULL,          -- claim `sub` của JWT Control Plane
    action      TEXT NOT NULL CHECK (action IN ('read','playback','download')),
    protocol    TEXT,
    remote_addr TEXT,
    issued_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at  TIMESTAMPTZ NOT NULL
);

CREATE INDEX idx_audit_camera_time ON signed_url_audits(camera_id, issued_at DESC);
CREATE INDEX idx_audit_stream ON signed_url_audits(stream_id);

COMMENT ON TABLE signed_url_audits IS
    'Mỗi lần cấp signed URL. Không chứa token — chỉ streamId để đối chiếu.';
