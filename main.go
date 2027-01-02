package main

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))
	base, err := baseConfig()
	if err != nil {
		slog.Error("运行参数有误", "error", err)
		os.Exit(1)
	}
	if err = os.MkdirAll(filepath.Dir(base.DBPath), 0755); err != nil {
		slog.Error("创建数据目录失败", "error", err)
		os.Exit(1)
	}
	webhookKey, err := parsePublicKey()
	if err != nil {
		slog.Error("爱发电 Webhook 公钥解析失败", "error", err)
		os.Exit(1)
	}
	st, err := openStore(base.DBPath)
	if err != nil {
		slog.Error("数据库打不开", "error", err)
		os.Exit(1)
	}
	defer st.close()
	announcementProvider = func() string {
		set := st.settings()
		if !set.AnnouncementOn {
			return ""
		}
		return renderAnnouncement(set.Announcement)
	}

	// 已装好就读落库配置；没装过但环境变量给全了，就无人值守跳过向导。
	ic, installed, err := st.installConfig()
	if err != nil {
		slog.Error("读取安装配置失败", "error", err)
		os.Exit(1)
	}
	if !installed {
		if fromEnv, ok := configFromEnv(base); ok {
			if err = validateInstall(fromEnv); err != nil {
				slog.Error("环境变量预置配置有误", "error", err)
				os.Exit(1)
			}
			fromEnv.InstalledAt = time.Now().Unix()
			if err = st.saveInstallConfig(&fromEnv); err != nil {
				slog.Error("保存预置配置失败", "error", err)
				os.Exit(1)
			}

			ic, installed = fromEnv, true
			slog.Info("检测到环境变量预置配置，跳过安装向导")
		}
	}
	cfg := base
	if installed {
		cfg = ic.apply(base)
	}

	client := &http.Client{Timeout: 15 * time.Second}
	s := &server{
		cfg: cfg, store: st, http: client, webhookKey: webhookKey,
		callbackHTTP: outboundClient(os.Getenv("NOTIFY_ALLOW_PRIVATE") == "1"),
		afdian:       cfg.newAfdian(client),
	}
	s.installed.Store(installed)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var workers sync.WaitGroup
	start := func(fn func()) {
		workers.Add(1)
		go func() { defer workers.Done(); fn() }()
	}
	schedule := func(interval time.Duration, fn func(context.Context)) {
		start(func() {
			loop(ctx, interval, func(c context.Context) {
				if s.installed.Load() {
					fn(c)
				}
			})
		})
	}
	schedule(15*time.Second, s.notifyDue)
	schedule(30*time.Second, s.tickReconcile)
	schedule(30*time.Second, func(context.Context) { s.tickBackup() })

	srv := &http.Server{
		Addr:              net.JoinHostPort(os.Getenv("BIND_HOST"), cfg.Port),
		Handler:           s.routes(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       20 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       90 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	if installed {
		start(s.bootNotice)
		slog.Info("易支付兼容服务已启动",
			"port", cfg.Port, "site_url", cfg.SiteURL,
			"admin", cfg.SiteURL+"/admin/", "webhook", cfg.SiteURL+"/afdian")
	} else {
		slog.Info("等待完成安装引导", "port", cfg.Port,
			"setup", "http://127.0.0.1:"+cfg.Port+"/setup")
	}
	done := make(chan error, 1)
	go func() { done <- srv.ListenAndServe() }()
	select {
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		if e := srv.Shutdown(shutdown); e != nil {
			_ = srv.Close()
		}
		cancel()
		err = <-done
	case err = <-done:
		stop()
	}
	workers.Wait()
	if err != nil && err != http.ErrServerClosed {
		slog.Error("服务异常退出", "error", err)
		s.alert("服务异常退出", err.Error())
		st.close()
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
