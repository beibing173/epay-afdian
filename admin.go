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
	h := hmac.New(sha256.New, sessionKey)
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
	h := hmac.New(sha256.New, sessionKey)
	_, _ = h.Write([]byte(fmt.Sprintf("admin|%d", exp)))
	want := base64.RawURLEncoding.EncodeToString(h.Sum(nil))
	return hmac.Equal([]byte(parts[1]), []byte(want))
}

func (s *server) registerAdmin(mux *http.ServeMux) {
	mux.HandleFunc("/admin/login", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			_ = r.ParseForm()
			if s.checkAdmin(r.PostForm.Get("password")) {
				http.SetCookie(w, &http.Cookie{Name: adminCookie, Value: s.adminToken(), Path: "/admin", HttpOnly: true, Secure: s.secureCookie(r), SameSite: http.SameSiteLaxMode, Expires: time.Now().Add(24 * time.Hour)})
				http.Redirect(w, r, "/admin/", http.StatusFound)
				return
			}
			portalPage(w, "管理登录", loginForm("登录失败，请核对密码或稍后再试"))
			return
		}
		portalPage(w, "管理登录", loginForm(""))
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
	return `<h1>管理后台</h1><p class="sub">使用管理员密码登录</p>` + note + `
<form class="login" method="post">
<label>管理员密码<input type="password" name="password" autocomplete="current-password" placeholder="请输入密码" required></label>
<button class="btn block">登录` + icon("arrow") + `</button></form>
<a class="switch" href="/merchant/login">切换至商户登录</a>`
}

func adminNavHTML() string {
	return navHTML([][2]string{
		{"/admin/", "概览"}, {"/admin/merchants", "商户"}, {"/admin/orders", "订单"},
		{"/admin/ledger", "账单"}, {"/admin/logs", "通知日志"},
		{"/admin/settings", "全局设置"}, {"/admin/afdian-ping", "连接检查"}, {"/admin/callbacks", "回调诊断"},
		{"/admin/suspects", "疑似订单"}, {"/admin/runtime", "运行与备份"},
		{"/merchant/login", "商户中心"}, {"/admin/logout", "退出"},
	})
}

func adminPage(w http.ResponseWriter, title, body string) {
	renderPage(w, title, adminNavHTML(), "admin", body)
}

func esc(v any) string { return html.EscapeString(fmt.Sprint(v)) }

