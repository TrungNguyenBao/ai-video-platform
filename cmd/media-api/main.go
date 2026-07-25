// Command media-api là control plane của media platform.
//
// Nó cấp signed URL, quản lý metadata và điều khiển MediaMTX. Nó KHÔNG BAO GIỜ
// phục vụ byte video/ảnh — byte đi thẳng browser ⇄ MediaMTX (live/playback)
// hoặc browser ⇄ media-files (snapshot/export).
//
// Hai listener:
//
//	:8080  public   — /media/*, Control Plane gọi bằng JWT
//	:8081  internal — /internal/*, /metrics, /healthz, /readyz
//
// Listener nội bộ bind 0.0.0.0 chứ không phải loopback: MediaMTX chạy trong
// container nên không tới được loopback của host. Bảo vệ bằng X-Internal-Secret,
// không bằng network binding.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ai-retail/ai-video-platform/api"
	"github.com/ai-retail/ai-video-platform/auth"
	"github.com/ai-retail/ai-video-platform/config"
	"github.com/ai-retail/ai-video-platform/gateway"
	"github.com/ai-retail/ai-video-platform/live"
	"github.com/ai-retail/ai-video-platform/metadata"
	"github.com/ai-retail/ai-video-platform/monitoring"
	"github.com/ai-retail/ai-video-platform/recording"
	"github.com/ai-retail/ai-video-platform/storage"
	"github.com/ai-retail/ai-video-platform/websocket"
)

func main() {
	if err := run(); err != nil {
		slog.Error("media-api dừng do lỗi", "err", err)
		os.Exit(1)
	}
}

