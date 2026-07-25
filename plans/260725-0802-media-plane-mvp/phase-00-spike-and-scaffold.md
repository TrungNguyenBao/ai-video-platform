---
phase: 0
title: "Spike & Scaffold"
status: pending
priority: P1
dependencies: []
---

# Phase 0: Spike & Scaffold

## Overview
Đo **năng lực thật** của MediaMTX trước khi viết dòng code nghiệp vụ nào, chốt hợp đồng
topology host↔container, và dựng skeleton chạy được. Kết quả spike quyết định kiến trúc P3/P4.

## Tại sao spike trước
CLAUDE.md cảnh báo: "Kiểm tra thật khả năng MediaMTX cho playback 2x/4x & event recording sớm
(Sprint 0–1), có fallback nếu chưa hỗ trợ." Ngoài ra red team chỉ ra plan cũ khẳng định ~8
config key và 4 API surface của MediaMTX mà chưa cái nào được kiểm chứng.

## Requirements

### Spike — trả lời bằng số/log/curl output, KHÔNG bằng trích docs

| # | Câu hỏi | Cách đo | Nếu "không" |
|---|---|---|---|
| S1 | Playback server `:9996` có `/list` và `/get?path&start&duration&format`? Seek giữa recording đúng không? HTTP Range hoạt động? | curl vào MediaMTX đang record camera giả | P4 nhánh B (tự sinh HLS VOD) |
| S2 | Tốc độ 2x/4x làm ở đâu? | Phát MP4 từ `/get` trong `<video>`, `playbackRate=4`. Đo giật/desync | P4 nhánh C (ffmpeg `setpts`) — **phải đo CPU trước khi cam kết** |
| S3 | Có hook báo segment đóng? (`runOnRecordSegmentCreate`/`Complete`) **Và image có chạy nổi hook không?** | Cấu hình hook; kiểm tra image MediaMTX có shell/curl. Nếu không, thử hook gọi binary tĩnh hoặc dùng nhánh B | P3 nhánh B (fsnotify) |
| S4a | Auth hook (`authMethod: http`) trên **`:8889` WebRTC và `:8888` HLS** — forward query string không? **Ghi nguyên văn body** hook gửi | Endpoint test log toàn bộ request body khi browser mở `?token=xxx` | P2 fallback token-in-path |
| S4b | **Auth hook trên `:9996` playback server** — có gọi hook không? Request không token / token camera khác có bị từ chối không? | curl `:9996/get` không token, và với token camera B | **Chặn P4 nhánh A.** Nếu `:9996` không auth → kho recording lộ hoàn toàn, bắt buộc nhánh B |
| S5 | MediaMTX reconnect nguồn RTSP thế nào khi `sourceOnDemand: false`? Cadence bao nhiêu? Config key nào điều khiển? | Kill nguồn ffmpeg, đọc log MediaMTX, đo thời gian tới lần retry và tới lúc phục hồi | P1 phải tự implement reconnect (watchdog + recreate path) |
| S6 | Patch runtime per-path qua `:9997` có hoạt động? (`record`, `recordPath`, `recordSegmentDuration`, `recordFormat`, `authHTTPExclude`) | `POST /v3/config/paths/patch` rồi `GET /v3/paths/list` verify | P3 phải ghi file config + reload thay vì patch API |
| S7 | `:9998/metrics` có FPS/bitrate/viewer per-path? Tên metric chính xác? | curl `:9998/metrics`, ghi lại tên metric | P7 phải tự đo bằng ffprobe định kỳ |

**Bỏ câu hỏi cũ "MediaMTX có event recording native không?"** — P3 đã quyết định cắt clip từ
continuous bất kể câu trả lời, nên đo cũng không đổi thiết kế.

### Hợp đồng topology (chốt ở phase này, xem `plan.md`)
- Mount `${STORAGE_ROOT}:/recordings` vào MediaMTX container.
- media-api mở 2 port: **`:8080`** public (`/media/*`), **`:8081`** nội bộ
  (`/internal/*`, `/metrics`, `/healthz`, `/readyz`).
- MediaMTX gọi `:8081` qua `host.docker.internal` (`extra_hosts: ["host.docker.internal:host-gateway"]`).
- `storage/pathmap.go`: `ToHost(containerPath) (string, error)` / `ToContainer(hostPath)`.
  `ToHost` chạy `filepath.EvalSymlinks` + kiểm tra prefix `STORAGE_ROOT`, sai → error.