func table(headers []string, rows [][]string) string {
	var b strings.Builder
	kind := "records"
	if len(headers) == 2 && (headers[0] == "项目" || headers[0] == "用途" || headers[0] == "文件") {
		kind = "pairs"
	}
	if len(headers) > 6 {
		kind += " wide"
	}
	for _, h := range headers {
		if h == "商品" {
			kind += " order-list"
			break
		}
	}
	fmt.Fprintf(&b, `<div class="table-wrap %s"><table><thead><tr>`, kind)
	for _, h := range headers {
		fmt.Fprintf(&b, `<th scope="col">%s</th>`, esc(h))
	}
	b.WriteString(`</tr></thead><tbody>`)
	for _, row := range rows {
		b.WriteString(`<tr>`)
		for i, cell := range row {
			header := headers[i]
			class := ""
			switch header {
			case "状态", "支付", "时间", "应付 / 实收", "商品", "商户", "商户订单号", "商户ID", "名称", "余额", "爱发电金额", "爱发电订单号", "金额", "类型", "订单号", "结算标记":
				class = "key"
			}
			if i == 0 {
				class += " primary"
			}
			if header == "操作" {
				class += " actions-cell"
				if headers[0] == "商户ID" {
					class += " key"
				}
			}
			switch header {
			case "状态", "通知", "结果":
				cell = statusTag(cell)
			}
			fmt.Fprintf(&b, `<td data-label="%s" class="%s"><div class="value">%s</div></td>`, esc(header), class, cell)
		}
		b.WriteString(`</tr>`)
	}
	if len(rows) == 0 {
		fmt.Fprintf(&b, `<tr class="empty"><td colspan="%d">暂无记录</td></tr>`, len(headers))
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
		s.adminOrders(w, r)
	case "/ledger":
		s.adminLedger(w)
	case "/withdrawals":
		s.adminWithdrawals(w, r)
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
		if lastBackup == 0 {
			backupText = "等待首次备份"
		} else if time.Duration(time.Now().Unix()-lastBackup)*time.Second > 2*st.backupInterval() {
			backupText, backupStale = "备份逾期", true
		}
	}
	warn := func(v bool) string {
		if v {
			return " warn"
		}
		return ""
	}
	todo := fmt.Sprintf(`<h2>待办</h2><div class="stats todos">
<a class="stat todo%s" href="/admin/suspects"><div class="k">待认领订单</div><div class="v">%d <small>笔</small></div><div class="sub">查看记录</div></a>
<a class="stat todo%s" href="/admin/logs"><div class="k">待重试通知</div><div class="v">%d <small>笔</small></div><div class="sub">通知日志</div></a>
<a class="stat todo%s" href="/admin/runtime"><div class="k">数据库备份</div><div class="v">%s</div><div class="sub">备份记录</div></a>
</div>`, warn(suspectPending > 0), suspectPending, warn(notifyPending > 0), notifyPending, warn(backupStale), backupText)
	adminPage(w, "概览", fmt.Sprintf(`<h1>概览</h1><div class="sub">查看累计收款与待处理事项</div>
<div class="stats">
<div class="stat"><div class="k">商户</div><div class="v">%d <small>个</small></div></div>
<div class="stat"><div class="k">订单 / 已支付</div><div class="v">%d <small>/ %d</small></div></div>
<div class="stat"><div class="k">累计实付</div><div class="v">¥%s</div></div>
<div class="stat"><div class="k">预估爱发电抽成</div><div class="v">¥%s</div></div>
<div class="stat"><div class="k">预估平台留存</div><div class="v">¥%s</div></div>
</div>
%s
<h2>收款明细与预估留存</h2>
%s
<h2>收款账号</h2>
<div class="rows"><div class="row"><span class="label">爱发电 user_id</span><span><code>%s</code></span></div></div>
<div class="note">款项由爱发电账号收取，平台仅记录账单。实际到账金额请以爱发电结算单为准。</div>`,
		len(ms), len(os), paid, formatYuan(paidTotal), formatYuan(afdianCut), formatYuan(platformLeft),
		todo,
		table([]string{"环节", "金额", "说明"}, [][]string{
			{"买家实付（含平台手续费）", "¥" + formatYuan(paidTotal), "爱发电自选金额 custom_price"},
			{"爱发电预估抽成", "−¥" + formatYuan(afdianCut), "按 " + esc(st.AfdianFeeRate) + "% 估算，可在全局设置中修改"},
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
		paidTotal += o.received()
		afdianCut += feeOf(o.received(), rate)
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
		if pid == "" || key == "" || len(pid) > 128 || strings.ContainsAny(pid, "| \t\r\n") {
			http.Error(w, "商户 ID 或密钥不合法", 400)
			return
		}
		if rate := strings.TrimSpace(f.Get("fee_rate")); rate != "" {
			if _, err := parseRate(rate); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
		}
		if mode := f.Get("fee_mode"); mode != feeModeUser && mode != feeModeMerchant {
			http.Error(w, "手续费模式有误", 400)
			return
		}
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
			http.Error(w, "商户保存失败", 500)
			return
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
	balances, err := s.store.balances(time.Now().Unix())
	if err != nil {
		http.Error(w, "余额读取失败", 500)
		return
	}
	globalRate := s.store.settings().GlobalFeeRate
	for _, m := range ms {
		bal, avail := balances[m.PID].total, balances[m.PID].available
		rate := m.effectiveRate(globalRate)
		mode := "用户承担（加价）"
		if m.mode() == feeModeMerchant {
			mode = "商户承担（结算扣减）"
		}
		tpl := m.RemarkTemplate
		if tpl == "" {
			tpl = "（默认）" + defaultRemarkTemplate
		}
		rows = append(rows, []string{esc(m.PID), esc(m.Name), secretValue(m.Key), esc(rate) + "%", esc(mode),
			map[bool]string{true: "开", false: "关"}[m.RemarkRequired], esc(tpl),
			map[int]string{1: "启用", 0: "停用"}[m.Status],
			"¥" + formatYuan(bal), "¥" + formatYuan(avail),
			fmt.Sprintf(`<a class="btn compact" href="/admin/merchants?edit=%s">编辑</a>`, url.QueryEscape(m.PID))})
	}
	action := "新增商户"
	state := ""
	if em.PID != "" {
		action = "编辑商户"
		state = " open"
	}
	form := fmt.Sprintf(`<h1>商户</h1><div class="sub">管理商户的收款权限、手续费与付款备注。</div>
<details class="advbox"%s><summary>%s</summary>
<form method="post" class="formcard">
<div class="fields">
<label>商户 ID<input name="pid" value="%s" required autocomplete="off"></label>
<label>商户密钥<input name="key" type="password" value="%s" required autocomplete="new-password"></label>
<label>商户名称<input name="name" value="%s"></label>
<label>手续费率（%%）<input name="fee_rate" inputmode="decimal" value="%s" placeholder="留空使用全局费率"></label>
<label>手续费承担方<select name="fee_mode"><option value="user"%s>用户承担（加价）</option><option value="merchant"%s>商户承担（结算扣减）</option></select></label>
<label class="full">备注模板<input name="remark_template" value="%s" maxlength="200" placeholder="留空使用默认模板"></label>
</div>
<p class="hint">可用变量：{out_trade_no}、{trade_no}、{money}、{pay_amount}、{shop}。</p>
<label><input type="checkbox" name="status"%s> 启用商户</label>
<label><input type="checkbox" name="remark_required"%s> 付款时核对订单备注</label>
<p class="hint">已有商户 ID 会更新对应账户。保存前请核对 ID 和密钥。</p>
<div class="actions"><button class="btn" type="submit">保存商户</button><a class="btn ghost" href="/admin/merchants">取消</a></div></form></details>`, state, action,
		esc(em.PID), esc(em.Key), esc(em.Name), esc(em.FeeRate),
		selected(feeModeUser), selected(feeModeMerchant), esc(em.RemarkTemplate),
		checked(em.Status == 1), checked(em.RemarkRequired))
	adminPage(w, "商户", form+table([]string{"商户ID", "名称", "密钥", "费率", "承担方式", "备注确认", "备注模板", "状态", "余额", "已结算", "操作"}, rows))
}

func (s *server) adminOrders(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	pid := strings.TrimSpace(r.URL.Query().Get("pid"))
	var os []order
	var err error
	if pid != "" {
		os, err = s.store.merchantOrders(pid)
	} else {
		os, err = s.store.orders()
	}
	if err != nil {
		http.Error(w, "订单读取失败", 500)
		return
	}
	rate := s.store.settings().afdianRate()
	rows := [][]string{}
	for _, o := range os {
		if q != "" && q != o.TradeNo && q != o.OutTradeNo && q != o.AfdianTradeNo {
			continue
		}
		if len(rows) >= 200 {
			break
		}
		status := "未支付"
		if o.Paid {
			status = "已支付 · " + notifyLabel(o.NotifyState)
		}
		rows = append(rows, []string{copyValue(o.TradeNo), esc(o.AfdianTradeNo), esc(o.OutTradeNo), esc(o.PID), esc(o.Name),
			"¥" + formatYuan(o.Money), "¥" + formatYuan(o.FeeAmount), "¥" + formatYuan(o.received()),
			"¥" + formatYuan(o.received()-feeOf(o.received(), rate)),
			map[string]string{feeModeMerchant: "商户承担", feeModeUser: "用户承担"}[o.FeeMode], esc(status), fmtTime(o.CreatedAt, "01-02 15:04")})
	}
	adminPage(w, "订单", `<h1>订单</h1><div class="sub">可查平台、商户或爱发电单号，最多显示 200 条。</div>
<form class="filter" method="get"><input name="pid" aria-label="商户 ID" placeholder="商户 ID" value="`+esc(pid)+`"><input name="q" aria-label="订单号" placeholder="输入完整订单号" value="`+esc(q)+`"><button class="btn compact">查询</button> <a href="/admin/orders">重置</a></form>`+
		table([]string{"平台单号", "爱发电单号", "商户订单号", "商户", "商品", "订单金额", "手续费", "应付 / 实收", "预估到手", "模式", "状态", "时间"}, rows))
}

func settlementLabel(at int64) string {
	label := " 待结算"
	if at <= time.Now().Unix() {
		label = " 已结算"
	}
	return fmtTime(at, "2006-01-02 15:04") + label
}

func (s *server) adminLedger(w http.ResponseWriter) {
	ls, _ := s.store.ledger("")
	rows := [][]string{}
	for _, l := range ls {
		if len(rows) >= 200 {
			break
		}
		rows = append(rows, []string{esc(l.PID), esc(l.OrderNo), esc(l.Kind), "¥" + formatYuan(l.Amount),
			esc(l.Note), settlementLabel(l.AvailableAt)})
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

func (s *server) adminLogs(w http.ResponseWriter) {
	logs, _ := s.store.notifyLogs("")
	rows := [][]string{}
	for _, l := range logs {
		result := l.Result
		result = prefix(result, 120)
		rows = append(rows, []string{esc(l.PID), esc(l.TradeNo), esc(l.OrderNo), esc(l.URL), esc(result), fmtTime(l.CreatedAt, "01-02 15:04:05")})
	}
	adminPage(w, "通知日志", `<h1>通知日志</h1><div class="sub">发给商户 notify_url 的结果，商户需返回 success</div>`+
		table([]string{"商户", "平台单号", "商户订单号", "通知地址", "结果", "时间"}, rows))
}

func (s *server) adminAfdianPing(w http.ResponseWriter) {
	c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	d := diagnose(s.afdianClient().ping(c))
	adminPage(w, "爱发电连接检查", fmt.Sprintf(`<h1>爱发电连接检查</h1>
<div class="sub">通过开放接口检查收款账号与 API Token。</div>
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
	adminPage(w, "全局设置", fmt.Sprintf(`<h1>全局设置</h1>
<div class="sub">保存后立即生效，无需重启服务。</div>%s
<form method="post" class="formcard">
<h2>费率与结算</h2>
<div class="fields">
<label>默认手续费率（%%）<input name="global_fee_rate" inputmode="decimal" value="%s" required></label>
<label>结算周期（天）<input name="settle_days" type="number" min="1" max="%d" inputmode="numeric" value="%d" required></label></div>
<p class="hint">可设为 1 至 %d 天。新入账订单在第 N 天的北京时间零点标记为已结算，历史账单不变。</p>
<h2>站点公告</h2>
<label><input type="checkbox" name="announcement_on" value="1"%s> 在所有页面底部显示</label>
<textarea name="announcement" rows="3" aria-label="公告内容" maxlength="1000" placeholder="输入公告内容，最多 1000 字">%s</textarea>
<details class="advbox"><summary>高级设置与运行维护</summary>
<h2>收款与对账</h2>
<div class="fields">
<label>爱发电预估抽成（%%）<input name="afdian_fee_rate" inputmode="decimal" value="%s"><small>仅用于估算平台留存。</small></label>
<label>对账间隔（分钟）<input name="reconcile_min" type="number" inputmode="numeric" min="1" max="%d" value="%d" required><small>可设为 1 至 %d 分钟。</small></label></div>
<label><input type="checkbox" name="direct_jump" value="1"%s> API 下单后直接打开爱发电</label>
<p class="hint">跳过收银台后，付款完成不会自动返回商家。需填写备注的订单仍显示收银台。</p>
<h2>备份与告警</h2>
<div class="fields">
<label>自动备份间隔（小时）<input name="backup_hours" type="number" inputmode="numeric" min="0" max="%d" value="%d" required><small>设为 0 关闭自动备份。</small></label>
<label>保留份数<input name="backup_keep" type="number" inputmode="numeric" min="1" max="%d" value="%d" required></label>
<label class="full">告警地址<input name="alert_webhook" type="url" value="%s" placeholder="https://"><small>启动、备份失败和对账异常等事件会发送到这个地址。留空关闭。</small></label></div>
</details>
<button class="btn" type="submit">保存设置</button>
</form>`,
		msg, esc(st.GlobalFeeRate), maxSettleDays, st.settleDays(), maxSettleDays,
		checked(st.AnnouncementOn), esc(st.Announcement), esc(st.AfdianFeeRate),
		maxReconcileMinutes, st.reconcileMinutes(), maxReconcileMinutes, checked(st.DirectJump),
		maxBackupHours, st.BackupHours, maxBackupKeep, st.backupKeep(), esc(st.AlertWebhook)))
}
