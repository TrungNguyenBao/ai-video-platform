# media-api — control plane của media platform.
#
# Chạy trong container (không phải native trên host) vì hai lý do:
#  1. Cùng network với MediaMTX → auth hook và record hook gọi được bằng service
#     name, không cần host.docker.internal.
#  2. Cùng bind mount → STORAGE_ROOT == STORAGE_CONTAINER_ROOT, không còn lệch
#     không gian tên đường dẫn giữa MediaMTX và media-api.
#
# Hai điểm này loại bỏ cả lớp lỗi mà kiến trúc host-native tạo ra.

FROM golang:1.23 AS build
WORKDIR /src

# Copy manifest trước để layer download dependency được cache riêng.
COPY go.mod go.sum ./
RUN go mod download

COPY . .
# CGO tắt → binary tĩnh, chạy được trên alpine mà không cần glibc.
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" \
    -o /out/media-api ./cmd/media-api

FROM alpine:3.21
# ffmpeg mang theo cả ffprobe. media-api cần cả hai:
#   ffprobe — trích metadata segment (P3)
#   ffmpeg  — cắt clip event (P3), snapshot + export (P5)
RUN apk add --no-cache ffmpeg ca-certificates tzdata \
    && adduser -D -u 10001 mediaapi

COPY --from=build /out/media-api /usr/local/bin/media-api

# Toàn hệ thống chạy UTC — lệch timezone làm expires_at sai và retention xoá sớm.
ENV TZ=UTC

USER mediaapi
ENTRYPOINT ["/usr/local/bin/media-api"]
