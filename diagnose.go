package main

// 回调诊断：把「有没有收到回调、查单返回什么、为什么没入账」从容器日志搬到后台页面上，
// 并提供手动对账与按查单结果补单，避免只能等 5 分钟定时任务。

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

func prefix(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}

func (s *server) logCallback(kind, result, detail, trade, remote string) {
	if err := s.store.addCallbackLog(callbackLog{
		ID: newID(), Kind: kind, Result: result, Detail: detail,
		TradeNo: trade, Remote: remote, CreatedAt: time.Now().Unix(),
	}); err != nil {
		slog.Error("回调日志写入失败", "kind", kind, "trade", trade, "error", err)
	}
}

// ---------- 后台：回调诊断 ----------

func (s *server) adminCallbacks(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		f := r.PostForm
		switch f.Get("kind") {
		case "reconcile":
			ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
			s.reconcile(ctx)
			cancel()
			s.logCallback("reconcile", "手动对账已执行", "已请求分批对账，详情见对账日志", "", r.RemoteAddr)
		case "replay":
			s.replayWebhookAction(r, f.Get("id"))
		case "force":
			no := strings.TrimSpace(f.Get("trade_no"))
			if no != "" {
				ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
				list, _, err := s.afdianClient().query(ctx, map[string]string{"out_trade_no": no})
				cancel()
				if err != nil {
					s.logCallback("diagnose", "手动补单失败：查单报错", err.Error(), no, r.RemoteAddr)
				} else {
					done := false
					for _, a := range list {
						if a.TradeNo != no {
							continue
						}
						done = true
						if a.Status != 2 {
							s.logCallback("diagnose", "交易未完成", fmt.Sprintf("status=%d", a.Status), no, r.RemoteAddr)
							continue
						}
						if e := s.markPaid(a); e != nil {
							s.logCallback("diagnose", "手动补单被拒", e.Error(), no, r.RemoteAddr)
						} else {
							s.logCallback("diagnose", "手动补单完成", "已按查单结果入账", no, r.RemoteAddr)
						}
					}
					if !done {
						s.logCallback("diagnose", "手动补单没找到订单", fmt.Sprintf("查单返回 %d 条", len(list)), no, r.RemoteAddr)
					}
				}
			}
		}
		http.Redirect(w, r, "/admin/callbacks", http.StatusFound)
		return
	}

	logs := s.store.callbackLogs()
	site := s.getConfig().SiteURL
	webhookURL := site + "/afdian"
	events := s.store.webhookEvents()
	last := "从未收到过"
	webhookCount := len(events)
	if webhookCount > 0 {
		last = fmtTime(events[0].CreatedAt, "2006-01-02 15:04:05")
	}
	top := ""
	if webhookCount == 0 {
		top = `<div class="badbox"><b>没有保留的回调记录</b><br>
爱发电没有把订单通知推给本服务。按顺序检查这三项：<ul>
<li>爱发电 <a href="https://ifdian.net/dashboard/dev" target="_blank">开发者后台</a> 的「通知地址」必须是 <code>` + esc(webhookURL) + `</code>（不是后台页面地址，也不是 /submit.php）</li>
<li>反代必须把 <code>POST /afdian</code> 原样转发到容器 1457，不能加鉴权、不能做 301/302 跳转、不能丢请求体</li>
<li>从公网打开 <code>` + esc(site) + `/healthz</code> 应返回 <code>{"status":"ok"}</code>；打不开说明域名/反代没通</li>
</ul>注意：即使回调没到，下面的「立即对账」也能主动查爱发电把订单补上；若对账也查不到，说明这笔付款没带上自定义订单号或不是这个 user_id 的账号。</div>`
	} else {
		top = fmt.Sprintf(`<div class="okbox"><b>最近保留 %d 次回调</b><br>最后一次活动：%s。下面是每次回调的逐步结果，看「结果」列就知道卡在哪一步。</div>`,
			webhookCount, esc(last))
	}

	// 查单诊断结果
	diagHTML := ""
	if no := strings.TrimSpace(r.URL.Query().Get("check")); no != "" {
		diagHTML = s.diagnoseOrder(r.Context(), no)
	}

	rows := [][]string{}
	for _, l := range logs {
		if len(rows) >= 80 {
			break
		}
		rows = append(rows, []string{
			fmtTime(l.CreatedAt, "01-02 15:04:05"),
			statusTag(l.Result), esc(l.TradeNo), esc(l.Detail), esc(l.Remote),
		})
	}
	form := `<h1>回调诊断</h1><div class="sub">检查爱发电通知、查单和入账记录。</div>` + top + `
<h2>连接信息</h2>
` + table([]string{"项目", "值"}, [][]string{
		{"爱发电通知地址", `<code>` + esc(webhookURL) + `</code>`},
		{"当前站点地址", `<code>` + esc(site) + `</code>`},
		{"存活检查", `<code>` + esc(site) + `/healthz</code>`},
		{"自动对账", fmt.Sprintf("每 %d 分钟一次，只处理未支付订单；间隔在「全局设置」里改", s.store.settings().reconcileMinutes())},
	}) + `
<h2>手动操作</h2>
<div class="formcard actions">
<form method="post" ><input type="hidden" name="kind" value="reconcile">
<button class="btn compact" type="submit">立即对账</button></form>
<form method="post" ><input type="hidden" name="kind" value="force">
<input name="trade_no" placeholder="爱发电订单号 out_trade_no" aria-label="爱发电订单号">
<button class="btn compact" type="submit">按查单结果补单</button></form>
</div>
<h2>按订单号诊断</h2>
<div class="formcard actions"><form method="get" action="/admin/callbacks">
<input name="check" placeholder="平台单号 或 爱发电订单号" aria-label="诊断订单号">
<button class="btn compact" type="submit">查爱发电并比对</button></form></div>` + diagHTML + `
<h2>最近 80 条记录</h2>` +
		table([]string{"时间", "结果", "订单号", "详情", "来源"}, rows)

	// 原始回调正文留了最近 50 条，爱发电漏推或当时查单失败时可以一键重放。
	replayRows := [][]string{}
	for _, ev := range events {
		if len(replayRows) >= 20 {
			break
		}
		replayRows = append(replayRows, []string{
			fmtTime(ev.CreatedAt, "01-02 15:04:05"),
			esc(prefix(ev.Result, 40)), esc(prefix(strings.ReplaceAll(ev.Raw, "\n", " "), 110)), esc(ev.Remote),
			fmt.Sprintf(`<form method="post"><input type="hidden" name="kind" value="replay"><input type="hidden" name="id" value="%s">
<button class="btn compact" type="submit">重放</button></form>`, esc(ev.ID)),
		})
	}
	form += `<h2>原始回调与重放</h2><div class="sub">爱发电当时推送失败、或我们这边查单报错时，用「重放」把原始正文重新走一遍；只保留最近 50 条</div>` +
		table([]string{"时间", "当时结果", "正文片段", "来源", "操作"}, replayRows)
	adminPage(w, "回调诊断", form)
}

