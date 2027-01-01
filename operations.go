package main

// 后台运维页：疑似订单人工认领、数据库备份与运行事件、告警配置测试。

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"
)

func (s *server) adminSuspects(w http.ResponseWriter, r *http.Request) {
	msg := ""
	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		f := r.PostForm
		id := f.Get("id")
		switch f.Get("action") {
		case "claim":
			if err := s.claimSuspect(id, f.Get("out_trade_no")); err != nil {
				msg = `<div class="badbox">认领失败：` + esc(err.Error()) + `</div>`
			} else {
				msg = `<div class="okbox">已人工认领并入账，商户 notify_url 会自动收到通知。</div>`
			}
		case "ignore":
			if c, err := s.store.suspect(id); err == nil && c.Status == "pending" {
				c.Status, c.HandledAt = "ignored", time.Now().Unix()
				_ = s.store.addSuspect(c)
				msg = `<div class="note">已忽略。</div>`
			}
		}
	}
	rows := [][]string{}
	pending := 0
	for _, c := range s.store.suspects() {
		action := "—"
		if c.Status == "pending" {
			pending++
			action = fmt.Sprintf(`<form method="post" style="white-space:nowrap">
<input type="hidden" name="id" value="%s">
<input name="out_trade_no" value="%s" placeholder="商户订单号" style="width:150px;display:inline-block">
<button class="btn compact" name="action" value="claim">认领入账</button>
<button class="btn compact ghost" name="action" value="ignore">忽略</button></form>`,
				esc(c.ID), esc(c.OutTradeNo))
		}
		rows = append(rows, []string{
			time.Unix(c.CreatedAt, 0).Format("01-02 15:04"),
			esc(c.AfdianTradeNo), esc(c.OutTradeNo), esc(c.PID),
			"¥" + esc(c.Got), "¥" + esc(prefix(c.Expect, 20)),
			esc(prefix(c.Reason, 160)), esc(prefix(c.Remark, 60)), esc(c.Status), action,
		})
	}
	top := ""
	if pending == 0 {
		top = `<div class="okbox"><b>✅ 目前没有待处理的疑似订单</b><br>金额、备注、订单号对不上的付款会自动登记到这里，不会默默丢掉。</div>`
	} else {
		top = fmt.Sprintf(`<div class="badbox"><b>⚠️ 有 %d 笔付款没对上号</b><br>核对爱发电后台确认钱确实到账后，在「操作」列填上对应的商户订单号点「认领入账」；认领会绕过金额/备注校验直接入账并通知商户，请务必先核实。</div>`, pending)
	}
	adminPage(w, "疑似订单", `<h1>疑似订单</h1><div class="sub">自动对不上号的付款单独列出来，由人核对后认领</div>`+msg+top+
		`<div class="note">常见原因：买家在爱发电自选金额页改了金额、备注确认开着但备注没填对、付款没走本平台收银台导致 custom_order_id 丢失。已入账的订单会自动把对应疑似单标为 claimed。</div>`+
		table([]string{"时间", "爱发电订单号", "custom_order_id", "商户", "爱发电金额", "本地期望", "不匹配原因", "备注", "状态", "操作"}, rows))
}

func (s *server) adminRuntime(w http.ResponseWriter, r *http.Request) {
	msg := ""
	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		switch r.PostForm.Get("action") {
		case "backup":
			path, err := s.store.backup(s.store.settings().backupKeep())
			if err != nil {
				s.recordEvent("error", "手动备份失败："+err.Error())
				msg = `<div class="badbox">备份失败：` + esc(err.Error()) + `</div>`
			} else {
				s.recordEvent("backup", "手动备份 "+filepath.Base(path))
				msg = `<div class="okbox">备份完成：<code>` + esc(filepath.Base(path)) + `</code></div>`
			}
		case "alert_test":
			s.alert("告警测试", "这是一条来自「运行与备份」页的测试告警")
			msg = `<div class="note">测试告警已发出；没配告警地址就只会记一条本地运行事件。</div>`
		}
	}
	st := s.store.settings()
	lastReconcile, lastBackup := s.store.metaTime("last_reconcile"), s.store.metaTime("last_backup")
	fmtTime := func(v int64) string {
		if v == 0 {
			return "尚未执行"
		}
		return time.Unix(v, 0).Format("2006-01-02 15:04:05")
	}
	backupRows := [][]string{}
	for _, b := range s.store.backups() {
		backupRows = append(backupRows, []string{esc(b)})
	}
	eventRows := [][]string{}
	for _, e := range s.store.runtimeEvents() {
		if len(eventRows) >= 100 {
			break
		}
		eventRows = append(eventRows, []string{
			time.Unix(e.CreatedAt, 0).Format("01-02 15:04:05"), esc(e.Kind), esc(prefix(e.Detail, 200)),
		})
	}
	alertState := "未配置"
	if strings.TrimSpace(st.AlertWebhook) != "" {
		alertState = "已配置（启动、备份失败、对账连续失败、服务异常退出时推送）"
	}
	adminPage(w, "运行与备份", fmt.Sprintf(`<h1>运行与备份</h1><div class="sub">数据库是单机单文件，这里的备份和告警就是兜底</div>%s
<div class="stats">
<div class="stat"><div class="k">自动对账</div><div class="v">%d<small> 分钟</small></div></div>
<div class="stat"><div class="k">自动备份</div><div class="v">%s</div></div>
<div class="stat"><div class="k">备份保留</div><div class="v">%d<small> 份</small></div></div>
<div class="stat"><div class="k">告警</div><div class="v" style="font-size:15px">%s</div></div>
</div>
<h2>当前状态</h2>
%s
<h2>手动操作</h2>
<div class="formcard">
<form method="post" style="display:inline-block;margin-right:12px"><input type="hidden" name="action" value="backup">
<button class="btn compact" type="submit">立即备份数据库</button></form>
<form method="post" style="display:inline-block"><input type="hidden" name="action" value="alert_test">
<button class="btn compact ghost" type="submit">发一条测试告警</button></form>
</div>
<div class="note">备份放在数据卷的 <code>backups/</code> 目录（和 epay.db 同层），容器重建不会丢；真正的灾难恢复还要把数据卷单独拷到别处。改间隔、保留份数和告警地址去「全局设置」。</div>
<h2>已有备份（%d）</h2>
%s
<h2>最近运行事件</h2>
%s`,
		msg, st.reconcileMinutes(), backupText(st), st.backupKeep(), esc(alertState),
		table([]string{"项目", "值"}, [][]string{
			{"上次自动对账", esc(fmtTime(lastReconcile))},
			{"上次自动备份", esc(fmtTime(lastBackup))},
			{"数据库路径", `<code>` + esc(s.store.db.Path()) + `</code>`},
		}),
		len(backupRows),
		table([]string{"备份文件"}, backupRows),
		table([]string{"时间", "类型", "详情"}, eventRows)))
}

func backupText(st settings) string {
	if st.BackupHours == 0 {
		return "关闭"
	}
	return fmt.Sprintf("%d 小时", st.BackupHours)
}

// replayWebhookAction 给回调诊断页的 POST 用，抽出避免 diagnose.go 再引一堆包。
func (s *server) replayWebhookAction(r *http.Request, id string) {
	if ev, err := s.store.webhookEvent(id); err == nil {
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		res := s.replayWebhook(ctx, []byte(ev.Raw), r.RemoteAddr)
		cancel()
		s.logCallback("replay", "回调重放完成", res+"（事件 "+id+"）", "", r.RemoteAddr)
	}
}
