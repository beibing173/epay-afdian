package main

import (
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
)

const pageCSS = `
*{box-sizing:border-box}body{margin:0;background:#f5f6f8;color:#1f2329;
 font-family:-apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC","Microsoft YaHei",sans-serif}
.wrap{max-width:480px;margin:40px auto;padding:0 16px}
.card{background:#fff;border-radius:14px;padding:26px;box-shadow:0 4px 20px rgba(0,0,0,.06)}
h1{font-size:20px;margin:0 0 6px}.sub{color:#8a9099;font-size:13px;margin-bottom:22px}
.row{display:flex;justify-content:space-between;align-items:center;padding:11px 0;font-size:15px}
.row+.row{border-top:1px solid #f0f1f3}.label{color:#646a73}
.big{font-size:30px;font-weight:700;color:#e8543f;margin:18px 0 4px;text-align:center}
.tip{color:#8a9099;font-size:12px;text-align:center;margin-bottom:22px}
.btn{display:block;width:100%;padding:14px;border:0;border-radius:10px;background:#2b6cf6;
 color:#fff;font-size:16px;font-weight:600;text-align:center;text-decoration:none;cursor:pointer}
.btn:hover{background:#1f5bd8}.note{background:#fff8e6;border:1px solid #ffe4a3;border-radius:10px;
 padding:14px;margin:0 0 20px;font-size:13px;line-height:1.7}
.code{display:block;background:#fff;border:1px dashed #e0b95c;border-radius:6px;padding:9px;
 margin-top:8px;word-break:break-all;font-size:13px;font-weight:600;user-select:all}
.status{margin-top:16px;text-align:center;color:#8a9099;font-size:13px;min-height:18px}
`

func page(w http.ResponseWriter, title, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><title>%s</title>
<style>%s</style></head><body><div class="wrap"><div class="card">%s</div></div></body></html>`,
		html.EscapeString(title), pageCSS, body)
}

func renderError(w http.ResponseWriter, msg string) {
	page(w, "出错了", `<h1>没法继续付款</h1><div class="sub">请回到商家页面重新下单</div>
<div class="note">`+html.EscapeString(msg)+`</div>`)
}

func renderCashier(w http.ResponseWriter, s *server, o order) {
	m, err := s.store.merchant(o.PID)
	shopName := "商家"
	if err == nil && m.Name != "" {
		shopName = m.Name
	}
	feeLine := "由商家承担，不会让你多付钱"
	if o.FeeMode == feeModeUser {
		feeLine = "这笔需要你额外支付"
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<h1>确认一下要付多少钱</h1><div class="sub">来自 %s · 订单号 %s</div>`,
		html.EscapeString(shopName), html.EscapeString(o.OutTradeNo))
	fmt.Fprintf(&b, `<div class="row"><span class="label">商品</span><span>%s</span></div>`, html.EscapeString(o.Name))
	fmt.Fprintf(&b, `<div class="row"><span class="label">商品金额</span><span>¥%s</span></div>`, formatYuan(o.Money))
	fmt.Fprintf(&b, `<div class="row"><span class="label">手续费（%s%%）</span><span>¥%s</span></div>`,
		html.EscapeString(o.FeeRate), formatYuan(o.FeeAmount))
	fmt.Fprintf(&b, `<div class="tip">%s</div>`, feeLine)
	fmt.Fprintf(&b, `<div class="big">¥%s</div><div class="tip">这是你实际要付的钱</div>`, formatYuan(o.PayAmount))
	if o.RemarkNeed {
		fmt.Fprintf(&b, `<div class="note">付款时请把下面这一行<b>原样填到备注里</b>，不要改动，不然钱到不了账：
<span class="code">%s</span></div>`, html.EscapeString(o.RemarkExpect))
	}
	fmt.Fprintf(&b, `<a class="btn" href="/pay/go?order_no=%s">去付款</a>`, url.QueryEscape(o.TradeNo))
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
	page(w, "等待付款", fmt.Sprintf(`<h1>还没收到付款</h1>
<div class="sub">订单号 %s</div><div class="note">如果你已经在爱发电付过钱，稍等几秒再刷新这个页面。</div>
<a class="btn" href="">刷新一下</a>`, html.EscapeString(o.OutTradeNo)))
}