// diagnoseOrder 主动查爱发电，把本地订单的期望值和接口实际返回逐项比对。
func (s *server) diagnoseOrder(ctx context.Context, no string) string {
	o, err := s.store.orderByTradeNo(no)
	if err != nil {
		o, err = s.store.indexedOrder("by_afdian", no)
	}
	if err != nil {
		o, err = s.store.orderByPaymentRef(no)
	}
	if err != nil {
		s.logCallback("diagnose", "本地找不到这个订单", "检查订单号是否填对", no, "")
		return `<div class="badbox"><b>本地订单库里没有 ` + esc(no) + `</b><br>请从订单页复制平台单号，尚未入账的爱发电单号可用于上方补单。</div>`
	}

	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	client := s.afdianClient()
	var found *afdianOrder
	var qerr error
	// 已入账订单按真实爱发电交易号查，避免把平台单号当作爱发电订单号。
	if o.AfdianTradeNo != "" {
		list, _, e := client.query(ctx, map[string]string{"out_trade_no": o.AfdianTradeNo})
		qerr = e
		for i := range list {
			if list[i].TradeNo == o.AfdianTradeNo {
				found = &list[i]
				break
			}
		}
	}
	// 再全量翻页找 custom_order_id（回调没到时的兜底路径）
	if found == nil {
		for page := 1; page <= 20; page++ {
			l, total, err := client.query(ctx, map[string]int{"page": page})
			if err != nil {
				qerr = err
				break
			}
			for i := range l {
				if (o.AfdianTradeNo == "" && l[i].CustomOrderID == o.paymentRef()) || (o.AfdianTradeNo != "" && l[i].TradeNo == o.AfdianTradeNo) {
					found = &l[i]
					break
				}
			}
			if found != nil || page >= total {
				break
			}
		}
	}

	want := o.PayAmount
	local := table([]string{"项目", "本地订单"}, [][]string{
		{"付款引用 / custom_order_id", `<code>` + esc(o.paymentRef()) + `</code>`},
		{"期望实付（custom_price）", "¥" + formatYuan(want) + "（订单 ¥" + formatYuan(o.Money) + "，手续费 ¥" + formatYuan(o.FeeAmount) + "）"},
		{"手续费模式", map[string]string{feeModeUser: "用户承担（加价）", feeModeMerchant: "商户承担（扣减）"}[o.FeeMode]},
		{"备注确认", map[bool]string{true: "开启，需含订单号或整段备注", false: "关闭"}[o.RemarkNeed]},
		{"期望备注内容", func() string {
			if o.RemarkNeed && o.RemarkExpect != "" {
				return `<code>` + esc(o.RemarkExpect) + `</code>`
			}
			return "—"
		}()},
		{"当前状态", map[bool]string{true: "已支付", false: "未支付"}[o.Paid]},
	})
	if qerr != nil && found == nil {
		s.logCallback("diagnose", "诊断查单失败", qerr.Error(), no, "")
		return `<h2>诊断结果：` + esc(no) + `</h2>` + local +
			`<div class="badbox"><b>爱发电接口查单失败</b><br>` + esc(qerr.Error()) +
			`<br>先去「爱发电连接检查」确认凭证；也可能是 <code>out_trade_no</code> 精确查询不被支持，但全量翻页同样失败。</div>`
	}
	if found == nil {
		s.logCallback("diagnose", "爱发电查不到这笔订单", "本地期望 custom_order_id="+o.paymentRef(), no, "")
		return `<h2>诊断结果：` + esc(no) + `</h2>` + local +
			`<div class="badbox"><b>爱发电 API 里查不到这笔订单</b><br>
回调通知地址配没配都不影响主动查单，所以请核对收款账号与交易记录，诊断仅检查前 20 页。常见原因：<ul>
<li>付款时没走本平台收银台的「去付款」链接，而是自己去爱发电主页发电了</li>
<li>爱发电自选金额页面把 <code>custom_order_id</code> 丢了，或付款时改了金额</li>
<li>安装向导里填的 <code>user_id</code> 不是收这笔钱的爱发电账号</li>
<li>爱发电订单列表有延迟，等一两分钟再点一次「立即对账」</li></ul></div>`
	}

	a := *found
	got, pe := parseCents(a.TotalAmount)
	checks := [][]string{
		{"爱发电订单号 out_trade_no", `<code>` + esc(a.TradeNo) + `</code>`},
		{"自定义订单号 custom_order_id", `<code>` + esc(a.CustomOrderID) + `</code>`},
		{"订单金额 total_amount", "¥" + formatYuan(got) + "（原始 " + esc(a.TotalAmount) + "）"},
		{"订单状态 status", fmt.Sprintf("%d（%s）", a.Status, map[int]string{2: "已完成", 1: "未完成/待付款", 3: "已退款"}[a.Status])},
		{"订单备注 remark", esc(prefix(a.Remark, 120))},
	}
	problems := []string{}
	if _, err := s.store.orderByPaymentRef(o.paymentRef()); err == errAmbiguous {
		problems = append(problems, "历史商户订单号重复，请核实商户和平台单号后人工认领。")
	}
	if a.CustomOrderID != o.paymentRef() {
		problems = append(problems, "自定义订单号对不上：爱发电是 "+esc(a.CustomOrderID)+"，本地期望 "+esc(o.paymentRef())+"。这笔付款没带上正确的 custom_order_id，无法自动认领。")
	}
	if a.Status != 2 {
		problems = append(problems, fmt.Sprintf("爱发电订单状态是 %d，不是已完成的 2，所以不会入账。", a.Status))
	}
	if pe != nil || got != want {
		problems = append(problems, fmt.Sprintf("金额对不上：本地期望实付 ¥%s，爱发电返回 ¥%s。最常见是付款时在自选金额页改了金额；手续费加价模式下必须付含手续费的金额。", formatYuan(want), formatYuan(got)))
	}
	if o.RemarkNeed && !remarkMatches(o, a.Remark) {
		problems = append(problems, "备注不匹配：这个商户开了备注确认，爱发电返回的 remark 里既没有 "+esc(o.OutTradeNo)+"，也没有期望备注 "+esc(o.RemarkExpect)+"。")
	}
	conclusion := ""
	if len(problems) == 0 {
		conclusion = `<div class="okbox"><b>各项都匹配，应该能入账</b><br>如果订单仍显示未支付，点上面的「立即对账」或「按查单结果补单」；补单后商户 notify_url 会自动收到通知。</div>`
		s.logCallback("diagnose", "诊断通过", "查单与本地订单各项匹配", no, "")
	} else {
		conclusion = `<div class="badbox"><b>找到订单了，但入账条件不满足</b><ul>`
		for _, p := range problems {
			conclusion += `<li>` + p + `</li>`
		}
		conclusion += `</ul></div>`
		s.logCallback("diagnose", "诊断发现不匹配", strings.Join(problems, " | "), no, "")
	}
	return `<h2>诊断结果：` + esc(no) + `</h2>` + local + `<h2>爱发电接口实际返回</h2>` + table([]string{"字段", "值"}, checks) + conclusion
}
