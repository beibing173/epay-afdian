package main

import (
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
)

func renderError(w http.ResponseWriter, msg string) {
	page(w, "出错了", `<div class="payhead"><div class="payicon">!</div>
<h1>没法继续付款</h1><div class="sub">请回到商家页面重新下单</div></div>
<div class="badbox">`+html.EscapeString(msg)+`</div>
<a class="btn block ghost" href="javascript:history.back()">返回上一页</a>`)
}

func renderCashier(w http.ResponseWriter, s *server, o order) {
	m, err := s.store.merchant(o.PID)
	shopName := "商家"
	if err == nil && m.Name != "" {
		shopName = m.Name
	}
	feeLine := "手续费由商家承担，不会让你多付钱"
	if o.FeeMode == feeModeUser {
		feeLine = "这笔手续费需要你额外支付"
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<div class="payhead"><div class="payicon">¥</div>
<h1>确认付款金额</h1><div class="sub">来自 %s · 订单号 %s</div></div>`,
		html.EscapeString(shopName), html.EscapeString(o.OutTradeNo))
	b.WriteString(`<div class="rows">`)
	fmt.Fprintf(&b, `<div class="row"><span class="label">商品</span><span>%s</span></div>`, html.EscapeString(o.Name))
	fmt.Fprintf(&b, `<div class="row"><span class="label">商品金额</span><span class="num">¥%s</span></div>`, formatYuan(o.Money))
	fmt.Fprintf(&b, `<div class="row"><span class="label">手续费（%s%%）</span><span class="num">¥%s</span></div>`,
		html.EscapeString(o.FeeRate), formatYuan(o.FeeAmount))
	b.WriteString(`</div>`)
	fmt.Fprintf(&b, `<div class="tip">%s</div>`, feeLine)
	fmt.Fprintf(&b, `<div class="total"><div class="label">你实际要付</div><div class="big">¥%s</div>
<div class="tip">核对无误后点下面的按钮，会跳转到爱发电完成付款</div></div>`, formatYuan(o.PayAmount))
	if o.RemarkNeed {
		fmt.Fprintf(&b, `<div class="note">付款时请把下面这一行<b>原样填到备注里</b>，不要改动，不然钱到不了账：
<span class="code" id="remarkText">%s</span>
<button class="btn compact ghost" type="button" onclick="navigator.clipboard.writeText(document.getElementById('remarkText').textContent).then(function(){this.textContent='已复制'}.bind(this))">复制备注</button></div>`, html.EscapeString(o.RemarkExpect))
	}
	fmt.Fprintf(&b, `<a class="btn block" href="/pay/go?order_no=%s">去付款 →</a>`, url.QueryEscape(o.TradeNo))
	fmt.Fprintf(&b, `<div class="status" id="st">付款完成后，这个页面会自动带你回到商家</div>`)
	fmt.Fprintf(&b, `<script>
var n="%s";
setInterval(function(){fetch("/pay/status?order_no="+encodeURIComponent(n)).then(function(r){return r.json()})
 .then(function(d){if(d.paid){document.getElementById("st").textContent="付款成功，正在返回商家…";location.href=d.return_url}})
 .catch(function(){})},3000);
</script>`, o.TradeNo)
	page(w, "确认付款", b.String())
}

func renderWaiting(w http.ResponseWriter, o order) {
	page(w, "等待付款", fmt.Sprintf(`<div class="payhead"><div class="payicon">◷</div>
<h1>还没收到付款</h1><div class="sub">订单号 %s</div></div>
<div class="note">如果你已经在爱发电付过钱，稍等几秒再刷新这个页面。</div>
<a class="btn block" href="">刷新一下</a>`, html.EscapeString(o.OutTradeNo)))
}
