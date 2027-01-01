package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"html"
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
	return `<h1>后台登录</h1><div class="sub">管理商户、订单和提现</div>` + note +
		`<form method="post"><input name="password" type="password" placeholder="后台密码" style="margin-bottom:14px">
<button class="btn" type="submit">登录</button></form>`
}

func adminNavHTML() string {
	return navHTML([][2]string{
		{"/admin/", "概览"}, {"/admin/merchants", "商户"}, {"/admin/orders", "订单"},
		{"/admin/ledger", "余额流水"}, {"/admin/withdrawals", "提现"},
		{"/admin/refunds", "退款登记"}, {"/admin/logs", "通知日志"},
		{"/admin/settings", "全局设置"}, {"/admin/afdian-ping", "连接检查"}, {"/admin/callbacks", "回调诊断"},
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
	default:
		http.NotFound(w, r)
	}
}

func (s *server) adminHome(w http.ResponseWriter) {
	ms, _ := s.store.merchants()
	os, _ := s.store.orders()
	ws, _ := s.store.withdrawals()
	paid, pendingW := 0, 0
	for _, o := range os {
		if o.Paid {
			paid++
		}
	}
	for _, w := range ws {
		if w.Status == "pending" {
			pendingW++
		}
	}
	st := s.store.settings()
	adminPage(w, "概览", fmt.Sprintf(`<h1>概览</h1><div class="sub">全部数据都存在本地数据库里</div>
<div class="stats">
<div class="stat"><div class="k">商户</div><div class="v">%d <small>个</small></div></div>
<div class="stat"><div class="k">订单 / 已支付</div><div class="v">%d <small>/ %d</small></div></div>
<div class="stat"><div class="k">待处理提现</div><div class="v">%d <small>笔</small></div></div>
<div class="stat"><div class="k">全局默认手续费</div><div class="v">%s<small>%%</small></div></div>
<div class="stat"><div class="k">结算天数</div><div class="v">D+%d</div></div>
</div>
<h2>收款账号</h2>
<div class="rows"><div class="row"><span class="label">爱发电 user_id</span><span><code>%s</code></span></div></div>
<div class="note">提现为人工处理：钱在爱发电账号里，后台只记账和登记，不会自动打款。</div>`,
		len(ms), len(os), paid, pendingW, esc(st.GlobalFeeRate), st.settleDays(), esc(s.getConfig().AfdianUserID)))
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
			_ = s.store.saveMerchant(merchant{
				PID: pid, Key: key, Name: f.Get("name"),
				FeeRate: strings.TrimSpace(f.Get("fee_rate")), FeeMode: f.Get("fee_mode"),
				RemarkRequired: f.Get("remark_required") == "on",
				RemarkTemplate: normalizeRemarkTemplate(f.Get("remark_template")),
				Status:         status, CreatedAt: created,
			})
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
	adminPage(w, "商户", form+table([]string{"商户ID", "名称", "密钥", "费率", "承担方式", "备注确认", "备注模板", "状态", "余额", "可提现", "操作"}, rows))
}

func (s *server) adminOrders(w http.ResponseWriter) {
	os, _ := s.store.orders()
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
			esc(o.FeeMode), esc(status), time.Unix(o.CreatedAt, 0).Format("01-02 15:04")})
	}
	adminPage(w, "订单", `<h1>订单</h1><div class="sub">最多显示最近 200 条</div>`+
		table([]string{"商户订单号", "商户", "商品", "订单金额", "手续费", "实付", "模式", "状态", "时间"}, rows))
}

func (s *server) adminLedger(w http.ResponseWriter) {
	ls, _ := s.store.ledger("")
	rows := [][]string{}
	for _, l := range ls {
		if len(rows) >= 200 {
			break
		}
		rows = append(rows, []string{esc(l.PID), esc(l.OrderNo), esc(l.Kind), "¥" + formatYuan(l.Amount),
			esc(l.Note), time.Unix(l.AvailableAt, 0).Format("01-02 15:04") + " 后可提"})
	}
	adminPage(w, "余额流水", fmt.Sprintf(`<h1>余额流水</h1><div class="sub">订单记原额，商户承担模式再单独记一条手续费扣减；D+%d 后可提现</div>`, s.store.settings().settleDays())+
		table([]string{"商户", "订单号", "类型", "金额", "说明", "可提时间"}, rows))
}

