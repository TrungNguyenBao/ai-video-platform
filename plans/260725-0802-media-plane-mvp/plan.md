---
title: "Media Plane MVP — ai-video-platform"
status: pending
created: 2026-07-25
updated: 2026-07-25
scope: project
blockedBy: []
blocks: []
---

# Media Plane MVP — ai-video-platform

Hạ tầng video dùng chung: ingest RTSP → live (WebRTC/HLS) → recording → playback →
snapshot/export → retention → metrics. Quy mô POC **6 camera**.

## Quyết định đã chốt (2026-07-25)

| Quyết định | Lựa chọn | Lý do |
|---|---|---|
| Ngôn ngữ | **Go 1.23+**, cài native trên host | CLAUDE.md khuyến nghị; dev loop nhanh |
| Nguồn sự thật | `openapi-media.yaml` + `schema-media.sql` | Không có PRD. Mọi mở rộng hợp đồng phải qua bảng duyệt bên dưới |
| Storage | Interface `storage.Backend` + **local disk** | YAGNI cho 6 camera |
| Gateway | **MediaMTX** container, pin version | CLAUDE.md quy định |
| **Base path** | Public API dưới **`/media`** | `openapi-media.yaml:11` khai server `https://media.retail.local/media`; CLAUDE.md ghi `GET /media/live/{cameraId}` |
| **Byte-flow** | Browser ⇄ MediaMTX **trực tiếp** | Xem "Diễn giải CLAUDE.md:14" bên dưới |
| **Topology** | **Toàn bộ chạy container**, kể cả media-api | Đổi ở P0 — xem bên dưới |
| **Timezone** | **UTC ở mọi nơi** (host service, container, Postgres) | Chặn lỗi lệch `expires_at` → xóa sớm dữ liệu |

### Diễn giải `CLAUDE.md:14` (đã chốt — không lật lại)

`CLAUDE.md:14` viết *"Browser kết nối media TRỰC TIẾP tới platform này; KHÔNG cho browser
chạm Media Gateway"*. Đọc sát chữ thì mâu thuẫn với `CLAUDE.md:17` (*"Media Gateway: MediaMTX"*).

**Diễn giải đã chốt:** "Media Gateway" trong câu đó chỉ một service **khác** trong kiến trúc
tổng thể, không phải MediaMTX của repo này. MediaMTX **là** "platform này". Browser kết nối
trực tiếp tới MediaMTX bằng signed URL. Hệ quả: không thêm reverse-proxy trước MediaMTX, và
mọi vấn đề auth ở edge phải giải quyết bằng auth hook của chính MediaMTX (P2) chứ không được
lách bằng proxy.

## Ranh giới (vi phạm = sai)

- KHÔNG detection/tracking/counting, KHÔNG dashboard, KHÔNG user management.
- KHÔNG logic nghiệp vụ — chỉ event hạ tầng.
- KHÔNG byte video/ảnh trong DB.
- Chỉ tin JWT do Control Plane ký. Live/playback luôn trả **signed URL có hạn**.
- **media-api không bao giờ serve byte video/ảnh.** Byte đi qua MediaMTX (live/playback) hoặc
  `media-files` (snapshot/export). media-api chỉ sinh URL, metadata và playlist text.

## Hợp đồng topology — ĐÃ ĐỔI ở P0 (2026-07-25)

**Quyết định cũ:** media-api native trên host, MediaMTX container. Red team xếp đây là finding
Critical #1 vì ba cơ chế đi qua ranh giới host/container và gãy câm lặng.

**Quyết định mới:** **mọi service chạy container**, gồm cả media-api. Lý do trực tiếp là host
không có Go lẫn ffmpeg và người dùng chọn không cài. Nhưng kết quả lại tốt hơn hẳn:

| Cơ chế | Trước (host-native) | Sau (container) |
|---|---|---|
| MediaMTX → `/internal/auth` | Cần `host.docker.internal`, không bind loopback được | Gọi thẳng `http://media-api:8081` bằng service name |
| MediaMTX → hook segment-complete | Như trên | Như trên |
| `file_path` | Lệch không gian tên, cần dịch container↔host | `STORAGE_ROOT == STORAGE_CONTAINER_ROOT == /recordings`, cùng volume |