func run() error {
	// Toàn hệ thống chạy UTC. Đặt trước mọi thứ khác để không có timestamp nào
	// được tạo ở local time. Xem plan: lệch timezone → expires_at sai →
	// retention xoá sớm → mất dữ liệu không hồi phục.
	time.Local = time.UTC

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	cfg, err := config.Load()
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// --- Preflight: fail fast trước khi mở cổng ---
	pathMapper, err := storage.NewPathMapper(cfg.StorageRoot, cfg.StorageContainerRoot)
	if err != nil {
		return fmt.Errorf("preflight ánh xạ đường dẫn: %w", err)
	}

	db, err := metadata.Open(ctx, cfg.DBDSN)
	if err != nil {
		return fmt.Errorf("preflight Postgres: %w", err)
	}
	defer db.Close()

	if err := db.VerifyUTC(ctx); err != nil {
		return fmt.Errorf("preflight timezone: %w", err)
	}

	applied, err := metadata.Migrate(ctx, db)
	if err != nil {
		return fmt.Errorf("migration: %w", err)
	}
	if len(applied) > 0 {
		slog.Info("đã áp dụng migration", "versions", applied)
	} else {
		slog.Info("schema đã ở phiên bản mới nhất")
	}

	verifier, err := auth.NewVerifier(cfg.JWTPublicKeyPath, cfg.JWTIssuer, cfg.JWTAudience)
	if err != nil {
		return fmt.Errorf("preflight JWT: %w", err)
	}

	mtx := gateway.NewClient(cfg.MediaMTXAPIURL)
	if err := mtx.Ping(ctx); err != nil {
		return fmt.Errorf("preflight MediaMTX: %w", err)
	}

	if len(cfg.CameraHostAllowlist) == 0 {
		slog.Warn("CAMERA_HOST_ALLOWLIST rỗng: stream_url được phép trỏ tới mọi host " +
			"công cộng. Loopback và link-local vẫn bị chặn. Đặt allowlist trước production.")
	}

	slog.Info("preflight xong",
		"storage_host_root", pathMapper.HostRoot(),
		"storage_container_root", pathMapper.ContainerRoot(),
		"mediamtx_api", cfg.MediaMTXAPIURL,
		"camera_allowlist_cidrs", len(cfg.CameraHostAllowlist),
	)

	signer, err := auth.NewSignedURLSigner(cfg.SigningSecret)
	if err != nil {
		return fmt.Errorf("preflight signed URL: %w", err)
	}
	if cfg.MediaPublicScheme != "https" {
		slog.Warn("MEDIA_PUBLIC_SCHEME là http: token signed URL đi trong query string "+
			"nên sẽ lộ trên đường truyền. Production phải dùng https.",
			"scheme", cfg.MediaPublicScheme)
	}

	// --- Reconciler ---
	hub := websocket.NewHub()
	camerasRepo := metadata.NewCamerasRepo(db)
	sessionsRepo := metadata.NewSessionsRepo(db)
	policiesRepo := metadata.NewRecordingPoliciesRepo(db)

	// Reconciler cũng hội tụ cờ record: handler policy chỉ ghi ý định vào DB.
	reconciler := gateway.NewReconciler(
		mtx, camerasRepo, recording.NewRecordStateSource(policiesRepo), hub.PublishFunc())

	// Nạp trạng thái đã biết để restart không phát lại event cho mọi camera.
	if err := reconciler.SeedFromDB(ctx); err != nil {
		return fmt.Errorf("nạp trạng thái camera: %w", err)
	}

	reconcilerDone := make(chan struct{})
	go func() {
		defer close(reconcilerDone)
		reconciler.Run(ctx)
	}()

	// --- Listener nội bộ ---
	health := monitoring.NewHealth(map[string]monitoring.Checker{"postgres": db})
	internalMux := http.NewServeMux()
	internalMux.HandleFunc("GET /healthz", health.LivenessHandler())
	internalMux.HandleFunc("GET /readyz", health.ReadinessHandler())

	// /internal/* — chỉ MediaMTX và media-files (Caddy) gọi. Bảo vệ bằng shared
	// secret, KHÔNG bằng network binding: listener phải bind 0.0.0.0 để container
	// khác tới được, nên "chỉ mạng nội bộ" là giả định chứ không phải kiểm soát.
	//
	// Không ràng buộc method: MediaMTX auth hook gửi POST, còn Caddy forward_auth
	// gửi GET. Khoá cứng POST khiến Caddy nhận 405 thay vì 401 — vẫn fail-closed
	// nhưng che mất nguyên nhân thật khi chẩn đoán.
	//
	// KHÔNG bọc RateLimit ở đây. HLS xác thực lại mỗi segment và mỗi part, và mọi
	// lời gọi hợp lệ đến từ đúng một container — giới hạn theo IP sẽ thoái hoá
	// thành một bucket toàn cục rồi từ chối chính luồng xem hợp lệ, mà MediaMTX
	// hiểu mọi non-200 là CẤM. Handler tự giới hạn theo số lần THẤT BẠI.
	internalMux.Handle("/internal/auth", api.RequireInternalSecret(
		cfg.InternalHookSecret,
		api.NewInternalAuthHandler(signer, sessionsRepo),
	))

	// --- Listener public ---
	liveIssuer := live.NewIssuer(
		camerasRepo, sessionsRepo, signer, reconciler.Liveness(),
		cfg.MediaPublicScheme, cfg.MediaMTXPublicHost, cfg.LiveURLTTL,
	)

	publicMux := api.NewPublicMux(api.PublicDeps{
		Verifier:          verifier,
		Cameras:           api.NewCamerasHandler(camerasRepo, cfg.CameraHostAllowlist),
		Live:              api.NewLiveHandler(liveIssuer),
		RecordingPolicies: api.NewRecordingPoliciesHandler(policiesRepo),
		WS:                hub.Handler(),
	})

	internalSrv := newServer(cfg.InternalAddr, internalMux)
	publicSrv := newServer(cfg.HTTPAddr, publicMux)

	errCh := make(chan error, 2)
	go serve(internalSrv, "internal", errCh)
	go serve(publicSrv, "public", errCh)

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		slog.Info("nhận tín hiệu dừng, bắt đầu graceful shutdown")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()

	// Thứ tự cố định, không phải map: public phải drain TRƯỚC để ngừng nhận việc
	// mới, rồi mới tới internal (health/auth hook vẫn cần phục vụ trong lúc drain).
	var shutdownErr error
	for _, s := range []struct {
		name string
		srv  *http.Server
	}{
		{"public", publicSrv},
		{"internal", internalSrv},
	} {
		if err := s.srv.Shutdown(shutdownCtx); err != nil {
			slog.Error("shutdown không sạch", "server", s.name, "err", err)
			shutdownErr = err
		}
	}

	// Đợi reconciler dừng hẳn: nó có thể đang ghi last_state hoặc gọi MediaMTX.
	// Thoát khi nó còn chạy sẽ để lại thao tác dở giữa chừng.
	select {
	case <-reconcilerDone:
	case <-shutdownCtx.Done():
		slog.Warn("reconciler chưa dừng kịp trong thời gian shutdown")
	}
	slog.Info("media-api đã dừng")
	return shutdownErr
}

func newServer(addr string, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
}

func serve(srv *http.Server, name string, errCh chan<- error) {
	slog.Info("HTTP server đang lắng nghe", "server", name, "addr", srv.Addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		errCh <- fmt.Errorf("%s server: %w", name, err)
	}
}