func (s *server) adminWithdrawals(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		f := r.PostForm
		if f.Get("kind") == "new" {
			amount, err := parseCents(f.Get("amount"))
			avail, _ := s.store.availableForWithdraw(f.Get("pid"), time.Now().Unix())
			if err == nil && amount > 0 && amount <= avail {
				_ = s.store.addWithdrawal(withdrawal{
					ID: newID(), PID: f.Get("pid"), Amount: amount,
					PayMethod: f.Get("pay_method"), PayAccount: f.Get("pay_account"),
					Note: f.Get("note"), Status: "pending", CreatedAt: time.Now().Unix(),
				})
			}
		} else if id := f.Get("id"); id != "" {
			if wd, err := s.store.withdrawal(id); err == nil && wd.Status == "pending" {
				switch f.Get("action") {
				case "paid":
					wd.Status, wd.HandledAt = "paid", time.Now().Unix()
				case "rejected":
					wd.Status, wd.HandledAt = "rejected", time.Now().Unix()
				}
				_ = s.store.addWithdrawal(wd)
			}
		}
		http.Redirect(w, r, "/admin/withdrawals", http.StatusFound)
		return
	}
	ws, _ := s.store.withdrawals()
	rows := [][]string{}
	for _, wd := range ws {
		action := "—"
		if wd.Status == "pending" {
			action = fmt.Sprintf(`<form method="post" style="white-space:nowrap"><input type="hidden" name="id" value="%s">
<button class="btn compact" name="action" value="paid">已打款</button> <button class="btn compact" name="action" value="rejected">驳回</button></form>`, esc(wd.ID))
		}
		rows = append(rows, []string{esc(wd.PID), "¥" + formatYuan(wd.Amount), esc(wd.PayMethod),
			esc(wd.PayAccount), esc(wd.Note), esc(wd.Status),
			time.Unix(wd.CreatedAt, 0).Format("01-02 15:04"), action})
	}
	ms, _ := s.store.merchants()
	opts := ""
	for _, m := range ms {
		avail, _ := s.store.availableForWithdraw(m.PID, time.Now().Unix())
		opts += fmt.Sprintf(`<option value="%s">%s（可提 ¥%s）</option>`, esc(m.PID), esc(m.Name), formatYuan(avail))
	}
	days := s.store.settings().settleDays()
	form := fmt.Sprintf(`<h1>提现</h1><div class="sub">D+%d（入账后第 %d 天零点后可提）、不限金额、人工打款</div>
<form method="post" class="formcard">`, days, days) + `
<input type="hidden" name="kind" value="new">
商户 <select name="pid">` + opts + `</select> 金额（元）<input name="amount" placeholder="100.00"><br>
收款方式 <input name="pay_method" placeholder="支付宝 / 微信 / 银行卡">
收款账号 <input name="pay_account"><br>
备注 <input name="note" size="40">
<button class="btn compact" type="submit">提交申请</button></form>`
	adminPage(w, "提现", form+table([]string{"商户", "金额", "收款方式", "账号", "备注", "状态", "申请时间", "处理"}, rows))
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
			esc(c.Reason), esc(c.Status), time.Unix(c.CreatedAt, 0).Format("01-02 15:04"), action})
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
		rows = append(rows, []string{esc(l.OrderNo), esc(l.URL), esc(result), time.Unix(l.CreatedAt, 0).Format("01-02 15:04:05")})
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
<div class="note">Webhook 通知地址填：<code>%s/afdian</code><br>爱发电返回 {"ec":200} 才算收到回调；服务异常时可能漏推，所以另有每 5 分钟一次的对账兜底。</div>
<a class="btn" href="/admin/">返回概览</a>`, diagHTML(d), esc(s.getConfig().SiteURL)))
}

func (s *server) adminSettings(w http.ResponseWriter, r *http.Request) {
	msg := ""
	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		rate := strings.TrimSpace(r.PostForm.Get("global_fee_rate"))
		days, derr := strconv.Atoi(strings.TrimSpace(r.PostForm.Get("settle_days")))
		switch {
		case derr != nil || days < 1 || days > maxSettleDays:
			msg = "结算天数必须是 1~" + strconv.Itoa(maxSettleDays) + " 的整数"
		default:
			if _, err := parseRate(rate); err == nil {
				_ = s.store.saveSettings(settings{
					GlobalFeeRate: rate,
					SettleDays:    days,
					DirectJump:    r.PostForm.Get("direct_jump") != "",
				})
				msg = "已保存"
			} else {
				msg = "费率不合法：" + err.Error()
			}
		}
	}
	st := s.store.settings()
	if msg != "" {
		msg = `<div class="note">` + esc(msg) + `</div>`
	}
	checked := ""
	if st.DirectJump {
		checked = " checked"
	}
	adminPage(w, "全局设置", fmt.Sprintf(`<h1>全局设置</h1><div class="sub">商户没单独填费率时，用这里的默认值</div>%s
<form method="post" class="formcard">全局默认手续费（%%）
<input name="global_fee_rate" value="%s">
结算天数 D+<input name="settle_days" type="number" min="1" max="%d" value="%d" style="width:90px">
<button class="btn compact" type="submit">保存</button>
<div class="sub" style="margin:0 0 10px">结算天数 1~%d：入账后第 N 天的零点（东八区）才可提现，默认 1 即 D+1；改这个值只影响之后新入账的订单。</div>
<div class="note" style="margin-top:14px">
<label style="display:flex;gap:8px;align-items:center;cursor:pointer">
<input type="checkbox" name="direct_jump" value="1" style="width:auto;min-width:0;margin:0"%s> 下单后直接跳爱发电付款页（跳过金额确认页）</label>
<div class="sub" style="margin-top:6px">默认关闭：商店会先自动打开本平台的金额确认页，点「去付款」再到爱发电，付完会自动带回商家页面。开启后连确认页也跳过、直接到爱发电，但付款后不会自动跳回商家（发货不受影响，异步通知照常）。</div>
</div></form>
<div class="note">站点地址、爱发电收款账号、API Token、后台密码由首次启动的安装引导写入数据卷，这里改不了；要重装就清空数据卷里的数据库再启动。</div>`,
		msg, esc(st.GlobalFeeRate), maxSettleDays, st.settleDays(), maxSettleDays, checked))
}
