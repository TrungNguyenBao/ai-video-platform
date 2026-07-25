# ai-video-platform — Media Plane
# Chạy được trên Git Bash / WSL / Linux. Trên PowerShell dùng lệnh go trực tiếp.

GO      ?= go
BIN     ?= bin/media-api
PKG     := ./...

.PHONY: help tidy build run test test-race vet fmt check up down logs clean

help:
	@echo "tidy      - go mod tidy (sinh go.sum)"
	@echo "build     - build media-api vào $(BIN)"
	@echo "run       - chạy media-api (cần .env)"
	@echo "test      - chạy unit test"
	@echo "test-race - chạy test kèm race detector"
	@echo "vet       - go vet"
	@echo "check     - fmt + vet + test (chạy trước khi commit)"
	@echo "up        - docker compose up -d (mediamtx, postgres, media-files)"
	@echo "down      - docker compose down"
	@echo "logs      - theo dõi log các container"

tidy:
	$(GO) mod tidy

build:
	$(GO) build -o $(BIN) ./cmd/media-api

run:
	$(GO) run ./cmd/media-api

test:
	$(GO) test $(PKG)

test-race:
	$(GO) test -race $(PKG)

vet:
	$(GO) vet $(PKG)

fmt:
	$(GO) fmt $(PKG)

# Cổng chất lượng trước khi commit. gofmt -l phải rỗng, nếu không là fail.
check:
	@test -z "$$(gofmt -l . | grep -v '^vendor/')" || (echo "gofmt phát hiện file chưa format:"; gofmt -l .; exit 1)
	$(GO) vet $(PKG)
	$(GO) test $(PKG)

up:
	docker compose --project-directory . -f deploy/docker-compose.yml up -d

down:
	docker compose --project-directory . -f deploy/docker-compose.yml down

logs:
	docker compose --project-directory . -f deploy/docker-compose.yml logs -f

clean:
	rm -rf bin/
