package main

// 商户自助中心：商户用自己的 pid + 密钥登录，只能看到自己名下的订单、账单和接入信息。
// 平台管理员的 /admin/ 与这里是两套入口，互不混用。

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"html"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const merchantCookie = "epay_merchant"

func merchantNavHTML() string {
	return navHTML([][2]string{
		{"/merchant/", "概览"}, {"/merchant/orders", "我的订单"},
		{"/merchant/ledger", "账单"},
		{"/merchant/refund", "退款登记"}, {"/merchant/logs", "通知日志"},
		{"/merchant/settings", "账户设置"}, {"/merchant/api", "接入信息"},
		{"/", "首页"}, {"/merchant/logout", "退出"},
	})
}

func merchantPage(w http.ResponseWriter, title, body string) {
	dashboardPage(w, title, merchantNavHTML(), body)
}

func (s *server) merchantToken(m merchant) string {
	exp := time.Now().Add(24 * time.Hour).Unix()
	mac := hmac.New(sha256.New, []byte(s.getConfig().AdminPass+"|"+m.Key))
	_, _ = fmt.Fprintf(mac, "merchant|%s|%d", m.PID, exp)
	return fmt.Sprintf("%s|%d|%s", m.PID, exp, base64.RawURLEncoding.EncodeToString(mac.Sum(nil)))
}

// merchantOf 从签名 cookie 还原商户；每次都重读商户表，停用/改密钥后旧 cookie 立即失效。
func (s *server) merchantOf(r *http.Request) (merchant, bool) {
	c, err := r.Cookie(merchantCookie)
	if err != nil {
		return merchant{}, false
	}
	parts := strings.SplitN(c.Value, "|", 3)
	if len(parts) != 3 {
		return merchant{}, false
	}
	exp, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || exp < time.Now().Unix() {
		return merchant{}, false
	}
	m, err := s.store.merchant(parts[0])
	if err != nil || m.Status != 1 {
		return merchant{}, false
	}
	mac := hmac.New(sha256.New, []byte(s.getConfig().AdminPass+"|"+m.Key))
	_, _ = fmt.Fprintf(mac, "merchant|%s|%d", m.PID, exp)
	want := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(parts[2]), []byte(want)) {
		return merchant{}, false
	}
	return m, true
}

func (s *server) registerMerchant(mux *http.ServeMux) {
	mux.HandleFunc("/merchant/login", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			_ = r.ParseForm()
			pid, key := strings.TrimSpace(r.PostForm.Get("pid")), strings.TrimSpace(r.PostForm.Get("key"))
			m, err := s.store.merchant(pid)
			if err == nil && m.Status == 1 && hmac.Equal([]byte(m.Key), []byte(key)) && key != "" {
				http.SetCookie(w, &http.Cookie{Name: merchantCookie, Value: s.merchantToken(m), Path: "/merchant", HttpOnly: true, SameSite: http.SameSiteLaxMode, Expires: time.Now().Add(24 * time.Hour)})
				http.Redirect(w, r, "/merchant/", http.StatusFound)
				return
			}
			page(w, "商户登录", merchantLoginForm("商户号或密钥不对，或者商户被停用了"))
			return
		}
		page(w, "商户登录", merchantLoginForm(""))
	})
	mux.HandleFunc("/merchant/logout", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: merchantCookie, Value: "", Path: "/merchant", MaxAge: -1})
		http.Redirect(w, r, "/merchant/login", http.StatusFound)
	})
	mux.HandleFunc("/merchant/", func(w http.ResponseWriter, r *http.Request) {
		m, ok := s.merchantOf(r)
		if !ok {
			http.Redirect(w, r, "/merchant/login", http.StatusFound)
			return
		}
		s.merchantRouter(w, r, m)
	})
}

func merchantLoginForm(err string) string {
	note := ""
	if err != "" {
		note = `<div class="note">` + html.EscapeString(err) + `</div>`
	}
	return `<h1>商户中心</h1><div class="sub">用商户号 PID 和商户密钥登录，查看订单、账单和接入信息</div>` + note +
		`<form method="post" style="font-size:13px;line-height:2.6">
<label>商户号 PID</label><br><input name="pid" placeholder="例如 1001" ><br>
<label>商户密钥 KEY</label><br><input name="key" type="password" placeholder="后台建商户时设的密钥" style="margin-bottom:14px"><br>
<button class="btn" type="submit">登录</button></form>
<div class="hint" style="margin-top:18px">没有商户号？找平台管理员在后台「商户」里给你建一个。</div>`
}

