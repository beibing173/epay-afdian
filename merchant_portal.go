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
		{"/merchant/ledger", "账单"}, {"/merchant/logs", "通知日志"},
		{"/merchant/settings", "账户设置"}, {"/merchant/api", "接入信息"},
		{"/", "首页"}, {"/merchant/logout", "退出"},
	})
}

func merchantPage(w http.ResponseWriter, title, body string) {
	renderPage(w, title, merchantNavHTML(), "merchant", body)
}

func (s *server) merchantToken(m merchant) string {
	exp := time.Now().Add(24 * time.Hour).Unix()
	mac := hmac.New(sha256.New, sessionKey)
	_, _ = fmt.Fprintf(mac, "merchant|%s|%d|%s", m.PID, exp, m.Key)
	return fmt.Sprintf("%s|%d|%s", base64.RawURLEncoding.EncodeToString([]byte(m.PID)), exp, base64.RawURLEncoding.EncodeToString(mac.Sum(nil)))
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
	pid, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return merchant{}, false
	}
	m, err := s.store.merchant(string(pid))
	if err != nil || m.Status != 1 {
		return merchant{}, false
	}
	mac := hmac.New(sha256.New, sessionKey)
	_, _ = fmt.Fprintf(mac, "merchant|%s|%d|%s", m.PID, exp, m.Key)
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
				http.SetCookie(w, &http.Cookie{Name: merchantCookie, Value: s.merchantToken(m), Path: "/merchant", HttpOnly: true, Secure: s.secureCookie(r), SameSite: http.SameSiteLaxMode, Expires: time.Now().Add(24 * time.Hour)})
				http.Redirect(w, r, "/merchant/", http.StatusFound)
				return
			}
			portalPage(w, "商户登录", merchantLoginForm("商户号或密钥不对，或者商户被停用了"))
			return
		}
		portalPage(w, "商户登录", merchantLoginForm(""))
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
	return `<h1>商户中心</h1><p class="sub">请使用平台分配的商户号和密钥登录。</p>` + note + `
<form class="login" method="post">
<label>商户号 PID<input name="pid" placeholder="请输入商户号" autocomplete="username" autocapitalize="off" required></label>
<label>商户密钥 KEY<input name="key" type="password" placeholder="请输入密钥" autocomplete="current-password" required></label>
<button class="btn block">登录` + icon("arrow") + `</button></form>
<a class="switch" href="/admin/login">切换至管理登录</a>`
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
	case "/refund": // 退款登记已下线，旧书签跳回概览
		http.Redirect(w, r, "/merchant/", http.StatusFound)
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
	out, _ := s.store.merchantOrders(pid)
	return out
}

func (s *server) merchantHome(w http.ResponseWriter, m merchant) {
	now := time.Now().Unix()
	balances, err := s.store.balances(now)
	if err != nil {
		http.Error(w, "余额读取失败", 500)
		return
	}
	bal, avail := balances[m.PID].total, balances[m.PID].available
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
		rows = append(rows, []string{esc(o.OutTradeNo), esc(o.Name), "¥" + formatYuan(o.Money), "¥" + formatYuan(o.received()), st,
			fmtTime(o.CreatedAt, "01-02 15:04")})
	}
	body := fmt.Sprintf(`<h1>%s</h1>
<div class="sub">商户号 <code>%s</code> · <a href="/merchant/api">接入信息</a></div>
<div class="stats">
<div class="stat"><div class="k">当前余额</div><div class="v">¥%s</div></div>
<div class="stat"><div class="k">已结算（D+%d）</div><div class="v">¥%s</div></div>
<div class="stat"><div class="k">订单</div><div class="v">%d <small>笔</small></div></div>
<div class="stat"><div class="k">已支付</div><div class="v">%d <small>笔</small></div></div>
</div>
<div class="hint">余额仅供对账，结算请联系平台管理员。</div>
<h2>最近订单</h2>
%[9]s
<div class="hint"><a href="/merchant/orders">查看全部订单</a></div>
<h2>账户信息</h2>
%[8]s
<div class="hint"><a href="/merchant/settings">修改付款备注</a></div>`,
		esc(merchantName(m)), esc(m.PID), formatYuan(bal), s.store.settings().settleDays(), formatYuan(avail), len(os), paid,
		table([]string{"项目", "当前值"}, [][]string{
			{"手续费率", esc(m.effectiveRate(s.store.settings().GlobalFeeRate)) + " %"},
			{"手续费模式", mode},
			{"备注确认", remark},
			{"备注内容", esc(tpl)},
			{"结算周期", "D+" + strconv.Itoa(s.store.settings().settleDays())},
			{"商户状态", "启用"},
		}),
		table([]string{"商户订单号", "商品", "订单金额", "应付 / 实收", "状态", "时间"}, rows))
	merchantPage(w, "商户概览", body)
}

