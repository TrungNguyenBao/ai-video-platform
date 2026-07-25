---
phase: 1
title: "Ingest"
status: pending
priority: P1
dependencies: [0]
---

# Phase 1: Ingest

## Overview
Đăng ký camera từ Control Plane, ép **một camera đúng một kết nối tới gateway**, giám sát và
reconnect có ràng buộc thời gian, phát event `stream.online`/`stream.offline` qua WebSocket.
Thiết lập nền tảng authentication (JWT + `iss`/`aud`) cho toàn bộ API.

## Requirements

### Functional
- `PUT /media/cameras/{cameraId}` (**mở rộng #1**): upsert `cameras` theo `ext_id`, nhận `code`
  + `stream_url`. Idempotent.
- `GET /media/ws` (**mở rộng #4**): WebSocket cho Control Plane, xác thực JWT, nhận event.
- Tạo/cập nhật MediaMTX path qua control API `:9997`.
- Đúng **1** kết nối RTSP tới camera bất kể số viewer: `sourceOnDemand: false`.
- Reconnect: **MediaMTX có sẵn vòng retry cho RTSP source**, không cần media-api can thiệp.
  <!-- Updated: P0 spike S5 - do that o che do pull -->
  Số đo thật (spike S5, chế độ pull — chế độ camera thật dùng):

  | | Giá trị |
  |---|---|
  | Cadence retry | **12–13s**, đều đặn, không backoff, không bỏ cuộc |
  | Thời gian phục hồi | **~10s** sau khi nguồn sống lại, tự động |
  | Config điều khiển | Không có key riêng. Cadence ≈ `readTimeout` (10s) + dial |
  | Tín hiệu | `ready` trong `GET /v3/paths/list` lật False/True tự động |

  **`sourceOnDemandCloseAfter` KHÔNG phải cơ chế reconnect** — plan cũ ghi vậy là sai. Nó chỉ
  chi phối source *on-demand*, vô tác dụng khi `sourceOnDemand: false`.
- Giám sát trạng thái, phát `stream.online`/`stream.offline`.

### Authentication (JWT tối giản — không có authz scope camera)
<!-- Updated: Validation Session 1 - JWT tối giản, gỡ middleware authz -->
- Verify JWT: chữ ký RS256, `exp`, **`iss`** khớp `JWT_ISSUER`, **`aud`** khớp `JWT_AUDIENCE`.
- **Không** có claim scope camera, **không** có middleware authz, **không** trả 403.
  Mọi JWT hợp lệ gọi được mọi camera — rủi ro đã chấp nhận có ý thức, xem `plan.md`
  "Mô hình authorization".
- Lớp camera-scoping duy nhất còn lại nằm ở **signed URL** (P2): `cameraId` được ký vào payload
  nên token media camera A không phát được camera B. **Không được bỏ lớp này.**
- Cấu trúc `auth/jwt.go` để thêm claim scope sau này không phải viết lại: trả về struct claims
  có chỗ cho `Cameras []string`, hiện để rỗng.

### Validate input (chống traversal + SSRF)
`ext_id` chảy thẳng vào tên MediaMTX path và từ đó vào `recordPath` (thư mục ghi). `stream_url`
chảy thẳng vào MediaMTX làm nguồn RTSP.

- `ext_id`: `^[a-zA-Z0-9_-]{1,64}$`. Từ chối tên reserved của MediaMTX (`all`, `all_others`,
  bất kỳ chuỗi chứa `..`, `/`, `\`, `%`).
- `stream_url`: scheme allowlist `rtsp`/`rtsps`; host phải nằm trong `CAMERA_HOST_ALLOWLIST`
  (CIDR, cấu hình qua env). Từ chối loopback, link-local, metadata endpoint.
- `code`: giới hạn độ dài, không ràng buộc charset (chỉ hiển thị).

### Non-functional
- Reconciliation idempotent; poll `GET /v3/paths/list` mỗi 2s.
- Không log `stream_url` chứa credential (`rtsp://user:pass@...`) — redact trước khi log,
  trước khi vào metric label, trước khi vào body lỗi.

## Architecture

### WebSocket event envelope (**mở rộng #5**)
```json
{
  "event": "stream.online",
  "cameraId": "cam-ext-001",
  "timestamp": "2026-07-25T08:02:31Z",
  "data": { "state": "online" }
}
```
Event MVP: `stream.online`, `stream.offline`, `recording.started`, `recording.finished`,
`export.completed`, `snapshot.created`. `timestamp` luôn UTC RFC3339.

### Camera liveness ≠ stream session
`stream_sessions` (`schema-media.sql:62`) có `protocol`, `viewer_count`, `expires_at` — ngữ nghĩa
**phiên xem**. Ghi trạng thái sống/chết của camera vào cùng bảng làm hai vòng đời đá nhau:
P2 insert row mới mỗi lần `GET /live`, reconciler so `ready` với "row gần nhất" và thấy
`initializing` → phát `stream.offline` giả mỗi lần có người xem.

**Tách bạch:**
- Liveness camera: giữ **in-memory state machine** trong `gateway/reconciler.go`, persist
  snapshot vào `cameras.last_state` + `cameras.last_state_at` (migration 0002).
- `stream_sessions`: **chỉ** phiên do `/live` và `/playback` cấp. P7 đếm metric từ đây.

### Reconciler — có guard
Goroutine mỗi 2s:
1. Đọc `cameras` từ DB. **DB lỗi → bỏ nguyên lượt**, tăng `reconcile_skipped_total`, không làm gì khác.
2. Đọc paths từ MediaMTX. Lỗi → bỏ lượt.
3. Path thiếu → tạo.
4. Path thừa → xóa **chỉ khi** cả 3 điều kiện: tên khớp prefix quản lý (`cam-`), bước 1 thành
   công, và path vắng mặt khỏi danh sách camera **5 tick liên tiếp**.
5. So `ready` với state in-memory. Đổi state cần **2 tick liên tiếp cùng chiều** (debounce)
   rồi mới phát WS event — tránh flap khi poll rớt một nhịp.

Không có guard này, một nhịp Postgres chớp 3s sẽ xóa cả 6 path: 6 kết nối RTSP đứt, 6 recording
bị cắt giữa chừng, sinh 6 file cụt mà P3 sẽ ingest thành metadata sai.

## Related Code Files
- Create: `api/router.go` (2 mux: public `/media`, internal), `api/middleware_auth.go`,
  `api/middleware_internal_secret.go`, `api/cameras_handler.go`
- Create: `auth/jwt.go` (verify + iss/aud; struct claims có chỗ cho `Cameras` nhưng chưa dùng)
- Create: `gateway/mediamtx.go`, `gateway/reconciler.go`, `gateway/state.go`
- Create: `metadata/cameras_repo.go`
- Create: `websocket/hub.go`, `websocket/events.go`
- Create: `internal/redact/redact.go`, `internal/validate/camera.go`
- Create: `migrations/0002_camera_state.sql` (`cameras.last_state`, `cameras.last_state_at`)
- Modify: `cmd/media-api/main.go`, `deploy/mediamtx.yml`
- Create: `tests/ingest_integration_test.go`

## Implementation Steps
1. `auth/jwt.go` + `middleware_auth.go` (verify + iss/aud; không có bước authz).
2. `internal/validate/camera.go` — regex `ext_id`, allowlist scheme/host cho `stream_url`.
3. `metadata/cameras_repo.go`.
4. `gateway/mediamtx.go` — control API client.
5. `api/cameras_handler.go` — `PUT /media/cameras/{cameraId}`.
6. `websocket/hub.go` — `GET /media/ws`, ping/pong keepalive.
7. `gateway/state.go` + `reconciler.go` — state machine in-memory, guard, debounce.
8. Cấu hình reconnect theo kết luận S5.
9. Integration test.

## Success Criteria
- [ ] `PUT /media/cameras/{id}` hai lần → 1 row DB, 1 path MediaMTX.
- [ ] 6 camera → đúng 6 path, đúng **6** kết nối RTSP (verify `GET /v3/paths/list` + log MediaMTX).
- [x] Kill nguồn RTSP → `stream.offline`. Bật lại → `stream.online`, **không** restart service.
      <!-- Updated: do that o P1, phan biet hai kieu ngat -->
      **Đo được, phân biệt hai kiểu ngắt** — con số ≤5s ban đầu chỉ đúng cho kiểu thứ nhất:

      | Kiểu ngắt | Thời gian phát hiện | Vì sao |
      |---|---|---|
      | Ngắt sạch (process chết, container bị xoá, TCP đóng) | **~4s** (đo thật) | MediaMTX thấy EOF ngay; chỉ tốn 2 tick debounce |
      | Ngắt cứng (rớt mạng, không có TCP FIN) | **~14s** (ước tính) | MediaMTX cần `readTimeout`=10s mới nhận ra, cộng 4s debounce |

      Tiêu chí ≤5s chỉ áp cho ngắt sạch. Ngắt cứng bị chặn bởi `readTimeout` của
      MediaMTX, không phải bởi code của ta — muốn nhanh hơn phải giảm `readTimeout`,
      đánh đổi bằng nguy cơ ngắt nhầm khi mạng chậm.
- [ ] **Reconnect có số**: nguồn chết 10 phút → phục hồi trong **≤ 15s** (spike S5 đo 10s + biên),
      gap hiện trong `cameras.last_state_at`. Test ở chế độ **pull**, không phải push.
- [ ] Không JWT / JWT hết hạn / sai `iss` / sai `aud` → **401**. Test cả 4 trường hợp riêng
      (đặc biệt `iss`/`aud` — dễ bị bỏ qua vì token vẫn hợp lệ về mặt chữ ký).
- [ ] `PUT /media/cameras/..%2F..%2Fetc` → **400**, không tạo path.
- [ ] `stream_url` scheme `file://`/`http://` hoặc host ngoài allowlist → **400**.
- [ ] **Kill Postgres 10s** → 0 path bị xóa, 0 recording gián đoạn, `reconcile_skipped_total` tăng.
- [ ] Path lạ không khớp prefix `cam-` (path test của P0) → **không** bị reconciler xóa.
- [ ] Poll rớt 1 nhịp → **không** phát event flap (debounce 2 tick).
- [ ] `grep` log: không có token, không có `rtsp://user:pass@`.

## Risk Assessment
- **JWT không có scope camera** (quyết định Validation 2026-07-25) → một token hợp lệ gọi được
  mọi camera, gồm cả `DELETE /media/recordings/{id}`. Chấp nhận cho POC nội bộ 6 camera; **điều
  kiện bắt buộc trước production** ghi trong `plan.md`. Không được im lặng coi là đã xử lý.
- **Mở rộng #1 đã duyệt** — không còn rủi ro bị từ chối. Ghi chú thiết kế fallback (pull danh
  sách từ Control Plane) giữ lại phòng khi đổi hướng.
- **Credential RTSP rò rỉ** qua log/metric label/body lỗi → redact ở cả 3 chỗ; test grep là criterion.
- **`sourceOnDemand: false` giữ 6 kết nối 24/7** → đúng ý đồ (recording continuous cần stream
  chạy liên tục). Đo băng thông ở P7.