func (s *server) merchantRouter(w http.ResponseWriter, r *http.Request, m merchant) {
	switch strings.TrimPrefix(r.URL.Path, "/merchant") {
	case "/", "":
		s.merchantHome(w, m)
	case "/orders":
		s.merchantOrders(w, m)
	case "/ledger":
		s.merchantLedger(w, m)
	case "/withdraw": // 提现已停用，旧书签跳到账单
		http.Redirect(w, r, "/merchant/ledger", http.StatusFound)
	case "/refund":
		s.merchantRefund(w, r, m)
	case "/logs":
		s.merchantLogs(w, m)
	case "/api":
		s.merchantAPIInfo(w, m)
	case "/settings":
		s.merchantSettings(w, r, m)
	default:
		http.NotFound(w, r)
	}
}

// myOrders 只取当前商户的订单，按创建时间倒序。
func (s *server) myOrders(pid string) []order {
	all, _ := s.store.orders()
	out := make([]order, 0)
	for _, o := range all {
		if o.PID == pid {
			out = append(out, o)
		}
	}
	return out
}

func (s *server) merchantHome(w http.ResponseWriter, m merchant) {
	now := time.Now().Unix()
	bal, _ := s.store.balanceOf(m.PID)
	avail, _ := s.store.availableForWithdraw(m.PID, now)
	os := s.myOrders(m.PID)
	paid := 0
	for _, o := range os {
		if o.Paid {
			paid++
		}
	}
	mode := "用户承担（加价到实付）"
	if m.mode() == feeModeMerchant {
		mode = "商户承担（结算扣减）"
	}
	remark := "关"
	if m.RemarkRequired {
		remark = "开（备注必须匹配才入账）"
	}
	tpl := m.RemarkTemplate
	if tpl == "" {
		tpl = "（默认）" + defaultRemarkTemplate
	}
	rows := [][]string{}
	for i, o := range os {
		if i >= 5 {
			break
		}
		st := "待付款"
		if o.Paid {
			st = "已支付"
		}
		rows = append(rows, []string{esc(o.OutTradeNo), esc(o.Name), "¥" + formatYuan(o.Money), "¥" + formatYuan(o.PayAmount), st,
			time.Unix(o.CreatedAt, 0).Format("01-02 15:04")})
	}
	body := fmt.Sprintf(`<h1>您好，%s</h1>
<div class="sub">商户号 <code>%s</code> · <a href="/merchant/api">查看接入信息（PID / 密钥 / 接口地址）</a></div>
<div class="stats">
<div class="stat"><div class="k">当前余额</div><div class="v">¥%s</div></div>
<div class="stat"><div class="k">已结算（D+%d）</div><div class="v">¥%s</div></div>
<div class="stat"><div class="k">订单</div><div class="v">%d <small>笔</small></div></div>
<div class="stat"><div class="k">已支付</div><div class="v">%d <small>笔</small></div></div>
</div>
<div class="note">提现功能已停用：余额只作账单记录，需要结算请与平台管理员线下处理。「已结算」按 D+N 标记，不再代表可申请提现。</div>
<h2>账户设置</h2>
<div class="hint"><a href="/merchant/settings">修改备注确认与备注内容 →</a></div>
%s
<h2>最近订单</h2>
%s
<div class="hint"><a href="/merchant/orders">查看全部订单 →</a></div>`,
		esc(m.Name), esc(m.PID), formatYuan(bal), s.store.settings().settleDays(), formatYuan(avail), len(os), paid,
		table([]string{"项目", "当前值"}, [][]string{
			{"手续费率", esc(m.effectiveRate(s.store.settings().GlobalFeeRate)) + " %"},
			{"手续费模式", mode},
			{"备注确认", remark},
			{"备注内容", esc(tpl)},
			{"结算周期", "D+" + strconv.Itoa(s.store.settings().settleDays())},
			{"商户状态", "启用"},
		}),
		table([]string{"商户订单号", "商品", "订单金额", "用户实付", "状态", "时间"}, rows))
	merchantPage(w, "商户概览", body)
}

func (s *server) merchantOrders(w http.ResponseWriter, m merchant) {
	rows := [][]string{}
	for _, o := range s.myOrders(m.PID) {
		st, nt := "待付款", "—"
		if o.Paid {
			st = "已支付"
			nt = o.NotifyState
		}
		rows = append(rows, []string{esc(o.OutTradeNo), esc(o.TradeNo), esc(o.Type), esc(o.Name),
			"¥" + formatYuan(o.Money), "¥" + formatYuan(o.FeeAmount), "¥" + formatYuan(o.PayAmount),
			st, nt, time.Unix(o.CreatedAt, 0).Format("01-02 15:04")})
	}
	merchantPage(w, "我的订单", `<h1>我的订单</h1><div class="sub">只看得到自己商户号下的订单；金额单位元，手续费按商户设置计算</div>`+
		table([]string{"商户订单号", "平台单号", "方式", "商品", "订单金额", "手续费", "用户实付", "状态", "通知", "时间"}, rows))
}

