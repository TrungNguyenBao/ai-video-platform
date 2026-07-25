-- =====================================================================
-- 0002 — Trạng thái sống/chết của camera (Phase 1: Ingest)
--
-- Vì sao không dùng stream_sessions: bảng đó có protocol, viewer_count,
-- expires_at — ngữ nghĩa PHIÊN XEM. Ghi liveness camera vào cùng bảng làm hai
-- vòng đời đá nhau: mỗi lần cấp live session lại chèn row mới với state
-- 'initializing', reconciler so với "row gần nhất" rồi phát stream.offline giả.
--
-- Liveness thuộc về camera, nên nó nằm trên bảng cameras.
-- =====================================================================

ALTER TABLE cameras
    ADD COLUMN last_state TEXT NOT NULL DEFAULT 'unknown'
        CHECK (last_state IN ('unknown','online','offline')),
    ADD COLUMN last_state_at TIMESTAMPTZ;

COMMENT ON COLUMN cameras.last_state IS
    'Trạng thái mới nhất reconciler quan sát được. Nguồn sự thật lúc chạy là state machine trong bộ nhớ; cột này là bản chiếu để Control Plane đọc và để giữ qua restart.';
COMMENT ON COLUMN cameras.last_state_at IS
    'Thời điểm last_state đổi lần cuối. Dùng để đo độ dài khoảng mất kết nối.';
