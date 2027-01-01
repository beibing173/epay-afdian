package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))
	cfg, err := loadConfig()
	if err != nil {
		slog.Error("配置有误", "error", err)
		os.Exit(1)
	}
	if err = os.MkdirAll(filepath.Dir(cfg.DBPath), 0755); err != nil {
		slog.Error("创建数据目录失败", "error", err)
		os.Exit(1)
	}
	webhookKey, err := parsePublicKey()
	if err != nil {
		slog.Error("爱发电 Webhook 公钥解析失败", "error", err)
		os.Exit(1)
	}
	st, err := openStore(cfg.DBPath)
	if err != nil {
		slog.Error("数据库打不开", "error", err)
		os.Exit(1)
	}
	defer st.close()

	client := &http.Client{Timeout: 15 * time.Second}
	s := &server{
		cfg: cfg, store: st, http: client, webhookKey: webhookKey,
		afdian: &afdianClient{userID: cfg.AfdianUserID, token: cfg.AfdianToken, baseURL: "https://ifdian.net", http: client},
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go loop(ctx, 15*time.Second, s.notifyDue)
	go loop(ctx, 5*time.Minute, s.reconcile)

	srv := &http.Server{Addr: ":" + cfg.Port, Handler: s.routes(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()

	slog.Info("易支付兼容服务已启动",
		"port", cfg.Port, "site_url", cfg.SiteURL,
		"admin", cfg.SiteURL+"/admin/", "webhook", cfg.SiteURL+"/afdian")
	if err = srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		slog.Error("服务异常退出", "error", err)
		os.Exit(1)
	}
}

func loop(ctx context.Context, interval time.Duration, fn func(context.Context)) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			fn(ctx)
		}
	}
}