func (s *server) merchantLedger(w http.ResponseWriter, m merchant) {
	ls, _ := s.store.ledger(m.PID)
	rows := [][]string{}
	for _, l := range ls {
		kind := map[string]string{"order": "订单入账", "fee": "手续费扣减", "withdraw": "提现"}[l.Kind]
		if kind == "" {
			kind = l.Kind
		}
		rows = append(rows, []string{"¥" + formatYuan(l.Amount), kind, esc(l.OrderNo), esc(l.Note),
			time.Unix(l.CreatedAt, 0).Format("01-02 15:04"),
			time.Unix(l.AvailableAt, 0).Format("01-02 00:00")})
	}
	merchantPage(w, "账单", `<h1>账单</h1><div class="sub">订单按原额入账，手续费单独记一笔负数流水；提现功能已停用，本页仅供核对</div>`+
		table([]string{"金额", "类型", "关联订单", "说明", "记账时间", "结算标记"}, rows))
}

func (s *server) merchantRefund(w http.ResponseWriter, r *http.Request, m merchant) {
	msg := ""
	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		f := r.PostForm
		amount, err := parseCents(strings.TrimSpace(f.Get("money")))
		no := strings.TrimSpace(f.Get("trade_no"))
		if err != nil || amount <= 0 || no == "" {
			msg = `<div class="badbox">平台和订单号要填全，金额填数字（元）。</div>`
		} else {
			// 只允许登记自己名下的订单，避免替别人提单。
			ok := false
			for _, o := range s.myOrders(m.PID) {
				if o.TradeNo == no || o.OutTradeNo == no {
					ok = true
					break
				}
			}
			if !ok {
				msg = `<div class="badbox">这个订单号不在你名下，没法登记。</div>`
			} else {
				_ = s.store.addRefundCase(refundCase{ID: newID(), PID: m.PID, TradeNo: no, Money: amount,
					Reason: strings.TrimSpace(f.Get("reason")), Status: "pending", CreatedAt: time.Now().Unix()})
				msg = `<div class="okbox">已登记，平台会人工处理。爱发电没有退款 API，钱实际退不退由平台线下处理。</div>`
			}
		}
	}
	cases, _ := s.store.refundCases()
	rows := [][]string{}
	for _, c := range cases {
		if c.PID != m.PID {
			continue
		}
		rows = append(rows, []string{esc(c.TradeNo), "¥" + formatYuan(c.Money), esc(c.Reason), esc(c.Status),
			time.Unix(c.CreatedAt, 0).Format("01-02 15:04")})
	}
	merchantPage(w, "退款登记", `<h1>退款登记</h1>
<div class="sub">爱发电没有退款接口，这里只做登记，平台在后台看到后线下人工处理</div>`+msg+
		`<form method="post" class="formcard">
订单号 <input name="trade_no" placeholder="平台单号或商户订单号"> 金额（元）<input name="money" placeholder="100.00"><br>
原因 <input name="reason" size="40">
<button class="btn compact" type="submit">提交登记</button></form>
<h2>我的登记</h2>`+table([]string{"订单号", "金额", "原因", "状态", "时间"}, rows))
}

func (s *server) merchantLogs(w http.ResponseWriter, m merchant) {
	mine := map[string]bool{}
	for _, o := range s.myOrders(m.PID) {
		mine[o.OutTradeNo] = true
	}
	logs, _ := s.store.notifyLogs()
	rows := [][]string{}
	for _, l := range logs {
		if !mine[l.OrderNo] {
			continue
		}
		rows = append(rows, []string{esc(l.OrderNo), esc(l.URL), esc(l.Result), time.Unix(l.CreatedAt, 0).Format("01-02 15:04")})
	}
	merchantPage(w, "通知日志", `<h1>通知日志</h1><div class="sub">给商户 notify_url 发异步通知的结果；失败会自动重试</div>`+
		table([]string{"平台单号", "通知地址", "结果", "时间"}, rows))
}

