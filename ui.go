package main

// 统一 UI：不依赖任何外部 CDN / UI 库，单二进制离线可用。
// 所有页面共用 pageCSS，深浅色由系统偏好自动切换。

import (
	"fmt"
	"html"
	"net/http"
	"strings"
)

const pageCSS = `
:root{
 --bg:#f3f5fb; --surface:#fff; --surface2:#f7f9fe; --border:#e5e9f3;
 --text:#171c2a; --muted:#78829a; --brand:#5a58e8; --brand2:#8977f2;
 --brand-soft:#edeeff; --onbrand:#fff;
 --ok:#12855a; --ok-soft:#e5f7ee; --ok-line:#bfe8d2;
 --danger:#cf4238; --danger-soft:#fdeceb; --danger-line:#f6c6c2;
 --warn:#9b6d09; --warn-soft:#fff5df; --warn-line:#f3dfa6;
 --shadow:0 12px 34px rgba(28,38,78,.08); --shadow-sm:0 2px 10px rgba(28,38,78,.05);
 --radius:18px;
}
@media (prefers-color-scheme:dark){
 :root{
  --bg:#0e1119; --surface:#181d29; --surface2:#1e2432; --border:#2b3446;
  --text:#eef1f9; --muted:#9ba6bd; --brand:#8d89ff; --brand2:#a693ff;
  --brand-soft:#272b4a; --onbrand:#fff;
  --ok:#55c996; --ok-soft:#163527; --ok-line:#265a41;
  --danger:#ff8279; --danger-soft:#3a1f22; --danger-line:#6b3436;
  --warn:#e9bd5b; --warn-soft:#3a2f18; --warn-line:#5c4a22;
  --shadow:0 12px 34px rgba(0,0,0,.35); --shadow-sm:0 2px 10px rgba(0,0,0,.2);
 }
}
*{box-sizing:border-box}
html{-webkit-text-size-adjust:100%}
body{margin:0;background:var(--bg);color:var(--text);
 font-family:-apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC","Hiragino Sans GB","Microsoft YaHei",sans-serif;
 font-size:14px;line-height:1.6;-webkit-font-smoothing:antialiased}
a{color:var(--brand);text-decoration:none}
a:hover{text-decoration:underline}
h1,h2,h3{margin:0;letter-spacing:-.01em}
h1{font-size:23px;font-weight:700;line-height:1.35}
h2{font-size:15px;font-weight:700;margin:28px 0 12px;padding-top:20px;border-top:1px solid var(--border)}
h2:first-of-type{border-top:0;padding-top:0;margin-top:22px}
.sub{color:var(--muted);font-size:13px;margin:6px 0 22px}
.hint{color:var(--muted);font-size:12.5px;line-height:1.8;margin:8px 0 14px}
code{background:var(--surface2);border:1px solid var(--border);border-radius:6px;padding:2px 6px;
 font-size:12.5px;word-break:break-all;font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace}
ul{margin:8px 0 0;padding-left:20px}
b,strong{font-weight:650}
.num{font-variant-numeric:tabular-nums}

/* 顶栏 */
.topbar{background:linear-gradient(115deg,var(--brand),var(--brand2));color:var(--onbrand);
 box-shadow:var(--shadow-sm)}
.topbar-inner{max-width:1000px;margin:0 auto;padding:13px 20px;display:flex;align-items:center;gap:12px}
.brand{display:flex;align-items:center;gap:10px;color:var(--onbrand);font-weight:700;font-size:15px;letter-spacing:.01em}
.brand:hover{text-decoration:none;opacity:.92}
.logo{width:28px;height:28px;border-radius:9px;background:rgba(255,255,255,.2);
 display:grid;place-items:center;font-size:15px;font-weight:800;flex:none}
.brand-sub{font-size:12px;opacity:.8;border-left:1px solid rgba(255,255,255,.35);padding-left:12px}
.top-right{margin-left:auto;font-size:12px;opacity:.85;display:flex;gap:10px;align-items:center}
.top-right a{color:var(--onbrand);opacity:.95}

/* 布局 */
.shell{max-width:1000px;margin:0 auto;padding:22px 20px 48px}
.nav{display:flex;gap:6px;overflow-x:auto;scrollbar-width:none;padding:4px 2px 14px;
 -webkit-overflow-scrolling:touch}
.nav::-webkit-scrollbar{display:none}
.nav a{flex:none;padding:7px 14px;border-radius:999px;font-size:13px;color:var(--muted);
 background:var(--surface);border:1px solid var(--border);white-space:nowrap;transition:.16s}
.nav a:hover{text-decoration:none;color:var(--brand);border-color:var(--brand);transform:translateY(-1px)}
.nav a.active{color:var(--onbrand);background:var(--brand);border-color:var(--brand);font-weight:600;box-shadow:var(--shadow-sm)}
.panel{background:var(--surface);border:1px solid var(--border);border-radius:var(--radius);
 padding:28px;box-shadow:var(--shadow);animation:rise .28s ease both}
@keyframes rise{from{opacity:0;transform:translateY(8px)}to{opacity:1;transform:none}}
.footer{text-align:center;color:var(--muted);font-size:11.5px;margin-top:20px;opacity:.8}
.announce{margin-top:16px;padding:14px 16px;border:1px solid var(--border);border-left:3px solid var(--brand);border-radius:10px;background:var(--surface);color:var(--text);font-size:13px;line-height:1.7}
.announce b{display:block;margin-bottom:4px;font-size:12px;letter-spacing:.04em;color:var(--muted)}
.wrap{max-width:520px;margin:0 auto;padding:22px 16px 48px}
.wrap .panel{padding:26px}
@media(max-width:600px){.shell{padding:16px 12px 40px}.panel{padding:20px;border-radius:16px}h1{font-size:21px}}

/* 表单与按钮 */
.btn{display:inline-flex;align-items:center;justify-content:center;gap:7px;border:0;border-radius:12px;
 background:linear-gradient(120deg,var(--brand),var(--brand2));color:var(--onbrand);
 padding:13px 20px;font-size:15px;font-weight:650;text-align:center;cursor:pointer;
 box-shadow:0 6px 16px rgba(90,88,232,.25);transition:.16s;text-decoration:none}
.btn:hover{text-decoration:none;transform:translateY(-1px);box-shadow:0 9px 22px rgba(90,88,232,.32)}
.btn:active{transform:none}
.btn:disabled{opacity:.55;cursor:not-allowed;transform:none}
.btn.block{display:flex;width:100%}
.btn.ghost,.ghost{background:var(--brand-soft);color:var(--brand);box-shadow:none;font-weight:600}
.btn.ghost:hover,.ghost:hover{background:var(--brand-soft);filter:brightness(.96);box-shadow:none}
.btn.compact{padding:8px 18px;font-size:13.5px;border-radius:10px;width:auto}
input,select,textarea{width:100%;padding:10px 12px;border:1px solid var(--border);border-radius:10px;
 background:var(--surface);color:var(--text);font-size:14px;font-family:inherit;outline:none;transition:.16s}
input:focus,select:focus,textarea:focus{border-color:var(--brand);box-shadow:0 0 0 3px var(--brand-soft)}
input::placeholder{color:var(--muted);opacity:.75}
select{cursor:pointer}
button:not(.btn){font-family:inherit}
.field{margin-bottom:14px;font-size:13px}
.field label{display:block;color:var(--muted);font-size:12.5px;margin-bottom:6px;font-weight:600}
.formcard{background:var(--surface2);border:1px solid var(--border);border-radius:14px;
 padding:16px;margin:16px 0;font-size:13px;line-height:2.2}
.formcard input,.formcard select{width:auto;display:inline-block;min-width:130px;margin:0 6px 6px 0}
.formcard input[type=checkbox]{width:auto;min-width:0;margin:0}
.formcard button[type=submit]{margin-top:8px}
form button[type=submit]{cursor:pointer}

/* 提示块 */
.note,.okbox,.badbox,.warnbox{border-radius:12px;padding:14px 16px;margin:0 0 18px;font-size:13px;line-height:1.8}
.note{background:var(--warn-soft);border:1px solid var(--warn-line);color:var(--warn)}
.okbox{background:var(--ok-soft);border:1px solid var(--ok-line);color:var(--ok)}
.badbox{background:var(--danger-soft);border:1px solid var(--danger-line);color:var(--danger)}
.warnbox{background:var(--warn-soft);border:1px solid var(--warn-line);color:var(--warn);font-size:12.5px}
.okbox b,.badbox b{font-size:15px}
.okbox ul,.badbox ul{margin-top:6px}

/* 表格 */
.table-wrap{overflow-x:auto;margin:14px 0;border:1px solid var(--border);border-radius:14px;background:var(--surface)}
table{width:100%;border-collapse:collapse;font-size:13px;min-width:520px}
thead th{text-align:left;padding:11px 13px;background:var(--surface2);color:var(--muted);
 font-weight:650;font-size:12px;white-space:nowrap;border-bottom:1px solid var(--border)}
tbody td{padding:11px 13px;border-bottom:1px solid var(--border);vertical-align:top;white-space:nowrap}
tbody tr:last-child td{border-bottom:0}
tbody tr:hover{background:var(--surface2)}
.tag{display:inline-block;padding:2px 9px;border-radius:999px;font-size:11.5px;font-weight:600;line-height:1.7}
.tag-ok{background:var(--ok-soft);color:var(--ok)}
.tag-warn{background:var(--warn-soft);color:var(--warn)}
.tag-bad{background:var(--danger-soft);color:var(--danger)}
.tag-info{background:var(--brand-soft);color:var(--brand)}
.tag-mute{background:var(--surface2);color:var(--muted);border:1px solid var(--border)}

/* 统计卡 */
.stats{display:grid;grid-template-columns:repeat(auto-fit,minmax(150px,1fr));gap:12px;margin:16px 0 22px}
.stat{background:var(--surface2);border:1px solid var(--border);border-radius:14px;padding:15px 16px}
.stat .k{color:var(--muted);font-size:12px;margin-bottom:6px}
.stat .v{font-size:22px;font-weight:700;font-variant-numeric:tabular-nums;letter-spacing:-.02em}
.stat .v small{font-size:13px;font-weight:500;color:var(--muted)}
.stat.todo{display:block;color:var(--text)}
.stat.todo:hover{text-decoration:none;border-color:var(--brand);transform:translateY(-1px)}
.stat.todo .sub{color:var(--muted);font-size:12px;margin-top:6px}
.stat.warn{border-color:var(--danger-line);background:var(--danger-soft)}
.advbox{margin:18px 0 4px;padding:12px 14px;border:1px solid var(--border);border-radius:14px;background:var(--surface)}
.advbox summary{cursor:pointer;font-weight:600;color:var(--brand)}
.advbox[open] summary{margin-bottom:6px}
.advbox h2{margin-top:18px}
@media(max-width:600px){.stats{grid-template-columns:repeat(2,1fr)}.stat .v{font-size:19px}}

/* 收银台 */
.payhead{text-align:center;margin-bottom:22px}
.payicon{width:52px;height:52px;border-radius:16px;background:var(--brand-soft);color:var(--brand);
 display:grid;place-items:center;font-size:24px;margin:0 auto 12px}
.rows{border:1px solid var(--border);border-radius:14px;overflow:hidden;margin:16px 0}
.row{display:flex;justify-content:space-between;align-items:center;padding:12px 15px;font-size:14px}
.row+.row{border-top:1px solid var(--border)}
.label{color:var(--muted)}
.total{text-align:center;background:var(--surface2);border:1px solid var(--border);
 border-radius:16px;padding:20px;margin:18px 0}
.total .big{font-size:38px;font-weight:750;letter-spacing:-.03em;font-variant-numeric:tabular-nums;
 background:linear-gradient(120deg,var(--brand),var(--brand2));-webkit-background-clip:text;
 background-clip:text;color:transparent;line-height:1.2;margin:4px 0}
.tip{color:var(--muted);font-size:12.5px;text-align:center;margin:4px 0 20px}
.code{display:block;background:var(--surface);border:1px dashed var(--brand);border-radius:9px;
 padding:10px;margin-top:9px;word-break:break-all;font-size:13.5px;font-weight:650;user-select:all}
.status{margin-top:16px;text-align:center;color:var(--muted);font-size:12.5px;min-height:18px}

/* 首页入口卡 */
.entry-grid{display:grid;grid-template-columns:repeat(2,1fr);gap:12px;margin:20px 0}
.entry{display:flex;flex-direction:column;gap:5px;padding:18px;border:1px solid var(--border);
 border-radius:15px;background:var(--surface2);color:var(--text);transition:.18s}
.entry:hover{text-decoration:none;transform:translateY(-2px);border-color:var(--brand);box-shadow:var(--shadow-sm)}
.entry-ico{width:34px;height:34px;border-radius:10px;background:var(--brand-soft);color:var(--brand);
 display:grid;place-items:center;font-size:17px;margin-bottom:4px}
.entry b{font-size:15px}.entry span{color:var(--muted);font-size:12.5px;line-height:1.7}
.entry em{font-style:normal;color:var(--brand);font-size:12.5px;font-weight:600;margin-top:4px}
@media(max-width:520px){.entry-grid{grid-template-columns:1fr}}
.notebox{text-align:left;line-height:2}

/* 安装向导步骤 */
.steps{display:flex;gap:8px;margin:18px 0 24px}
.step{flex:1;text-align:center;padding:10px 6px;border-radius:11px;background:var(--surface2);
 border:1px solid var(--border);font-size:12px;color:var(--muted)}
.step b{display:block;font-size:14px;color:var(--brand);margin-bottom:2px}
.section{font-size:13px;font-weight:700;color:var(--brand);margin:24px 0 10px;
 padding-top:18px;border-top:1px solid var(--border)}
.section:first-of-type{border-top:0;padding-top:0}
`

