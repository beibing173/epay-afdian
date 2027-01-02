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
			if err := s.claimSuspect(id, f.Get("trade_no"), f.Get("override") == "on"); err != nil {
				msg = `<div class="badbox">认领失败：` + esc(err.Error()) + `</div>`
			} else {
				msg = `<div class="okbox">已人工认领并入账，商户 notify_url 会自动收到通知。</div>`
			}
		case "ignore":
			if err := s.store.ignoreSuspect(id); err != nil {
				msg = "<div class=badbox>" + esc(err.Error()) + "</div>"
			} else {
				msg = `<div class="note">已忽略。</div>`
			}
		}
	}
	rows := [][]string{}
	pending := 0
	for _, c := range s.store.suspects() {
		action := esc(c.ClaimedTradeNo)
		if c.Status == "pending" {
			pending++
			action = fmt.Sprintf(`<form method="post" class="claim">
<input type="hidden" name="id" value="%s">
<input name="trade_no" placeholder="平台单号 EP…" aria-label="认领平台单号"><label><input type="checkbox" name="override">已核实金额差异，仍按原单入账</label>
<button class="btn compact" name="action" value="claim">认领入账</button>
<button class="btn compact ghost" name="action" value="ignore">忽略</button></form>`,
				esc(c.ID))
		}
		rows = append(rows, []string{
			fmtTime(c.CreatedAt, "01-02 15:04"),
			esc(c.AfdianTradeNo), esc(c.OutTradeNo), esc(c.PID),
			"¥" + esc(c.Got), "¥" + esc(prefix(c.Expect, 20)),
			esc(prefix(c.Reason, 160)), esc(prefix(c.Remark, 60)), esc(c.Status), action,
		})
	}
	top := ""
	if pending == 0 {
		top = `<div class="okbox"><b>目前没有待处理的疑似订单</b><br>系统会记录金额、备注或单号不匹配的付款。</div>`
	} else {
		top = fmt.Sprintf(`<div class="badbox"><b>%d 笔付款待认领</b><br>确认爱发电到账后，从<a href="/admin/orders">订单页</a>复制平台单号，展开记录进行认领。人工认领跳过备注校验，金额不符时需另行确认。</div>`, pending)
	}
	adminPage(w, "疑似订单", `<h1>疑似订单</h1><div class="sub">核实收款金额与订单归属后，再进行人工认领。</div>`+msg+top+
		`<div class="note">常见原因：买家在爱发电自选金额页改了金额、备注确认开着但备注没填对、付款没走本平台收银台导致 custom_order_id 丢失。入账后自动标记为已认领。</div>`+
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
	fmtWhen := func(v int64) string {
		if v == 0 {
			return "尚未执行"
		}
		return fmtTime(v, "2006-01-02 15:04:05")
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
			fmtTime(e.CreatedAt, "01-02 15:04:05"), esc(e.Kind), esc(prefix(e.Detail, 200)),
		})
	}
	alertState := "未配置"
	if strings.TrimSpace(st.AlertWebhook) != "" {
		alertState = "已配置（启动、备份失败、对账连续失败、服务异常退出时推送）"
	}
	adminPage(w, "运行与备份", fmt.Sprintf(`<h1>运行与备份</h1><div class="sub">查看任务执行时间、数据库快照和服务事件。</div>%s
<div class="stats">
<div class="stat"><div class="k">自动对账</div><div class="v">%d<small> 分钟</small></div></div>
<div class="stat"><div class="k">自动备份</div><div class="v">%s</div></div>
<div class="stat"><div class="k">备份保留</div><div class="v">%d<small> 份</small></div></div>
<div class="stat"><div class="k">告警</div><div class="v" style="font-size:15px">%s</div></div>
</div>
<h2>当前状态</h2>
%s
<h2>手动操作</h2>
<div class="formcard actions">
<form method="post" ><input type="hidden" name="action" value="backup">
<button class="btn compact" type="submit">立即备份数据库</button></form>
<form method="post" ><input type="hidden" name="action" value="alert_test">
<button class="btn compact ghost" type="submit">发一条测试告警</button></form>
</div>
<div class="note">快照保存在数据库同级的 <code>backups/</code> 目录，请定期另存到其他设备。<a href="/admin/settings">调整备份与告警设置</a></div>
<h2>已有备份（%d）</h2>
%s
<h2>最近运行事件</h2>
%s`,
		msg, st.reconcileMinutes(), backupText(st), st.backupKeep(), esc(alertState),
		table([]string{"项目", "值"}, [][]string{
			{"上次自动对账", esc(fmtWhen(lastReconcile))},
			{"上次自动备份", esc(fmtWhen(lastBackup))},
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