**Finding Critical #1 bị xoá bỏ, không phải giảm nhẹ.** Không còn ranh giới để gãy.

`PathMapper` (`storage/pathmap.go`) **vẫn giữ**: ánh xạ giờ là identity, nhưng nhiệm vụ chặn
traversal và symlink escape không đổi — và nếu sau này tách backend storage khác, lớp này đã sẵn.

**Ràng buộc mới phát sinh (đo ở P0):** named volume tạo với `root:root`; MediaMTX ghi segment
còn media-api xoá chúng. Khác uid → retention fail vĩnh viễn "permission denied" trên chính file
mình cần xoá. Đã xử lý: service `init-storage` chown một lần, cả hai container chạy
`user: "10001:10001"`.

## Phases

| # | Phase | File | Priority | Depends |
|---|---|---|---|---|
| 0 | Spike & Scaffold | [phase-00-spike-and-scaffold.md](phase-00-spike-and-scaffold.md) | P1 | — |
| 1 | Ingest | [phase-01-ingest.md](phase-01-ingest.md) | P1 | 0 |
| 2 | Live | [phase-02-live.md](phase-02-live.md) | P1 | 1 |
| 3 | Recording | [phase-03-recording.md](phase-03-recording.md) | P1 | 1 |
| 4 | Playback | [phase-04-playback.md](phase-04-playback.md) | P1 | 0, **2**, 3 |
| 5 | Snapshot & Export | [phase-05-snapshot-and-export.md](phase-05-snapshot-and-export.md) | P2 | 2, 3 |
| 6 | Retention | [phase-06-retention.md](phase-06-retention.md) | P1 | 3 |
| 7 | Metrics & Hardening | [phase-07-metrics-and-hardening.md](phase-07-metrics-and-hardening.md) | P2 | 2, 4, 6 |

Đường tới hạn: **0 → 1 → 2 → 3 → 4**. P4 cần `auth/signed_url.go` của P2, không chỉ P3.
P3 và P2 chạy song song được sau P1, nhưng P4 phải đợi cả hai.

## Kiến trúc tổng thể

```
Control Plane ──JWT(RS256, aud+iss+cameras claim)──> media-api :8080/media   (host, Go)
                                                     media-api :8081/internal (X-Internal-Secret)
                                   │
                    ┌──────────────┼───────────────┬────────────────┐
                    │              │               │                │
              gateway/         metadata/       websocket/       export/
            MediaMTX ctrl      Postgres        event hub        ffmpeg
             API :9997         (UTC)                               │
                    │                                              v
                    v                                      storage.Backend
            ┌─────────────────┐                            (local disk)
Camera ─RTSP│   MediaMTX      │ :8889 WebRTC ◄──── Browser        │
            │  (container)    │ :8888 HLS    ◄──── Browser        │
            │  auth hook ─────┼──> :8081/internal/auth            │
            │  record fmp4 ───┼──> /recordings (mount) ───────────┘
            │                 │ :9996 playback◄──── Browser
            └─────────────────┘
            ┌─────────────────┐
            │  media-files    │ :8890 ◄──── Browser (snapshot JPEG, export MP4)
            │  (Caddy)        │ forward_auth ──> :8081/internal/auth
            └─────────────────┘
```

## Mở rộng hợp đồng — ĐÃ DUYỆT (Validation 2026-07-25)

`openapi-media.yaml` và `schema-media.sql` không đủ để MVP chạy. **9 mở rộng public** dưới đây
đã được duyệt (bạn sở hữu cả Control Plane nên tự duyệt).

> ✅ **ĐÃ CẬP NHẬT ở P0 (2026-07-25).** `openapi-media.yaml` v1.1.0-mvp: 12 path, 8 schema,
> validate sạch qua `openapi-spec-validator`. `schema-media.sql` giữ nguyên DDL gốc nhưng thêm
> header cảnh báo nó **không** phản ánh trạng thái DB hiện tại, kèm bảng liệt kê 5 migration
> mở rộng — regenerate cả file sẽ nhân bản migration và tạo drift.
> Cột "Nếu bị từ chối" giữ lại làm ghi chú thiết kế.