// announcementProvider 由 main 在 store 打开后注入，避免 UI 层依赖数据库。
// 没注入时（比如单元测试直接调 renderPage）返回空，不影响渲染。
var announcementProvider func() string

func announcementHTML() string {
	if announcementProvider == nil {
		return ""
	}
	return announcementProvider()
}

// renderAnnouncement 把管理员填的纯文本公告渲染成页面底部的一块提示。
func renderAnnouncement(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	return `<div class="announce"><b>公告</b><div>` +
		strings.ReplaceAll(html.EscapeString(text), "\n", "<br>") + `</div></div>`
}

// renderPage 输出统一骨架；navHTML 为空时是单页（登录、收银台、安装向导）。
func renderPage(w http.ResponseWriter, title, navHTML, extraCSS, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1,viewport-fit=cover">
<meta name="theme-color" content="#5a58e8"><title>%s</title>
<style>%s</style></head><body>
<header class="topbar"><div class="topbar-inner">
<a class="brand" href="/"><span class="logo">◈</span> epay-afdian</a>
<span class="brand-sub">易支付 · 爱发电收款</span>
<div class="top-right"><a href="/">首页</a></div></div></header>
<div class="shell">%s<main class="panel">%s</main>%s
<div class="footer">epay-afdian · 易支付协议兼容 · 爱发电收款透传</div></div>
<script>(function(){var p=location.pathname;document.querySelectorAll('.nav a').forEach(function(a){
var h=a.getAttribute('href');if(h===p||(h!=='/'&&h!=='/admin/'&&h!=='/merchant/'&&p.indexOf(h)===0)||(p==='/admin/'&&h==='/admin/')||(p==='/merchant/'&&h==='/merchant/'))a.classList.add('active');});})();</script>
</body></html>`, html.EscapeString(title), pageCSS+extraCSS, navHTML, body, announcementHTML())
}

func page(w http.ResponseWriter, title, body string) {
	renderPage(w, title, "", "", body)
}

func dashboardPage(w http.ResponseWriter, title, navHTML, body string) {
	renderPage(w, title, navHTML, "", body)
}

// statusTag 把纯文本状态词渲染成彩色徽章；含 HTML 的单元格（按钮等）原样返回。
func statusTag(cell string) string {
	if strings.ContainsAny(cell, "<>") || strings.TrimSpace(cell) == "" {
		return cell
	}
	s := strings.TrimSpace(cell)
	cls := ""
	switch s {
	case "已支付", "已打款", "启用", "success", "done", "paid", "✅ 连接正常，user_id 和 Token 都没问题":
		cls = "tag-ok"
	case "待付款", "未支付", "待处理", "pending", "订单入账":
		cls = "tag-warn"
	case "已驳回", "停用", "rejected":
		cls = "tag-bad"
	case "手续费扣减", "提现":
		cls = "tag-info"
	}
	if cls == "" {
		return cell
	}
	return `<span class="tag ` + cls + `">` + html.EscapeString(s) + `</span>`
}

func navHTML(items [][2]string) string {
	var b strings.Builder
	b.WriteString(`<nav class="nav">`)
	for _, it := range items {
		fmt.Fprintf(&b, `<a href="%s">%s</a>`, html.EscapeString(it[0]), html.EscapeString(it[1]))
	}
	b.WriteString(`</nav>`)
	return b.String()
}