func (s *server) merchantAPIInfo(w http.ResponseWriter, m merchant) {
	site := s.getConfig().SiteURL
	body := fmt.Sprintf(`<h1>接入信息</h1>
<div class="sub">按彩虹易支付协议对接，下面这些值直接填到你的商户程序里</div>
%s
<h2>接口地址</h2>
%s
<h2>MD5 签名规则</h2>
<div class="note" class="notebox">
① 除 <code>sign</code>、<code>sign_type</code> 外的参数按参数名 ASCII 升序排序；<br>
② 拼成 <code>k=v&k=v</code>（值不 URL 编码、空值不参与）；<br>
③ 末尾直接接上商户密钥，做 32 位小写 MD5，作为 <code>sign</code>；<br>
④ <code>sign_type=MD5</code>。异步通知用同一套规则验签，商户回 <code>success</code> 才算收到。
</div>
<div class="hint">通知参数：trade_no / out_trade_no / type / name / money / trade_status=TRADE_SUCCESS / sign / sign_type；同步返回会跳回 return_url 并带上商户订单号。</div>`,
		table([]string{"项目", "值"}, [][]string{
			{"商户号 PID", `<code>` + esc(m.PID) + `</code>`},
			{"商户密钥 KEY", `<code>` + esc(m.Key) + `</code>`},
			{"手续费率", esc(m.effectiveRate(s.store.settings().GlobalFeeRate)) + " %"},
		}),
		table([]string{"用途", "地址"}, [][]string{
			{"页面收银台", `<code>` + esc(site) + `/submit.php</code>`},
			{"API 下单", `<code>` + esc(site) + `/mapi.php</code>`},
			{"订单查询", `<code>` + esc(site) + `/api.php?act=order</code>`},
			{"商户余额", `<code>` + esc(site) + `/api.php?act=query</code>`},
			{"退款（仅登记）", `<code>` + esc(site) + `/api.php?act=refund</code>`},
		}))
	merchantPage(w, "接入信息", body)
}

// merchantSettings 让商户自己改备注确认开关与备注内容模板，费率等仍由平台后台管。
func (s *server) merchantSettings(w http.ResponseWriter, r *http.Request, m merchant) {
	msg := ""
	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		fresh, err := s.store.merchant(m.PID)
		if err != nil {
			fresh = m
		}
		fresh.RemarkRequired = r.PostForm.Get("remark_required") != ""
		fresh.RemarkTemplate = normalizeRemarkTemplate(r.PostForm.Get("remark_template"))
		if err := s.store.saveMerchant(fresh); err != nil {
			msg = `<div class="badbox">保存失败：` + esc(err.Error()) + `</div>`
		} else {
			m = fresh
			msg = `<div class="note">已保存，之后的新订单立即生效</div>`
		}
	}
	checked := ""
	if m.RemarkRequired {
		checked = " checked"
	}
	shop := m.Name
	if shop == "" {
		shop = m.PID
	}
	sample := order{OutTradeNo: "SAMPLE202701020001", TradeNo: "E2027010200012345", Money: 10000, PayAmount: 10600}
	days := s.store.settings().settleDays()
	body := fmt.Sprintf(`<h1>账户设置</h1>
<div class="sub">这里只管付款备注；费率、承担方式、商户状态由平台后台设置</div>%s
<form method="post" class="formcard">
<label style="display:flex;gap:8px;align-items:center;cursor:pointer">
<input type="checkbox" name="remark_required" value="1" style="width:auto;min-width:0;margin:0"%s> 开启订单备注确认</label>
<div class="sub" style="margin:4px 0 10px">开启后，收银台会要求买家把下面这行字原样填进爱发电订单备注；到账时核对备注里是否含订单号或这行字。</div>
备注内容模板 <input name="remark_template" value="%s" size="46" placeholder="留空用默认"><br>
<div class="sub" style="margin:0 0 10px">变量：{out_trade_no} 商户订单号、{trade_no} 平台单号、{money} 订单金额、{pay_amount} 实付金额、{shop} 商户名；最多 200 字。</div>
<button class="btn compact" type="submit">保存</button></form>
<h2>效果预览</h2>
<div class="note">买家在收银台会看到：<br><span class="code">%s</span></div>
<div class="note">当前结算标记：D+%d（入账后第 %d 天零点记为已结算），由平台在「全局设置」里调整；提现功能已停用，这只是账单标记。</div>`,
		msg, checked, esc(m.RemarkTemplate), esc(remarkText(m.RemarkTemplate, sample, shop)), days, days)
	merchantPage(w, "账户设置", body)
}

// indexPage 给根路径一个明确入口，免得只有 /admin/ 一个后台看着像少了东西。
func indexPage(w http.ResponseWriter) {
	page(w, "易支付 · 爱发电收款", `<div class="payhead"><div class="payicon">◈</div>
<h1>支付服务</h1><div class="sub">易支付协议兼容 · 爱发电收款透传</div></div>
<div class="entry-grid">
<a class="entry" href="/merchant/login"><span class="entry-ico">▤</span><b>商户中心</b>
<span>查订单 · 看账单 · 备注设置 · 接入信息</span><em>PID + 商户密钥 →</em></a>
<a class="entry" href="/admin/login"><span class="entry-ico">⚙</span><b>平台管理后台</b>
<span>管理商户 · 订单 · 账单 · 全局设置</span><em>后台密码 →</em></a>
</div>
<div class="hint">商户程序对接时，「易支付接口地址」填本服务的站点根地址（不带 /submit.php）。</div>`)
}