| # | Mở rộng | Loại | Migration | Vì sao bắt buộc | Nếu bị từ chối |
|---|---|---|---|---|---|
| 1 | `PUT /media/cameras/{cameraId}` | endpoint | — | Không có kênh nào ghi `cameras.stream_url` → bảng rỗng vĩnh viễn → `/live` luôn 404 | media-api pull danh sách từ Control Plane (reconciler không đổi) |
| 2 | `POST /media/recordings/event` | endpoint | — | CLAUDE.md yêu cầu "recording continuous **+ event**"; không có endpoint nào để báo sự kiện | Cắt event recording khỏi MVP, ghi rõ Done không đạt |
| 3 | `GET /media/recordings?...&merge=true` | param | — | Timeline playback cần khoảng liên tục; `/recordings` đã trả `startTime`/`endTime`, chỉ thiếu gộp | Client tự gộp — chấp nhận được |
| 4 | `GET /media/ws` | endpoint | — | CLAUDE.md liệt kê 6 event WebSocket, OpenAPI không mô tả kênh nào | Không có kênh event → Done không đạt |
| 5 | WebSocket event envelope | schema | — | CLAUDE.md nêu tên event, không định nghĩa payload | Dùng schema Control Plane cung cấp |
| 6 | `cameras`: `last_state`, `last_state_at` | cột | 0002 (P1) | Liveness camera phải tách khỏi `stream_sessions` (xem P1) | — (bắt buộc) |
| 7 | `signed_url_audits` | bảng | 0003 (P2) | CLAUDE.md:39 "audit lần cấp phát" — không có bảng nào | Ghi log file (kém bền, khó truy vấn) |
| 8 | `recording_policies`; `recordings`: `metadata_state`, `UNIQUE(file_path)` | bảng + cột | 0004 (P3) | `PUT /recording-policies` không có chỗ lưu; idempotent ingest + sửa được metadata sai | — (bắt buộc) |
| 9 | `exports`+`snapshots`: `expires_at` (0005, P5); `recordings`: `deleted_at`/`delete_error`/`delete_attempts` (0006, P6) | cột | 0005, 0006 | CLAUDE.md:46 "ghi trạng thái/lỗi xóa"; export/snapshot không có cơ chế thu hồi disk | — (bắt buộc) |

**Tổng: 9 mở rộng public, 5 migration mở rộng** (`0002`–`0006`). `0001_init` = `schema-media.sql`
nguyên bản, không phải mở rộng.

**Mỗi migration do đúng một phase sở hữu** — không phase nào sửa migration của phase khác. Đánh
số theo thứ tự phase để `cook` chạy tuần tự không xung đột file:

| Migration | Phase | Nội dung |
|---|---|---|
| `0001_init` | 0 | `schema-media.sql` nguyên bản |
| `0002_camera_state` | 1 | `cameras.last_state`, `last_state_at` |
| `0003_signed_url_audits` | 2 | bảng `signed_url_audits` |
| `0004_recording_policies_and_metadata_state` | 3 | `recording_policies`, `UNIQUE(file_path)`, `metadata_state` |
| `0005_export_snapshot_expiry` | 5 | `exports.expires_at`, `snapshots.expires_at` |
| `0006_retention_tracking` | 6 | `recordings.deleted_at`, `delete_error`, `delete_attempts`, partial index |

### Taxonomy lỗi (mở rộng ngầm)
`openapi-media.yaml` chỉ định nghĩa `200/201/202/204`. Plan dùng thêm: `400` (input sai),
`401` (JWT thiếu/hỏng/sai `iss`/`aud`; hoặc signed URL không hợp lệ ở edge MediaMTX),
`403` (`media-files` từ chối vì thiếu/sai token `download` — **không** dùng cho scope camera vì
JWT tối giản), `404` (không tồn tại), `409` (camera offline), `501` (`mode` motion/schedule chưa
hỗ trợ — **không** áp cho `storageType`, xem P3), `507` (hết disk).
Body lỗi chưa chốt format — xem Câu hỏi còn mở #1.

