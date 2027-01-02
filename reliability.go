package main

// 可靠性：可配置间隔的自动对账与数据库快照备份、启动/异常告警、Webhook 重放。
// 所有阈值都从落库设置里读，改完不用重启容器。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"time"
)

func (s *server) recordEvent(kind, detail string) {
	s.store.addRuntimeEvent(runtimeEvent{
		ID: newID(), Kind: kind, Detail: detail, CreatedAt: time.Now().Unix(),
	})
}

// alert 往配置的 Webhook POST 一段 JSON；没配地址就只留一条本地运行事件。
func (s *server) alert(kind, detail string) {
	s.recordEvent("alert", kind+"："+detail)
	target := strings.TrimSpace(s.store.settings().AlertWebhook)
	if target == "" {
		return
	}
	if !strings.HasPrefix(target, "http://") && !strings.HasPrefix(target, "https://") {
		s.recordEvent("error", "告警地址不是 http(s)，已跳过")
		return
	}
	body, _ := json.Marshal(map[string]any{
		"kind": kind, "detail": detail, "site": s.getConfig().SiteURL,
		"time": fmtTime(time.Now().Unix(), "2006-01-02 15:04:05"),
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		s.recordEvent("error", "构造告警请求失败："+err.Error())
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.http.Do(req)
	if err != nil {
		s.recordEvent("error", "告警发送失败："+err.Error())
		slog.Warn("告警发送失败", "error", err)
		return
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	if resp.StatusCode >= 300 {
		s.recordEvent("error", "告警地址返回 "+resp.Status)
	}
}

func (s *server) bootNotice() {
	st := s.store.settings()
	s.recordEvent("boot", fmt.Sprintf("服务启动：端口 %s，站点 %s", s.getConfig().Port, s.getConfig().SiteURL))
	s.alert("服务启动", fmt.Sprintf("容器可能刚被重建或重启；自动对账每 %d 分钟，数据库备份：%s",
		st.reconcileMinutes(), backupText(st)))
}

// tickReconcile 由 30 秒的循环调用，自己按设置里的间隔决定要不要真的对账。
func (s *server) tickReconcile(ctx context.Context) {
	interval := time.Duration(s.store.settings().reconcileMinutes()) * time.Minute
	last := s.store.metaTime("last_reconcile")
	now := time.Now()
	if last > 0 && now.Sub(time.Unix(last, 0)) < interval {
		return
	}
	s.store.setMetaTime("last_reconcile", now.Unix())
	s.reconcile(ctx)
}

// tickBackup 按设置的小时数做一次 bolt 事务快照，保留设置里的份数。
func (s *server) tickBackup() {
	st := s.store.settings()
	if st.BackupHours == 0 {
		return
	}
	last := s.store.metaTime("last_backup")
	now := time.Now()
	if last > 0 && now.Sub(time.Unix(last, 0)) < st.backupInterval() {
		return
	}

	path, err := s.store.backup(st.backupKeep())
	if err != nil {
		s.recordEvent("error", "自动备份失败："+err.Error())
		s.alert("备份失败", err.Error())
		slog.Error("自动备份失败", "error", err)
		return
	}
	s.store.setMetaTime("last_backup", time.Now().Unix())
	s.recordEvent("backup", "自动备份 "+filepath.Base(path))
}

// replayWebhook 把存下来的原始正文重新走一遍回调处理逻辑。
func (s *server) replayWebhook(ctx context.Context, raw []byte, remote string) string {
	ec, em := s.processWebhook(ctx, raw, remote)
	s.logCallback("replay", "回调重放", fmt.Sprintf("ec=%d em=%s", ec, em), "", remote)
	return fmt.Sprintf("ec=%d %s", ec, em)
}
