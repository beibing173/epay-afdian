package main

import (
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
)

func renderError(w http.ResponseWriter, msg string) {
	page(w, "出错了", `<div class="payhead">
<h1>暂时无法付款</h1><div class="sub">请回到商家页面重新下单</div></div>
<div class="badbox">`+html.EscapeString(msg)+`</div>
<a class="btn block ghost" href="javascript:history.back()">返回上一页</a>`)
}

func renderCashier(w http.ResponseWriter, s *server, o order) {
	if o.Paid {
		page(w, "付款成功", fmt.Sprintf(`<div class="payhead"><h1>订单已支付</h1><p class="sub">付款已确认，可返回商家查看订单。</p></div><a class="btn block" href="/pay/return?order_no=%s">返回商家</a>`, url.QueryEscape(o.TradeNo)))
		return
	}
	m, err := s.store.merchant(o.PID)
	shopName := "商家"
	if err == nil && m.Name != "" {
		shopName = m.Name
	}
	feeLine := "手续费由商家承担，已包含在商品金额中。"
	if o.FeeMode == feeModeUser {
		feeLine = "手续费由您承担，已计入应付总额。"
	}
	if o.FeeAmount == 0 {
		feeLine = "本单免手续费。"
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<div class="payhead"><h1>确认付款</h1><p class="sub">%s</p></div>
 <div class="total"><div class="big"><small>¥</small>%s</div><span class="tip">应付总额</span></div>
 <div class="rows">
 <div class="row"><span class="label">商品</span><strong>%s</strong></div>
 <div class="row"><span class="label">订单号</span>%s</div>
 <div class="row"><span class="label">商品金额</span><span>¥%s</span></div>
 <div class="row"><span class="label">手续费（%s%%）</span><span>¥%s</span></div></div>
 <div class="tip">%s</div>`, esc(shopName), formatYuan(o.PayAmount), esc(o.Name), copyValue(o.OutTradeNo), formatYuan(o.Money), esc(o.FeeRate), formatYuan(o.FeeAmount), feeLine)
	if o.RemarkNeed {
		fmt.Fprintf(&b, `<div class="note"><b>付款备注 · 必填</b><br>请复制以下内容，粘贴到爱发电订单备注中。
    <div class="copy-value"><code id="remarkText">%s</code><button type="button" class="btn ghost compact" data-copy>复制备注</button></div></div>`, esc(o.RemarkExpect))
	}
	fmt.Fprintf(&b, `<div class="pay-actions"><a class="btn block" target="_blank" rel="noopener noreferrer" href="/pay/go?order_no=%s">前往爱发电付款 %s</a>
 <div class="status" role="status" id="st">付款后请回到此页，确认到账后将自动返回商家。</div></div>`, url.QueryEscape(o.TradeNo), icon("arrow"))
	fmt.Fprintf(&b, `<script>
var n="%s";
var busy=false;function refresh(){if(busy||document.hidden)return;busy=true;fetch("/pay/status?order_no="+encodeURIComponent(n)).then(function(r){return r.json()})
 .then(function(d){if(d.paid){document.getElementById("st").textContent="付款成功，正在返回商家…";location.href=d.return_url}})
 .catch(function(){}).finally(function(){busy=false})}
setInterval(refresh,3000);window.addEventListener("pageshow",refresh);document.addEventListener("visibilitychange",refresh);
</script>`, o.TradeNo)
	page(w, "确认付款", b.String())
}

func renderWaiting(w http.ResponseWriter, o order) {
	page(w, "等待付款", fmt.Sprintf(`<div class="payhead">
<h1>等待支付确认</h1><div class="sub">订单号 %s</div></div>
<div class="note">如已付款，请稍后刷新确认，请勿重复支付。</div>
<a class="btn block" href="">刷新支付状态</a>`, html.EscapeString(o.OutTradeNo)))
}
