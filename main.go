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
	ic, installed := st.installConfig()
	if !installed {
		if fromEnv, ok := configFromEnv(base); ok {
			if err = validateInstall(fromEnv); err != nil {
				slog.Error("环境变量预置配置有误", "error", err)
				os.Exit(1)
			}
			fromEnv.InstalledAt = time.Now().Unix()
			if err = st.saveInstallConfig(fromEnv); err != nil {
				slog.Error("保存预置配置失败", "error", err)
				os.Exit(1)
			}
			_ = st.saveSettings(settings{GlobalFeeRate: fromEnv.GlobalFeeRate})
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
		afdian: cfg.newAfdian(client),
	}
	s.installed.Store(installed)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// 没安装时不跑任何后台任务，避免空凭证去打扰爱发电。
	go loop(ctx, 15*time.Second, func(c context.Context) {
		if s.installed.Load() {
			s.notifyDue(c)
		}
	})
	// 30 秒醒一次检查该不该跑，间隔从落库设置读，改设置无需重启容器。
	go loop(ctx, 30*time.Second, func(c context.Context) {
		if !s.installed.Load() {
			return
		}
		s.tickReconcile(c)
		s.tickBackup()
	})

	srv := &http.Server{Addr: ":" + cfg.Port, Handler: s.routes(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()

	if installed {
		go s.bootNotice()
		slog.Info("易支付兼容服务已启动",
			"port", cfg.Port, "site_url", cfg.SiteURL,
			"admin", cfg.SiteURL+"/admin/", "webhook", cfg.SiteURL+"/afdian")
	} else {
		slog.Info("等待完成安装引导", "port", cfg.Port,
			"setup", "http://127.0.0.1:"+cfg.Port+"/setup")
	}
	if err = srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		slog.Error("服务异常退出", "error", err)
		s.alert("服务异常退出", err.Error())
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