- **Verify vòng tròn**: hook gửi path container → `ToHost` → `ffprobe` mở được. Đây là success criterion S3.

### Cập nhật contract (**mới — Validation Session 1**)
<!-- Updated: Validation Session 1 - tự duyệt contract, phải đồng bộ 2 file nguồn sự thật -->
9 mở rộng hợp đồng đã được duyệt. CLAUDE.md chỉ định `openapi-media.yaml` + `schema-media.sql`
là nguồn sự thật; để chúng lệch với thứ đang chạy là tự tạo mâu thuẫn cho mọi phase sau.

- Cập nhật `openapi-media.yaml`: base path `/media`, thêm `PUT /cameras/{cameraId}`,
  `POST /recordings/event`, `GET /ws`, param `merge` trên `/recordings`, param `deleteStatus`,
  và **taxonomy lỗi** (`400/401/404/409/507`) — file hiện chỉ định nghĩa `200/201/202/204`.
- Cập nhật `schema-media.sql` để phản ánh trạng thái sau `0006`, HOẶC thêm ghi chú đầu file trỏ
  tới `migrations/`. Chọn một, không để mơ hồ.
- **Không** cập nhật ở P0 các cột mà phase sau mới tạo — chỉ ghi rõ chúng thuộc migration nào.

### Scaffold
- `git init` (repo **chưa** là git repo).
- `.gitignore` cho Go — `.gitignore` hiện tại là của Next.js/Flutter, sai stack, và có dòng
  `plans/**/*` khiến plan này bị ignore.
- `go.mod` Go 1.23+, cây thư mục theo CLAUDE.md.
- Compose: `mediamtx` (pin version), `postgres:16`, **`media-files`** (Caddy).
- `TZ=UTC` cho mọi container **và** cho service Go trên host.
- Migration runner + `0001_init.sql` (= `schema-media.sql` nguyên bản).
- `/healthz` + `/readyz`.

### `media-files` — server byte cho snapshot/export
MediaMTX không serve file tùy ý. Snapshot JPEG và export MP4 cần server riêng, nếu không
`storage.Backend.SignedURL` trỏ vào hư không và ai đó sẽ "tạm" thêm file handler vào media-api,
phá vỡ ranh giới byte.

Caddy read-only trên `STORAGE_ROOT`, `forward_auth` về `:8081/internal/auth`:
```
:8890 {
  root * /srv/media
  forward_auth host.docker.internal:8081 {
    uri /internal/auth
    copy_headers X-Media-Path
  }
  file_server { browse off }   # KHÔNG autoindex
}
```
Namespace phục vụ chỉ gồm `snapshots/` và `exports/` — **không** mount cây `recordings/`.

### Secret hygiene (dời lên đây vì compose sinh ở phase này)
- `SIGNING_SECRET`, `INTERNAL_HOOK_SECRET`: tối thiểu 32 byte ngẫu nhiên.
- Preflight từ chối khởi động nếu giá trị là placeholder (`changeme`, rỗng, < 32 byte).
- `.env` không commit; `.env.example` chỉ có placeholder rõ ràng là placeholder.

## Architecture

```
cmd/media-api/main.go
api/          router (stdlib ServeMux Go 1.22+), 2 mux: public /media, internal
gateway/      MediaMTX control API client (:9997)
stream/ live/ playback/ recording/ snapshot/ export/
storage/      Backend interface + localdisk + pathmap.go
metadata/     pgx repositories
websocket/ auth/ metrics/ monitoring/ config/ internal/
migrations/   0001_init.sql (P0) … 0006 — mỗi phase sở hữu đúng một file, xem plan.md
deploy/       docker-compose.yml, mediamtx.yml, Caddyfile
tests/
```

Thư viện: `pgx/v5`, `golang-jwt/jwt/v5`, `coder/websocket`, `prometheus/client_golang`.
Router dùng stdlib `net/http` — 10 endpoint không đáng thêm dependency.

## Related Code Files
- Create: `go.mod`, `.gitignore` (Go), `Makefile`
- Create: `cmd/media-api/main.go`, `config/config.go`, `monitoring/health.go`
- Create: `storage/pathmap.go`
- Create: `metadata/db.go`, `migrations/0001_init.sql`
- Create: `deploy/docker-compose.yml`, `deploy/mediamtx.yml`, `deploy/Caddyfile`, `.env.example`
- Create: `plans/reports/spike-260725-mediamtx-capability-report.md`