func (s *server) merchantOrders(w http.ResponseWriter, m merchant) {
	rows := [][]string{}
	for _, o := range s.myOrders(m.PID) {
		st, nt := "待付款", "—"
		if o.Paid {
			st = "已支付"
			nt = notifyLabel(o.NotifyState)
		}
		rows = append(rows, []string{esc(o.OutTradeNo), copyValue(o.TradeNo), esc(o.Type), esc(o.Name),
			"¥" + formatYuan(o.Money), "¥" + formatYuan(o.FeeAmount), "¥" + formatYuan(o.received()),
			st, nt, fmtTime(o.CreatedAt, "01-02 15:04")})
	}
	merchantPage(w, "我的订单", `<h1>我的订单</h1><div class="sub">展开订单可查看平台单号、手续费与通知状态。</div>`+
		table([]string{"商户订单号", "平台单号", "方式", "商品", "订单金额", "手续费", "应付 / 实收", "状态", "通知", "时间"}, rows))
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
			fmtTime(l.CreatedAt, "01-02 15:04"),
			settlementLabel(l.AvailableAt)})
	}
	merchantPage(w, "账单", `<h1>账单</h1><div class="sub">订单按原额入账，手续费单独记一笔负数流水；提现功能已停用，本页仅供核对</div>`+
		table([]string{"金额", "类型", "关联订单", "说明", "记账时间", "结算标记"}, rows))
}

func (s *server) merchantLogs(w http.ResponseWriter, m merchant) {
	logs, _ := s.store.notifyLogs(m.PID)
	rows := [][]string{}
	for _, l := range logs {
		rows = append(rows, []string{esc(l.TradeNo), esc(l.OrderNo), esc(l.URL), esc(l.Result), fmtTime(l.CreatedAt, "01-02 15:04")})
	}
	merchantPage(w, "通知日志", `<h1>通知日志</h1><div class="sub">给商户 notify_url 发异步通知的结果；失败会自动重试</div>`+
		table([]string{"平台单号", "商户订单号", "通知地址", "结果", "时间"}, rows))
}

func (s *server) merchantAPIInfo(w http.ResponseWriter, m merchant) {
	site := s.getConfig().SiteURL
	body := fmt.Sprintf(`<h1>接入信息</h1>
<div class="sub">在商户程序中选择易支付，并填写网关地址、商户号与密钥。</div>
%s
<h2>接口地址</h2>
%s
<h2>MD5 签名规则</h2>
<div class="note">
1. 除 <code>sign</code>、<code>sign_type</code> 外的参数按参数名 ASCII 升序排序；<br>
2. 拼成 <code>k=v&k=v</code>（值不 URL 编码、空值不参与）；<br>
3. 末尾直接接上商户密钥，做 32 位小写 MD5，作为 <code>sign</code>；<br>
4. <code>sign_type=MD5</code>。异步通知用同一套规则验签，商户回 <code>success</code> 才算收到。
</div>
<div class="hint">通知参数：trade_no / out_trade_no / type / name / money / trade_status=TRADE_SUCCESS / sign / sign_type；同步返回会跳回 return_url 并带上商户订单号。</div>`,
		table([]string{"项目", "值"}, [][]string{
			{"支付网关", copyValue(site)}, {"商户号 PID", copyValue(m.PID)},
			{"商户密钥 KEY", secretValue(m.Key)},
			{"手续费率", esc(m.effectiveRate(s.store.settings().GlobalFeeRate)) + " %"},
		}),
		table([]string{"用途", "地址"}, [][]string{
			{"页面收银台", copyValue(site + "/submit.php")},
			{"API 下单", copyValue(site + "/mapi.php")},
			{"订单查询", copyValue(site + "/api.php?act=order")},
			{"商户余额", copyValue(site + "/api.php?act=query")},
		}))
	merchantPage(w, "接入信息", body)
}

// merchantSettings 让商户自己改备注确认开关与备注内容模板，费率等仍由平台后台管。
func (s *server) merchantSettings(w http.ResponseWriter, r *http.Request, m merchant) {
	msg := ""
	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		fresh, err := s.store.updateRemarks(m, r.PostForm.Get("remark_required") != "", normalizeRemarkTemplate(r.PostForm.Get("remark_template")))
		if err != nil {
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
<p class="sub">修改对之后创建的订单生效。</p>%s
<form method="post" class="formcard">
<label><input type="checkbox" name="remark_required" value="1"%s> 核对付款备注</label>
<p class="hint">开启后，买家需将收银台提供的文字粘贴至爱发电订单备注中。</p>
<label>备注模板<input name="remark_template" value="%s" maxlength="200" placeholder="留空使用默认模板"></label>
<p class="hint">可用变量：{out_trade_no} 商户订单号、{trade_no} 平台单号、{money} 订单金额、{pay_amount} 实付金额、{shop} 商户名。</p>
<button class="btn" type="submit">保存设置</button></form>
<h2>当前备注示例</h2>
<div class="note"><span class="code">%s</span></div>
<h2>结算周期</h2><p class="hint">D+%d，入账后第 %d 天零点标记为已结算。费率和周期由平台设置。</p>`,
		msg, checked, esc(m.RemarkTemplate), esc(remarkText(m.RemarkTemplate, sample, shop)), days, days)
	merchantPage(w, "账户设置", body)
}

func indexPage(w http.ResponseWriter) {
	portalPage(w, "收款工作台", `<h1>收款工作台</h1>
<p class="sub">请选择登录身份</p>
<div class="entries">
<a href="/merchant/login">`+icon("merchants")+`<span><strong>商户中心</strong><small>查询订单、核对账单与接入信息</small></span>`+icon("arrow")+`</a>
<a href="/admin/login">`+icon("admin")+`<span><strong>管理后台</strong><small>管理商户、处理订单与配置收款</small></span>`+icon("arrow")+`</a>
</div>`)
}
