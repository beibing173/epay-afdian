package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const adminCookie = "epay_admin"

func (s *server) adminToken() string {
	exp := time.Now().Add(24 * time.Hour).Unix()
	h := hmac.New(sha256.New, []byte(s.getConfig().AdminPass))
	_, _ = h.Write([]byte(fmt.Sprintf("admin|%d", exp)))
	return fmt.Sprintf("%d|%s", exp, base64.RawURLEncoding.EncodeToString(h.Sum(nil)))
}

func (s *server) isAdmin(r *http.Request) bool {
	c, err := r.Cookie(adminCookie)
	if err != nil {
		return false
	}
	parts := strings.SplitN(c.Value, "|", 2)
	if len(parts) != 2 {
		return false
	}
	exp, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || exp < time.Now().Unix() {
		return false
	}
	h := hmac.New(sha256.New, []byte(s.getConfig().AdminPass))
	_, _ = h.Write([]byte(fmt.Sprintf("admin|%d", exp)))
	want := base64.RawURLEncoding.EncodeToString(h.Sum(nil))
	return hmac.Equal([]byte(parts[1]), []byte(want))
}

func (s *server) registerAdmin(mux *http.ServeMux) {
	mux.HandleFunc("/admin/login", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			_ = r.ParseForm()
			if r.PostForm.Get("password") == s.getConfig().AdminPass {
				http.SetCookie(w, &http.Cookie{Name: adminCookie, Value: s.adminToken(), Path: "/admin", HttpOnly: true, SameSite: http.SameSiteLaxMode, Expires: time.Now().Add(24 * time.Hour)})
				http.Redirect(w, r, "/admin/", http.StatusFound)
				return
			}
			page(w, "登录", loginForm("密码不对，再试一次"))
			return
		}
		page(w, "登录", loginForm(""))
	})
	mux.HandleFunc("/admin/logout", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: adminCookie, Value: "", Path: "/admin", MaxAge: -1})
		http.Redirect(w, r, "/admin/login", http.StatusFound)
	})
	mux.HandleFunc("/admin/", func(w http.ResponseWriter, r *http.Request) {
		if !s.isAdmin(r) {
			http.Redirect(w, r, "/admin/login", http.StatusFound)
			return
		}
		s.adminRouter(w, r)
	})
}

func loginForm(err string) string {
	note := ""
	if err != "" {
		note = `<div class="note">` + html.EscapeString(err) + `</div>`
	}
	return `<h1>后台登录</h1><div class="sub">管理商户、订单和账单</div>` + note +
		`<form method="post"><input name="password" type="password" placeholder="后台密码" style="margin-bottom:14px">
<button class="btn" type="submit">登录</button></form>`
}

func adminNavHTML() string {
	return navHTML([][2]string{
		{"/admin/", "概览"}, {"/admin/merchants", "商户"}, {"/admin/orders", "订单"},
		{"/admin/ledger", "账单"},
		{"/admin/refunds", "退款登记"}, {"/admin/logs", "通知日志"},
		{"/admin/settings", "全局设置"}, {"/admin/afdian-ping", "连接检查"}, {"/admin/callbacks", "回调诊断"},
		{"/admin/suspects", "疑似订单"}, {"/admin/runtime", "运行与备份"},
		{"/merchant/login", "商户中心"}, {"/admin/logout", "退出"},
	})
}

func adminPage(w http.ResponseWriter, title, body string) {
	dashboardPage(w, title, adminNavHTML(), body)
}

func esc(v any) string { return html.EscapeString(fmt.Sprint(v)) }