### Endpoint nội bộ — bề mặt tấn công mới (KHÔNG thuộc hợp đồng public)

Bốn endpoint dưới đây không có trong OpenAPI và **không** dành cho Control Plane. Mỗi cái phải
có cơ chế auth được ghi rõ trước khi phase liên quan bắt đầu.

| Endpoint | Port | Phase | Auth |
|---|---|---|---|
| `POST /internal/auth` | 8081 | 2 | `X-Internal-Secret` + rate limit |
| `POST /internal/recordings/segment-complete` | 8081 | 3 | `X-Internal-Secret`; **nhận segment key, không nhận path tùy ý** |
| `GET /metrics` | 8081 | 7 | Network nội bộ; không expose public |
| (health) `GET /healthz`, `/readyz` | 8081 | 0 | Không auth, không lộ thông tin |

## Mô hình authorization — JWT tối giản (rủi ro đã chấp nhận có ý thức)

**Quyết định (Validation 2026-07-25):** JWT chỉ mang `sub`, `exp`, `iss`, `aud`. **Không có
claim scope camera.** Mọi JWT hợp lệ do Control Plane ký đều gọi được mọi endpoint cho mọi camera.

Đây là đảo ngược có chủ đích một finding Critical của red team (#5). Ghi lại chính xác cái được
và cái mất, để không ai hiểu nhầm là bỏ sót:

**Vẫn còn được bảo vệ:**
- Verify JWT: chữ ký RS256, `exp`, **`iss`**, **`aud`**. Token không do Control Plane ký → 401.
- **Signed URL vẫn gắn `cameraId` vào payload ký.** Token media của camera A không phát được
  camera B ở mọi edge (`:8889`, `:8888`, `:9996`, `:8890`). Đây là lớp bảo vệ ở tầng byte và
  nó **không** bị quyết định này ảnh hưởng.
- `/internal/*` vẫn cần `X-Internal-Secret`.

**Cái mất chính xác:** ai giữ **một** JWT hợp lệ của Control Plane có thể *yêu cầu* session cho
camera bất kỳ, và gọi `DELETE /media/recordings/{id}` cho recording bất kỳ. Không phân biệt được
người dùng cấp thấp với admin ở phía media plane.

**Vì sao chấp nhận cho MVP:** POC 6 camera nội bộ, một Control Plane duy nhất, chưa có multi-tenant.
Thêm authz mà chưa có mô hình quyền thật sẽ là đoán mò.

**Điều kiện bắt buộc trước production:** thêm claim scope (`cameras: []string | ["*"]`) và
middleware kiểm tra `cameraId ∈ claim.cameras` → 403. Đây là **nợ kỹ thuật có điều kiện**, không
phải quyết định vĩnh viễn. Ghi vào `docs/system-architecture.md` ở P7.

## Giả định về Control Plane

Bạn sở hữu cả Control Plane — nên đây là **quyết định thiết kế**, không phải giả định chờ xác nhận:
- JWT RS256, public key/JWKS qua env. Claim: `sub`, `exp`, `iss`, `aud`.
- `cameraId` trong URL là `ext_id` của Control Plane, không phải UUID nội bộ.
- Control Plane là client duy nhất của REST API. Browser chỉ chạm signed URL.

## Định nghĩa Done (toàn MVP)

- [ ] 6 camera ingest đồng thời, mỗi camera đúng **một** kết nối tới gateway, tự reconnect
      (cơ chế được đặt tên và đo bằng số, không phải "MediaMTX tự lo").
- [ ] Live WebRTC độ trễ **< 1s** LAN (đo được, có số), HLS fallback hoạt động.
      ⚠️ **Chưa nghiệm thu được ở POC hiện tại** — không có camera thật (Validation 2026-07-25).
      Nguồn ffmpeg loop file không có encoder pipeline, GOP, hay jitter mạng của camera thật.
      Số đo với nguồn giả là **sàn tham chiếu**, không phải bằng chứng đạt. Mục này chỉ được
      đánh dấu đạt sau khi đo với ít nhất 1 camera thật.
- [ ] Khởi tạo stream **< 3s**. (Cùng cảnh báo trên.)
- [ ] Recording continuous + event, metadata khớp file thật, `expires_at` đúng policy.
- [ ] Playback timeline + seek + tốc độ 1x/2x/4x + jump-to-event.
- [ ] Snapshot từ live và playback; export MP4 bất đồng bộ có trạng thái job.
- [ ] Signed URL có hạn cho mọi live/playback/snapshot/export; audit **persisted**; không log token.
- [ ] Token camera A không dùng được cho camera B, ở **mọi** edge (`:8889`, `:8888`, `:9996`, `:8890`).
      (Đây là lớp bảo vệ camera-scoping duy nhất còn lại sau quyết định JWT tối giản — **không được bỏ**.)
- [ ] Retention job idempotent, ghi lỗi xóa, không xóa file đang được đọc.
- [ ] Prometheus 5 nhóm metric CLAUDE.md yêu cầu: FPS, bitrate, latency, disk usage, session/viewer.
- [ ] Integration test: cấp live/playback session, recording→metadata, retention cleanup.

## Rủi ro lớn nhất

| Rủi ro | Ảnh hưởng | Giảm thiểu |
|---|---|---|
| MediaMTX không hỗ trợ playback 2x/4x hoặc auth hook trên `:9996` | Lật kiến trúc P4; hoặc tệ hơn: kho recording không auth | Spike P0 (S1, S2, **S4b**) đo thật trước khi code P4 |
| Ranh giới host/container (auth hook, record hook, path) | 3 cơ chế gãy câm lặng | "Hợp đồng topology" ở trên + spike S3/S6 |
| `start_time` lệch timezone | Retention xóa sớm — **mất dữ liệu không hồi phục** | UTC bắt buộc; P3 cross-check mtime; test wall-clock |
| Metadata sai thành vĩnh viễn (`DO NOTHING`) | Timeline/export/retention sai theo | `metadata_state` + `DO UPDATE` + reconcile re-ffprobe |
| Retention xóa file dưới chân export/playback | Job fail, player treo | Grace period + re-validate trong worker |
| Disk đầy | MediaMTX ngừng ghi **câm lặng** | Capacity calc ở P3, emergency mode + alerting ở P7 |
| Control Plane từ chối mở rộng #1 hoặc #2 | P1/P3 phải đổi thiết kế | Fallback đã ghi trong bảng mở rộng |

## Red Team Review

### Session — 2026-07-25
**Reviewers:** 4 (Security Adversary, Failure Mode Analyst, Assumption Destroyer, Scope & Complexity Critic)
**Findings:** 39 thô → 15 sau khử trùng lặp (14 accepted, 1 rejected theo quyết định người dùng)
**Severity:** 8 Critical, 5 High, 2 Medium

| # | Finding | Sev | Disposition | Applied To |
|---|---|---|---|---|
| 1 | Split host/container phá vỡ auth hook, record hook, path validation | Critical | Accept | plan.md "Hợp đồng topology", P0, P2, P3 |
| 2 | Plan mâu thuẫn `CLAUDE.md:14` (browser chạm Media Gateway) | Critical | **Reject** — người dùng chốt diễn giải: Media Gateway ≠ MediaMTX repo này | plan.md "Diễn giải CLAUDE.md:14" |
| 3 | Snapshot/export trả signed URL mà không có server phục vụ byte | Critical | Accept | P0 (`media-files` Caddy), P4, P5 |
| 4 | Event recording không có endpoint kích hoạt | Critical | Accept | plan.md mở rộng #2, P3 |
| 5 | Có authentication, không có authorization | Critical | Accept → **đảo ngược ở Validation 2026-07-25** (JWT tối giản, rủi ro chấp nhận có điều kiện) | plan.md "Mô hình authorization" |
| 6 | `/internal/*` không auth → arbitrary path → arbitrary file delete | Critical | Accept | plan.md endpoint nội bộ, P2, P3 |
| 7 | `start_time` không có nguồn + không có contract timezone | Critical | Accept | plan.md (UTC), P3 |
| 8 | `ON CONFLICT DO NOTHING` khiến metadata sai vĩnh viễn | Critical | Accept | P3 (`metadata_state`) |
| 9 | Retention xóa file dưới chân reader; `deleted_at` chỉ lọc 1 query | Critical | Accept | P6, P4, P5 |
| 10 | Spike S4 không phủ auth `:9996` — kho recording có thể không auth | High | Accept | P0 (S4a/S4b), P4 |
| 11 | Reconciler "path thừa → xóa" = mass-delete khi DB chớp | High | Accept | P1 |
| 12 | `ext_id`/`stream_url` không validate → traversal + SSRF | High | Accept | P1 |
| 13 | Dependency graph sai (P4 cần P2; `internal/ffmpeg` sai phase) | High | Accept | plan.md phases, P3, P5 |
| 14 | Bảng mở rộng hợp đồng tự mâu thuẫn + thiếu base path `/media` | Medium | Accept | plan.md (viết lại toàn bộ section) |
| 15 | Over-engineering: migration export_worker, advisory lock, `retention_runs`, `/retention/status`, `/playback/timeline`, `storage.Backend` 5 method, spike S5 | Medium | Accept | P0, P3, P4, P5, P6 |

**Bác 4 đề xuất của reviewer:** IP binding cho signed URL (client NAT/mobile đổi IP, hook có thể
báo IP proxy — dùng tra cứu `streamId` để revoke thay thế); `kid` + HKDF subkey per-action
(YAGNI cho POC — giữ min-entropy + preflight); fencing token đầy đủ cho export worker (vô nghĩa
sau khi cắt còn 1 worker + startup sweep); cắt rate limiting (Security cần nó để chặn brute-force
lên auth oracle — giữ, dời lên P2).

### Whole-Plan Consistency Sweep
Đã đọc lại `plan.md` + 8 phase file sau khi áp findings. Đã đồng bộ:
- Base path `/media` ở mọi định nghĩa route và mọi success criterion.
- `P4 depends [0,2,3]`, đường tới hạn `0→1→2→3→4`.
- `internal/ffmpeg` chuyển từ P5 sang P3 (P3 bước cắt clip event đã cần nó), timeout bắt buộc từ đầu.
- Bỏ `/playback/timeline` → `GET /media/recordings?merge=true`; bỏ `/retention/status` → metric.
- `storage.Backend` còn 3 method, đồng bộ ở P3 và P6.
- Spike: bỏ S5 cũ (event recording native), thêm S4b (auth `:9996`), S5 (reconnect), S6 (patch
  runtime), S7 (tên metric).
- Preflight/secret → P0, rate limit → P2, ffmpeg timeout → P3 (đều rời khỏi P7).

**Mâu thuẫn phát hiện trong sweep và đã sửa:** ba phase (P1, P2, P3) cùng khai "Create/Modify"
migration `0002`, và P5+P6 cùng đụng `0003` — xung đột file thật khi cook chạy. Đánh số lại
thành `0002`–`0006`, mỗi migration do đúng một phase sở hữu.

**Không còn mâu thuẫn chưa giải quyết.**

## Validation Log

### Session 1 — 2026-07-25
**Verification pass:** bỏ qua theo guard — `## Red Team Review` đã tồn tại với evidence
(file:line) từ 4 reviewer, và không có tag `[UNVERIFIED]` nào trong plan.
**Câu hỏi:** 7 | **Quyết định thay đổi plan:** 4 | **Xác nhận giữ nguyên:** 3

| # | Câu hỏi | Quyết định | Tác động |
|---|---|---|---|
| 1 | JWT có claim scope camera? | **Không** — JWT tối giản (`sub`,`exp`,`iss`,`aud`) | Gỡ middleware authz khỏi P1; gỡ tiêu chí 403 khỏi P1/P2/P4/P5; ghi rủi ro + điều kiện production |
| 2 | Ai duyệt 9 mở rộng hợp đồng? | **Tự duyệt** (sở hữu cả Control Plane) | P0 thêm task cập nhật `openapi-media.yaml` + `schema-media.sql`; bỏ trạng thái "chờ duyệt" |
| 3 | Có camera thật? | **Chưa** — ffmpeg loop file | Định nghĩa Done: latency <1s và khởi tạo <3s đánh dấu **chưa nghiệm thu được**; P2/P7 ghi rõ giới hạn |
| 4 | `storageType` nas/minio/s3? | **Nhận và lưu policy, ghi local, có cảnh báo** | P3 đổi 501 → accept; tách *ý định* (`recording_policies.storage_type`) khỏi *thực tế* (`recordings.storage_type='local'`) + metric mismatch |
| 5 | Segment duration | **10 phút** — giữ | Không đổi |
| 6 | TTL signed URL | **300s** — giữ | Không đổi |
| 7 | Grace period 2h + dry-run mặc định BẬT | **Giữ cả hai** | Không đổi |

**Mâu thuẫn phát hiện trong phỏng vấn:** câu 1 ban đầu trả lời "chưa biết → blocker" trong khi
câu 2 trả lời "tự làm Control Plane". Hai câu không tương thích — nếu sở hữu cả hai phía thì JWT
là quyết định, không phải ẩn số. Đã hỏi lại và chốt ở câu 1.

### Whole-Plan Consistency Sweep
Đã đọc lại `plan.md` + 8 phase file sau khi propagate 4 quyết định.

**Stale phát hiện và đã sửa:**
1. `phase-01:14` — Overview vẫn ghi "nền tảng authn + **authz**" → sửa thành authentication.
2. `phase-02:101` — bước 6 vẫn bắt đầu bằng "authz →" → sửa thành "verify JWT →".
3. `plan.md` taxonomy lỗi — `403` vẫn mô tả là "JWT không có quyền camera này" (không còn tồn
   tại) → đổi thành từ chối của `media-files`; `501` vẫn gồm `storageType` → giới hạn còn `mode`.
4. `phase-03` — tiêu chí `storageType: s3 → 501` mâu thuẫn với requirement mới → thay bằng tiêu
   chí kiểm tách bạch ý định/thực tế.

**Đã kiểm tra và xác nhận nhất quán:** không còn `middleware_authz` trong Related Code Files nào;
mọi tiêu chí 403 vì scope camera đã gỡ khỏi P1/P2/P4/P5; `403` còn lại ở `phase-05:118` là của
`media-files` (đúng ngữ cảnh); mọi số migration `0001`–`0006` khớp giữa `plan.md` và phase file;
base path `/media` nhất quán ở mọi định nghĩa route.

**Không còn mâu thuẫn chưa giải quyết.**

## Kết quả Spike P0 (2026-07-25)

Báo cáo đầy đủ: [`plans/reports/spike-260725-mediamtx-capability-report.md`](../reports/spike-260725-mediamtx-capability-report.md).
MediaMTX **v1.19.3**.

| Câu | Kết quả | Ảnh hưởng |
|---|---|---|
| S1 playback `/list`+`/get`+seek | **CÓ**; Range **KHÔNG** (`Accept-Ranges: none`) | **P4 nhánh A**. Seek phải gọi lại `/get`, player không dùng `<video src>` trần được |
| S3 hook segment-complete | **CÓ** — nhưng image mặc định là scratch | Bắt buộc tag **`1.19.3-ffmpeg`**; hook dùng **`wget`**, không phải `curl` |
| S4a query forwarding | **CÓ** | Signed URL qua query param khả thi |
| S4b auth trên `:9996` | **CÓ enforce** (401) | **Bác bỏ rủi ro kho recording lộ.** P4 nhánh A an toàn |
| S6 PATCH runtime | **CÓ** (200, giá trị đổi thật) | P3 patch record config qua API |
| S7 metrics | **KHÔNG có FPS, KHÔNG có bitrate** | Bitrate tính bằng `rate()`; **FPS phải tự đo bằng ffprobe sampler** — việc phát sinh cho P7 |

### Ba điều plan viết sai, đã sửa
1. **Trường `token` trong body hook LUÔN RỖNG** dù URL có `?token=xxx` — nó dành cho chế độ JWT
   riêng của MediaMTX. **P2 phải parse token từ chuỗi `query`.** Đọc `token` sẽ khiến mọi
   request bị từ chối một cách khó chẩn đoán.
2. **Hook dùng `wget`**, image `-ffmpeg` không có `curl`.
3. **`action` khác theo edge**: `read` cho live (webrtc/hls), `playback` cho `:9996`. Signed URL
   phải ký đúng action, nếu không token live dùng được cho playback.

### Chưa đo được — chặn phase tương ứng
- **S2 (tốc độ 2x/4x)** — cần browser thật. **Chặn P4.** Phải đo cùng ràng buộc thiếu Range.
- **S5 (cơ chế reconnect)** — camera giả *push* RTSP, camera thật được MediaMTX *pull*. Hai chế
  độ khác nhau hoàn toàn; đo bằng push là đo sai thứ. **Chặn P1.**

## Nợ kỹ thuật đã ghi nhận (từ code review P1, P2)

Đã quyết định hoãn có ý thức. Không cái nào đang lộ dữ liệu, nhưng cái nào cũng
sẽ đắt hơn nếu để tới lúc chuẩn bị production.

| # | Nợ | Phát sinh | Trả ở |
|---|---|---|---|
| 1 | **`media-files` chưa thực sự có auth.** `/internal/auth` chỉ hiểu body của MediaMTX; Caddy `forward_auth` gửi GET, body rỗng, đích trong `X-Forwarded-Uri`. Fail closed nên chưa lộ gì, nhưng snapshot/export sẽ 401 100% khi P5 chạy | P2 | **P5** |
| 2 | **Cổng MediaMTX hardcode** (8889/8888) trong khi scheme/host là config. `MEDIA_PUBLIC_SCHEME=https` cho ra URL chỉ chạy nếu TLS đúng hai cổng đó | P2 | Trước production |
| 3 | **`stream_sessions` + `signed_url_audits` phình vô hạn**, chưa có dọn dẹp, `stream_sessions` chỉ index theo `camera_id` | P2 | **P6** (gộp vào retention job) |
| 4 | **`Revoke()` không có endpoint nào gọi.** Thu hồi phiên — cơ chế cả thiết kế dựa vào — hiện chỉ làm được bằng SQL tay | P2 | P4 hoặc sớm hơn |
| 5 | **Không có `DELETE /media/cameras/{id}`.** `reapOrphans` là code nguy hiểm nhất P1 (cắt kết nối RTSP đang chạy) mà không có đường kích hoạt hợp lệ | P1 | Chưa xếp |
| 6 | `metadata` và `websocket` chưa có test | P1 | Chưa xếp |
| 7 | `code` chưa enforce `maxLength: 128`; request sai method trả 405 không theo schema `Error` | P1 | Chưa xếp |

## Câu hỏi còn mở

0. **TTL 5 phút ngắn hơn một phiên xem.** WebRTC không sao (auth một lần lúc setup),
   nhưng **HLS xác thực lại mỗi segment** — tới phút thứ 5 segment bắt đầu 401 và
   không có đường gia hạn. Cần chốt: Control Plane cấp lại khi gặp 401, hay thêm
   `POST /media/live/{streamId}/renew`? Chưa chặn phase nào vì auth hook đang tắt,
   nhưng **chặn việc bật enforcement**.

1. **Body lỗi chuẩn** cho taxonomy `400/401/404/409/507`. Chưa chốt format. Không chặn P0/P1 —
   nhưng nên chốt trước P2 để Control Plane và media-api không phân kỳ. Đề xuất: RFC 7807
   (`application/problem+json`).
2. **Khi nào có camera thật?** Ảnh hưởng thời điểm nghiệm thu được 2 mục trong Định nghĩa Done.
   Không chặn phase nào — chỉ chặn việc tuyên bố MVP hoàn thành.