Env: `DB_DSN`, `MEDIAMTX_API_URL`, `MEDIAMTX_PUBLIC_HOST`, `MEDIA_FILES_PUBLIC_HOST`,
`JWT_PUBLIC_KEY_PATH`, `JWT_ISSUER`, `JWT_AUDIENCE`, `SIGNING_SECRET`, `INTERNAL_HOOK_SECRET`,
`STORAGE_ROOT`, `STORAGE_CONTAINER_ROOT`, `HTTP_ADDR`, `INTERNAL_ADDR`, `TZ=UTC`.

## Implementation Steps
1. Cài Go 1.23+ (`winget install GoLang.Go`), verify.
2. `git init`; `.gitignore` cho Go.
3. `go mod init`, cây thư mục.
4. `deploy/mediamtx.yml` + camera giả: `ffmpeg` loop file có `drawtext` timestamp mili-giây
   (dùng lại để đo latency ở P2).
5. `docker compose up` — mediamtx + postgres + media-files.
6. Chạy **S1–S7**, ghi bằng chứng thật vào spike report.
7. `config/`, `metadata/db.go`, `storage/pathmap.go`, migration runner, health endpoints.
8. Preflight checks + secret validation.
9. Spike report kết luận: nhánh nào cho P3 (A/B), nhánh nào cho P4 (A/B/C), cơ chế reconnect
   cho P1, tên metric cho P7.
10. Cập nhật `openapi-media.yaml` + `schema-media.sql` theo 9 mở rộng đã duyệt.

## Success Criteria
- [ ] `go version` ≥ 1.23; `git status` chạy được; plan files **không** bị gitignore.
- [ ] `docker compose up` khởi động mediamtx + postgres + media-files không lỗi.
- [ ] Camera giả publish RTSP, xem được qua WebRTC trên browser.
- [ ] Spike report trả lời **cả 7** câu (S1, S2, S3, S4a, S4b, S5, S6, S7) bằng bằng chứng thật.
- [ ] **S4b có kết luận dứt khoát**: `:9996` có enforce auth hook hay không, kèm curl output
      của request không-token bị từ chối (hoặc bằng chứng nó KHÔNG bị từ chối).
- [ ] **Vòng tròn path**: hook gửi path container → `ToHost()` → `ffprobe` đọc được file. Có log.
- [ ] MediaMTX container gọi được `host.docker.internal:8081/healthz`.
- [ ] Request tới `:8081/internal/*` thiếu `X-Internal-Secret` → 401.
- [ ] Khởi động với `SIGNING_SECRET=changeme` → service **từ chối start**, log lý do.
- [ ] `GET /media/healthz`... (health nằm ở `:8081`, không prefix) → `:8081/healthz` 200;
      `/readyz` 503 khi DB down.
- [ ] `0001_init.sql` apply sạch, 5 bảng tồn tại, `SHOW timezone` = UTC.
- [ ] Spike report ghi rõ nhánh chọn cho P3 và P4.
- [ ] `openapi-media.yaml` chứa base path `/media` + 9 mở rộng đã duyệt + taxonomy lỗi.
- [ ] `schema-media.sql` khớp trạng thái sau migration (hoặc có ghi chú trỏ `migrations/`).

## Risk Assessment
- **Spike bị rút gọn thành đọc docs** → vô hiệu hóa toàn bộ mục đích. Success criteria bắt buộc
  bằng chứng thật (curl output, log, số đo).
- **S4b cho kết quả xấu** (`:9996` không auth) → P4 buộc đi nhánh B. Biết sớm ở đây rẻ hơn
  nhiều so với biết ở P4.
- **`host.docker.internal` không hoạt động** trên setup Docker cụ thể → fallback: chạy media-api
  trong container luôn, hoặc dùng IP bridge tĩnh. Quyết định ngay ở phase này, không để trôi.
- **Không có camera thật** (xác nhận Validation Session 1) → ffmpeg loop đủ cho **S1–S7**, vì cả
  7 câu đều đo năng lực MediaMTX chứ không đo chất lượng nguồn. Nhưng **S5 (reconnect) kém đại
  diện**: kill tiến trình ffmpeg khác với camera reboot / mạng chập chờn / credential hết hạn.
  Ghi rõ giới hạn này trong spike report; đo lại khi có camera thật.