func table(headers []string, rows [][]string) string {
	var b strings.Builder
	b.WriteString(`<div class="table-wrap"><table><thead><tr>`)
	for _, h := range headers {
		fmt.Fprintf(&b, `<th>%s</th>`, esc(h))
	}
	b.WriteString(`</tr></thead><tbody>`)
	for _, row := range rows {
		b.WriteString(`<tr>`)
		for _, cell := range row {
			fmt.Fprintf(&b, `<td>%s</td>`, statusTag(cell))
		}
		b.WriteString(`</tr>`)
	}
	if len(rows) == 0 {
		fmt.Fprintf(&b, `<tr><td colspan="%d" style="color:var(--muted);padding:22px">暂时没有记录</td></tr>`, len(headers))
	}
	return b.String() + `</tbody></table></div>`
}

func (s *server) adminRouter(w http.ResponseWriter, r *http.Request) {
	switch strings.TrimPrefix(r.URL.Path, "/admin") {
	case "/", "":
		s.adminHome(w)
	case "/merchants":
		s.adminMerchants(w, r)
	case "/orders":
		s.adminOrders(w)
	case "/ledger":
		s.adminLedger(w)
	case "/withdrawals":
		s.adminWithdrawals(w, r)
	case "/refunds":
		s.adminRefunds(w, r)
	case "/logs":
		s.adminLogs(w)
	case "/settings":
		s.adminSettings(w, r)
	case "/afdian-ping":
		s.adminAfdianPing(w)
	case "/callbacks":
		s.adminCallbacks(w, r)
	case "/suspects":
		s.adminSuspects(w, r)
	case "/runtime":
		s.adminRuntime(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (s *server) adminHome(w http.ResponseWriter) {
	ms, _ := s.store.merchants()
	os, _ := s.store.orders()
	paid := 0
	for _, o := range os {
		if o.Paid {
			paid++
		}
	}
	st := s.store.settings()
	paidTotal, afdianCut, merchantCredit, platformLeft := fundingSummary(os, st)
	// 把最常用的排障动作压成三张卡：有待办就标红，点卡片直达对应页面。
	suspectPending, notifyPending := 0, 0
	for _, c := range s.store.suspects() {
		if c.Status == "pending" {
			suspectPending++
		}
	}
	for _, o := range os {
		if o.Paid && o.NotifyState == "pending" {
			notifyPending++
		}
	}
	lastBackup := s.store.metaTime("last_backup")
	backupText, backupStale := "已关闭", false
	if st.BackupHours > 0 {
		backupText = "正常"
		if lastBackup == 0 || time.Duration(time.Now().Unix()-lastBackup)*time.Second > 2*st.backupInterval() {
			backupText, backupStale = "该备份了", true
		}
	}
	warn := func(v bool) string {
		if v {
			return " warn"
		}
		return ""
	}
	todo := fmt.Sprintf(`<h2>待办</h2><div class="stats">
<a class="stat todo%s" href="/admin/suspects"><div class="k">疑似订单待认领</div><div class="v">%d <small>笔</small></div><div class="sub">去认领 →</div></a>
<a class="stat todo%s" href="/admin/logs"><div class="k">商户通知待重试</div><div class="v">%d <small>笔</small></div><div class="sub">看通知日志 →</div></a>
<a class="stat todo%s" href="/admin/runtime"><div class="k">数据库备份</div><div class="v" style="font-size:16px">%s</div><div class="sub">运行与备份 →</div></a>
</div>`, warn(suspectPending > 0), suspectPending, warn(notifyPending > 0), notifyPending, warn(backupStale), backupText)
	adminPage(w, "概览", fmt.Sprintf(`<h1>概览</h1><div class="sub">全部数据都存在本地数据库里，提现功能已停用</div>
<div class="stats">
<div class="stat"><div class="k">商户</div><div class="v">%d <small>个</small></div></div>
<div class="stat"><div class="k">订单 / 已支付</div><div class="v">%d <small>/ %d</small></div></div>
<div class="stat"><div class="k">累计实付</div><div class="v">¥%s</div></div>
<div class="stat"><div class="k">预估爱发电抽成</div><div class="v">¥%s</div></div>
<div class="stat"><div class="k">预估平台留存</div><div class="v">¥%s</div></div>
</div>
%s
<h2>资金损耗（估算）</h2>
%s
<h2>收款账号</h2>
<div class="rows"><div class="row"><span class="label">爱发电 user_id</span><span><code>%s</code></span></div></div>
<div class="note">钱在爱发电账号里，平台只记账、不自动打款，也不再提供提现申请。抽成率按「全局设置」里你填的估算值计算，仅用于看清损耗，不等于爱发电实际结算金额。</div>`,
		len(ms), len(os), paid, formatYuan(paidTotal), formatYuan(afdianCut), formatYuan(platformLeft),
		todo,
		table([]string{"环节", "金额", "说明"}, [][]string{
			{"买家实付（含平台手续费）", "¥" + formatYuan(paidTotal), "爱发电自选金额 custom_price"},
			{"爱发电预估抽成", "−¥" + formatYuan(afdianCut), "按 " + esc(st.AfdianFeeRate) + "% 估算，可自行改成你后台的实际费率"},
			{"平台预估到手", "¥" + formatYuan(paidTotal-afdianCut), "爱发电结算前落在账号里的估计值"},
			{"商户账单入账合计", "−¥" + formatYuan(merchantCredit), "用户承担模式记订单原额；商户承担模式再扣平台手续费"},
			{"平台预估留存", "¥" + formatYuan(platformLeft), "平台到手减去商户账单，负数说明抽成率填高了或费率设置偏松"},
		}), esc(s.getConfig().AfdianUserID)))
}

// fundingSummary 估算资金链路上的四层金额，只做展示，不参与任何入账判断。
func fundingSummary(os []order, st settings) (paidTotal, afdianCut, merchantCredit, platformLeft int64) {
	rate := st.afdianRate()
	for _, o := range os {
		if !o.Paid {
			continue
		}
		paidTotal += o.PayAmount
		afdianCut += feeOf(o.PayAmount, rate)
		credit := o.Money
		if o.FeeMode == feeModeMerchant {
			credit -= o.FeeAmount
		}
		merchantCredit += credit
	}
	platformLeft = paidTotal - afdianCut - merchantCredit
	return
}

func (s *server) adminMerchants(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		f := r.PostForm
		pid, key := strings.TrimSpace(f.Get("pid")), strings.TrimSpace(f.Get("key"))
		if pid != "" && key != "" {
			status := 0
			if f.Get("status") == "on" {
				status = 1
			}
			old, _ := s.store.merchant(pid)
			created := old.CreatedAt
			if created == 0 {
				created = time.Now().Unix()
			}
			if err := s.store.saveMerchant(merchant{
				PID: pid, Key: key, Name: f.Get("name"),
				FeeRate: strings.TrimSpace(f.Get("fee_rate")), FeeMode: f.Get("fee_mode"),
				RemarkRequired: f.Get("remark_required") == "on",
				RemarkTemplate: normalizeRemarkTemplate(f.Get("remark_template")),
				Status:         status, CreatedAt: created,
			}); err != nil {
				slog.Error("商户保存失败", "pid", pid, "error", err)
				s.alert("商户保存失败", pid+"："+err.Error())
			}
		}
		http.Redirect(w, r, "/admin/merchants", http.StatusFound)
		return
	}
	// 点表格里的「编辑」会把现有值回填到表单，避免改一个字段要重填整张表
	em := merchant{Status: 1, FeeMode: feeModeUser}
	if pid := strings.TrimSpace(r.URL.Query().Get("edit")); pid != "" {
		if m, err := s.store.merchant(pid); err == nil {
			em = m
		}
	}
	checked := func(v bool) string {
		if v {
			return " checked"
		}
		return ""
	}
	selected := func(v string) string {
		if em.FeeMode == v {
			return " selected"
		}
		return ""
	}
	ms, _ := s.store.merchants()
	rows := [][]string{}
	for _, m := range ms {
		bal, _ := s.store.balanceOf(m.PID)
		avail, _ := s.store.availableForWithdraw(m.PID, time.Now().Unix())
		rate := m.effectiveRate(s.store.settings().GlobalFeeRate)
		mode := "用户承担（加价）"
		if m.mode() == feeModeMerchant {
			mode = "商户承担（结算扣减）"
		}
		tpl := m.RemarkTemplate
		if tpl == "" {
			tpl = "（默认）" + defaultRemarkTemplate
		}
		rows = append(rows, []string{esc(m.PID), esc(m.Name), esc(m.Key), esc(rate) + "%", esc(mode),
			map[bool]string{true: "开", false: "关"}[m.RemarkRequired], esc(tpl),
			map[int]string{1: "启用", 0: "停用"}[m.Status],
			"¥" + formatYuan(bal), "¥" + formatYuan(avail),
			fmt.Sprintf(`<a class="btn compact" href="/admin/merchants?edit=%s">编辑</a>`, url.QueryEscape(m.PID))})
	}
	form := fmt.Sprintf(`<h1>商户</h1><div class="sub">新增或编辑：填同一个商户 ID 就是修改；点下面表格的「编辑」可回填现有值</div>
<form method="post" class="formcard">
商户 ID <input name="pid" value="%s" required> 密钥 <input name="key" value="%s" required> 名称 <input name="name" value="%s"><br>
费率%% <input name="fee_rate" value="%s" placeholder="留空跟随全局">
承担方式 <select name="fee_mode"><option value="user"%s>用户承担（加价）</option><option value="merchant"%s>商户承担（结算扣减）</option></select><br>
备注内容模板 <input name="remark_template" value="%s" size="46" placeholder="留空用默认"><br>
<div class="sub" style="margin:0 0 8px">可用变量：{out_trade_no} {trade_no} {money} {pay_amount} {shop}；最多 200 字。开启备注确认后，收银台会把渲染结果整行显示给买家，让他原样填进爱发电订单备注。</div>
<label><input type="checkbox" name="status" style="width:auto;min-width:0;margin:0"%s> 启用</label>
<label><input type="checkbox" name="remark_required" style="width:auto;min-width:0;margin:0"%s> 开启订单备注确认</label>
<button class="btn compact" type="submit" style="margin-top:10px">保存</button>
<a class="btn compact ghost" href="/admin/merchants" style="margin-top:10px">清空表单</a></form>`,
		esc(em.PID), esc(em.Key), esc(em.Name), esc(em.FeeRate),
		selected(feeModeUser), selected(feeModeMerchant), esc(em.RemarkTemplate),
		checked(em.Status == 1), checked(em.RemarkRequired))
	adminPage(w, "商户", form+table([]string{"商户ID", "名称", "密钥", "费率", "承担方式", "备注确认", "备注模板", "状态", "余额", "已结算", "操作"}, rows))
}

func (s *server) adminOrders(w http.ResponseWriter) {
	os, _ := s.store.orders()
	rate := s.store.settings().afdianRate()
	rows := [][]string{}
	for _, o := range os {
		if len(rows) >= 200 {
			break
		}
		status := "未支付"
		if o.Paid {
			status = "已支付 / 通知" + o.NotifyState
		}
		rows = append(rows, []string{esc(o.OutTradeNo), esc(o.PID), esc(o.Name),
			"¥" + formatYuan(o.Money), "¥" + formatYuan(o.FeeAmount), "¥" + formatYuan(o.PayAmount),
			"¥" + formatYuan(o.PayAmount-feeOf(o.PayAmount, rate)),
			esc(o.FeeMode), esc(status), fmtTime(o.CreatedAt, "01-02 15:04")})
	}
	adminPage(w, "订单", `<h1>订单</h1><div class="sub">最多显示最近 200 条；「预估到手」= 实付 − 爱发电预估抽成</div>`+
		table([]string{"商户订单号", "商户", "商品", "订单金额", "手续费", "实付", "预估到手", "模式", "状态", "时间"}, rows))
}

func (s *server) adminLedger(w http.ResponseWriter) {
	ls, _ := s.store.ledger("")
	rows := [][]string{}
	for _, l := range ls {
		if len(rows) >= 200 {
			break
		}
		rows = append(rows, []string{esc(l.PID), esc(l.OrderNo), esc(l.Kind), "¥" + formatYuan(l.Amount),
			esc(l.Note), fmtTime(l.AvailableAt, "01-02 15:04") + " 已结算"})
	}
	adminPage(w, "账单", fmt.Sprintf(`<h1>账单</h1><div class="sub">订单记原额，商户承担模式再单独记一条手续费扣减；D+%d 为结算标记</div>`, s.store.settings().settleDays())+
		`<div class="note">提现功能已停用，本页只用于核对入账与结算时间，不再提供提现申请或打款操作。</div>`+
		table([]string{"商户", "订单号", "类型", "金额", "说明", "结算标记"}, rows))
}

// 提现功能已停用：钱在爱发电账号里，平台只保留账单核对能力。
// 这里只读展示历史上留下的登记记录，不再提供申请、打款、驳回入口。
func (s *server) adminWithdrawals(w http.ResponseWriter, r *http.Request) {
	ws, _ := s.store.withdrawals()
	rows := [][]string{}
	for _, wd := range ws {
		rows = append(rows, []string{esc(wd.PID), "¥" + formatYuan(wd.Amount), esc(wd.PayMethod),
			esc(wd.PayAccount), esc(wd.Note), esc(wd.Status),
			fmtTime(wd.CreatedAt, "01-02 15:04")})
	}
	adminPage(w, "历史提现登记", `<h1>历史提现登记</h1><div class="sub">提现功能已停用，这里只保留历史记录供对账</div>
<div class="badbox"><b>提现功能已停用</b><br>钱在一个爱发电账号里，平台不做自动打款，也不再接受新的提现申请。需要结算请自行从爱发电提现后线下处理；账单见「账单」页。</div>`+
		table([]string{"商户", "金额", "收款方式", "账号", "备注", "状态", "申请时间"}, rows))
}

func (s *server) adminRefunds(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		if id := r.PostForm.Get("id"); id != "" {
			cases, _ := s.store.refundCases()
			for _, c := range cases {
				if c.ID == id && c.Status == "pending" {
					c.Status = "done"
					_ = s.store.addRefundCase(c)
				}
			}
		}
		http.Redirect(w, r, "/admin/refunds", http.StatusFound)
		return
	}
	cases, _ := s.store.refundCases()
	rows := [][]string{}
	for _, c := range cases {
		action := "—"
		if c.Status == "pending" {
			action = fmt.Sprintf(`<form method="post"><input type="hidden" name="id" value="%s"><button class="btn compact">标记已处理</button></form>`, esc(c.ID))
		}
		rows = append(rows, []string{esc(c.PID), esc(c.TradeNo), "¥" + formatYuan(c.Money),
			esc(c.Reason), esc(c.Status), fmtTime(c.CreatedAt, "01-02 15:04"), action})
	}
	adminPage(w, "退款登记", `<h1>退款登记</h1><div class="sub">爱发电没有退款接口，这里只做人工处理记录</div>`+
		table([]string{"商户", "平台单号", "金额", "原因", "状态", "时间", "处理"}, rows))
}

func (s *server) adminLogs(w http.ResponseWriter) {
	logs, _ := s.store.notifyLogs()
	rows := [][]string{}
	for _, l := range logs {
		result := l.Result
		if len(result) > 120 {
			result = result[:120] + "…"
		}
		rows = append(rows, []string{esc(l.OrderNo), esc(l.URL), esc(result), fmtTime(l.CreatedAt, "01-02 15:04:05")})
	}
	adminPage(w, "通知日志", `<h1>通知日志</h1><div class="sub">发给商户 notify_url 的结果，商户需返回 success</div>`+
		table([]string{"订单号", "通知地址", "结果", "时间"}, rows))
}

func (s *server) adminAfdianPing(w http.ResponseWriter) {
	c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	d := diagnose(s.afdianClient().ping(c))
	adminPage(w, "爱发电连接检查", fmt.Sprintf(`<h1>爱发电连接检查</h1>
<div class="sub">调用 /api/open/ping 验证 user_id 与 API Token 的签名是否正确，连不上会告诉你是哪一步出的问题</div>
%s
<div class="note">Webhook 通知地址填：<code>%s/afdian</code><br>爱发电返回 {"ec":200} 才算收到回调；服务异常时可能漏推，所以另有每 %d 分钟一次的对账兜底。</div>
<a class="btn" href="/admin/">返回概览</a>`, diagHTML(d), esc(s.getConfig().SiteURL), s.store.settings().reconcileMinutes()))
}

func (s *server) adminSettings(w http.ResponseWriter, r *http.Request) {
	msg, msgOK := "", false
	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		f := r.PostForm
		rate := strings.TrimSpace(f.Get("global_fee_rate"))
		afRate := strings.TrimSpace(f.Get("afdian_fee_rate"))
		if afRate == "" {
			afRate = "6"
		}
		days, derr := strconv.Atoi(strings.TrimSpace(f.Get("settle_days")))
		recMin, rerr := strconv.Atoi(strings.TrimSpace(f.Get("reconcile_min")))
		bHours, herr := strconv.Atoi(strings.TrimSpace(f.Get("backup_hours")))
		bKeep, kerr := strconv.Atoi(strings.TrimSpace(f.Get("backup_keep")))
		alert := strings.TrimSpace(f.Get("alert_webhook"))
		announce := strings.TrimSpace(f.Get("announcement"))
		if len([]rune(announce)) > 1000 {
			announce = string([]rune(announce)[:1000])
		}
		switch {
		case derr != nil || days < 1 || days > maxSettleDays:
			msg = "结算天数必须是 1~" + strconv.Itoa(maxSettleDays) + " 的整数"
		case rerr != nil || recMin < 1 || recMin > maxReconcileMinutes:
			msg = "自动对账间隔必须是 1~" + strconv.Itoa(maxReconcileMinutes) + " 分钟"
		case herr != nil || bHours < 0 || bHours > maxBackupHours:
			msg = "备份间隔必须是 0~" + strconv.Itoa(maxBackupHours) + " 小时（0 关闭自动备份）"
		case kerr != nil || bKeep < 1 || bKeep > maxBackupKeep:
			msg = "备份保留份数必须是 1~" + strconv.Itoa(maxBackupKeep)
		case alert != "" && !strings.HasPrefix(alert, "http://") && !strings.HasPrefix(alert, "https://"):
			msg = "告警地址必须以 http:// 或 https:// 开头，留空表示关闭"
		default:
			if _, err := parseRate(rate); err != nil {
				msg = "费率不合法：" + err.Error()
				break
			}
			if _, err := parseRate(afRate); err != nil {
				msg = "爱发电抽成率不合法：" + err.Error()
				break
			}
			if err := s.store.saveSettings(settings{
				GlobalFeeRate: rate, SettleDays: days, DirectJump: f.Get("direct_jump") != "",
				ReconcileMin: recMin, AfdianFeeRate: afRate,
				BackupHours: bHours, BackupKeep: bKeep, AlertWebhook: alert,
				Announcement: announce, AnnouncementOn: f.Get("announcement_on") != "",
			}); err != nil {
				slog.Error("全局设置保存失败", "error", err)
				msg = "保存失败：" + err.Error()
			} else {
				msg, msgOK = "已保存，定时任务与公告立即生效，不用重启容器", true
			}
		}
	}
	st := s.store.settings()
	if msg != "" {
		cls := "note"
		if msgOK {
			cls = "okbox"
		}
		msg = `<div class="` + cls + `">` + esc(msg) + `</div>`
	}
	checked := func(v bool) string {
		if v {
			return " checked"
		}
		return ""
	}
	adminPage(w, "全局设置", fmt.Sprintf(`<h1>全局设置</h1><div class="sub">改完立即生效，不用重启容器</div>%s
<form method="post" class="formcard">
<div class="sub" style="margin:0 0 10px"><b>常用</b></div>
全局默认手续费（%%）<input name="global_fee_rate" value="%s">
结算天数 D+<input name="settle_days" type="number" min="1" max="%d" value="%d" style="width:90px">
<button class="btn compact" type="submit">保存全部设置</button>
<div class="sub" style="margin:0 0 10px">结算天数 1~%d：入账后第 N 天的零点（东八区）记为已结算，只影响之后新入账的订单；提现功能已停用，这个值只用于账单标记。</div>

<h2>公告</h2>
<label style="display:flex;gap:8px;align-items:center;cursor:pointer">
<input type="checkbox" name="announcement_on" value="1" style="width:auto;min-width:0;margin:0"%s> 在页面底部显示公告</label>
<textarea name="announcement" rows="3" placeholder="例如：本店仅在爱发电收款，付款后请返回商店查看订单" style="width:100%%;margin-top:8px">%s</textarea>
<div class="sub" style="margin:0">纯文本、支持换行，最多 1000 字；会显示在首页、收银台、后台和商户中心所有页面的底部。</div>

<details class="advbox"><summary>高级与运维设置（对账 / 直达 / 备份 / 告警，点开修改）</summary>
<div class="sub" style="margin:8px 0">平时不用改；里面的项和常用项一起保存，点任意「保存全部设置」即可。</div>
爱发电预估抽成（%%）<input name="afdian_fee_rate" value="%s" style="width:80px">
<div class="sub" style="margin:0 0 8px">按你爱发电后台的实际费率填，只用于「概览」的资金损耗估算，不影响收款。</div>
<h2>回调与对账</h2>
自动对账间隔（分钟）<input name="reconcile_min" type="number" min="1" max="%d" value="%d" style="width:80px">
<div class="sub" style="margin:0 0 8px">1~%d 分钟，默认 5；回调漏推时靠它主动查爱发电补单。太短会更频繁调爱发电 API。</div>
<label style="display:flex;gap:8px;align-items:center;cursor:pointer">
<input type="checkbox" name="direct_jump" value="1" style="width:auto;min-width:0;margin:0"%s> 下单后直接跳爱发电付款页（跳过金额确认页）</label>
<div class="sub" style="margin-top:6px">默认关闭：先自动打开本平台的金额确认页，付完自动带回商家页面；开启后连确认页也跳过，但付款后不会自动跳回商家（异步通知照常）。</div>
<h2>备份与告警</h2>
自动备份间隔（小时）<input name="backup_hours" type="number" min="0" max="%d" value="%d" style="width:80px">
保留份数<input name="backup_keep" type="number" min="1" max="%d" value="%d" style="width:70px">
告警 Webhook 地址<input name="alert_webhook" value="%s" size="42" placeholder="留空关闭，https://...">
<div class="sub" style="margin:0 0 8px">填 0 关闭自动备份；启动、备份失败、对账连续失败、服务异常退出时会 POST 一条 JSON 到告警地址。备份可在「运行与备份」页手动做、也能看到历史事件。</div>
</details>
<button class="btn compact" type="submit" style="margin-top:14px">保存全部设置</button>
</form>
<div class="note">站点地址、爱发电收款账号、API Token、后台密码由首次启动的安装引导写入数据卷，这里改不了；要重装就清空数据卷里的数据库再启动。</div>`,
		msg, esc(st.GlobalFeeRate), maxSettleDays, st.settleDays(), maxSettleDays,
		checked(st.AnnouncementOn), esc(st.Announcement), esc(st.AfdianFeeRate),
		maxReconcileMinutes, st.reconcileMinutes(), maxReconcileMinutes, checked(st.DirectJump),
		maxBackupHours, st.BackupHours, maxBackupKeep, st.backupKeep(), esc(st.AlertWebhook)))
}
