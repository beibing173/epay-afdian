package main

// 页面与静态资源一同编译，无外部字体、脚本或图标依赖。
import (
	"embed"
	"fmt"
	"html"
	"net/http"
	"strings"
)

//go:embed web
var frontend embed.FS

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

// 使用明确的 MIME 类型，避免不同操作系统的文件关联影响脚本与图标加载。
func serveAsset(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/")
	types := map[string]string{"web/mark.svg": "image/svg+xml", "web/shore.svg": "image/svg+xml", "web/site.css": "text/css; charset=utf-8", "web/site.js": "text/javascript; charset=utf-8"}
	if types[name] == "" {
		http.NotFound(w, r)
		return
	}
	data, err := frontend.ReadFile(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", types[name])
	w.Header().Set("Cache-Control", "public, max-age=300")
	_, _ = w.Write(data)
}

const brand = `<a class="brand" href="/" aria-label="epay-afdian 首页"><img src="/web/mark.svg" alt="" width="31" height="31">epay<span>afdian</span></a>`

var icons = map[string]string{
	"home":        "M3 10 12 3l9 7v11h-7v-7h-4v7H3Z",
	"overview":    "M3 4h7v7H3z M14 4h7v4h-7z M3 15h7v5H3z M14 12h7v8h-7z",
	"orders":      "M5 3h14v18l-3-2-4 2-4-2-3 2z M9 8h6 M9 12h4",
	"ledger":      "M4 5a2 2 0 0 1 2-2h13v14H6a2 2 0 0 0 0 4h13 M4 5v14 M8 3v14 M12 8h3",
	"merchants":   "M3 10 5 4h14l2 6a3 3 0 0 1-6 0 3 3 0 0 1-6 0 3 3 0 0 1-6 0 M5 13v7h14v-7 M9 20v-4h5v4",
	"logs":        "M5 3h14v18H5z M9 8h6 M9 12h6 M9 16h3",
	"settings":    "M3 7h3m6 0h9M3 17h9m6 0h3 M6 7a3 3 0 1 0 6 0 3 3 0 1 0-6 0 M12 17a3 3 0 1 0 6 0 3 3 0 1 0-6 0",
	"afdian-ping": "M8 14a5 5 0 0 0 7 0l4-4a5 5 0 0 0-7-7l-2 2 M16 10a5 5 0 0 0-7 0l-4 4a5 5 0 0 0 7 7l2-2",
	"callbacks":   "M2 12h5l3-8 4 16 3-8h5",
	"suspects":    "M18 10a7 7 0 1 1-14 0 7 7 0 0 1 14 0ZM16 15l6 6M11 7v3m0 3v.1",
	"runtime":     "M4 5a8 3 0 0 0 16 0 8 3 0 0 0-16 0v14a8 3 0 0 0 16 0V5 M4 12a8 3 0 0 0 16 0",
	"api":         "m8 7-5 5 5 5m8-10 5 5-5 5m-2-14-4 18",
	"logout":      "M10 4H4v16h6M9 12h12l-4-4m4 4-4 4",
	"arrow":       "M4 12h16m-6-6 6 6-6 6",
	"more":        "M4 7h16M4 12h16M4 17h16",
	"close":       "M5 5l14 14M19 5 5 19",
	"copy":        "M9 9h11v12H9zM5 15H4V3h11v2",
	"admin":       "M12 3 4 6v5q0 7 8 10 8-3 8-10V6z M9 12l2 2 4-5",
}

func icon(name string) string {
	return `<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="` + icons[name] + `"/></svg>`
}

func navHTML(items [][2]string) string {
	var b strings.Builder
	for _, item := range items {
		path, label := item[0], item[1]
		key := path[strings.LastIndex(path, "/")+1:]
		switch key {
		case "":
			if path == "/" {
				key = "home"
			} else {
				key = "overview"
			}
		case "login":
			key = "merchants"
		}
		switch key {
		case "overview":
			b.WriteString(`<div class="nav-label">业务</div>`)
		case "settings":
			b.WriteString(`<div class="nav-label">配置</div>`)
		case "logout":
			continue
		case "home", "login":
			b.WriteString(`<hr>`)
		}
		fmt.Fprintf(&b, `<a href="%s">%s%s</a>`, esc(path), icon(key), esc(label))
	}
	return b.String()
}

func renderPage(w http.ResponseWriter, title, nav, kind, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	role, root := "平台管理", "/admin/"
	if kind == "merchant" {
		role, root = "商户中心", "/merchant/"
	}
	var toolbar, menu, footer string
	if nav != "" {
		toolbar = `<span class="role">` + role + `</span><a class="logout" href="` + root + `logout">` + icon("logout") + `退出</a>`
		menu = `<aside id="menu"><div class="menu-head">` + role + `<button type="button" data-menu aria-label="关闭导航">` + icon("close") + `</button></div><nav class="nav" aria-label="主导航">` + nav + `</nav></aside>`
		footer = `<div id="shade" hidden></div><nav class="dock" aria-label="快捷导航"><a href="` + root + `">` + icon("overview") + `概览</a><a href="` + root + `orders">` + icon("orders") + `订单</a><a href="` + root + `ledger">` + icon("ledger") + `账单</a><button type="button" data-menu aria-expanded="false" aria-controls="menu">` + icon("more") + `更多</button></nav>`
		kind += " dashboard"
	} else if kind == "portal" {
		toolbar = `<span class="identity">易支付接入服务</span>`
		body = `<div class="illustration" aria-hidden="true"></div><div class="access">` + body + `</div>`
	} else {
		toolbar = `<a class="logout" href="/">` + icon("home") + `首页</a>`
	}
	fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1,viewport-fit=cover">
<meta name="theme-color" content="#ffffff"><title>%s · epay-afdian</title>
<link rel="icon" href="/web/mark.svg" type="image/svg+xml">
<link rel="stylesheet" href="/web/site.css"><script defer src="/web/site.js"></script>
</head><body class="%s"><header class="topbar"><div class="top-inner">%s%s</div></header>
<div class="shell">%s<div class="content"><main>%s</main>%s</div></div>%s
<div id="feedback" role="status" aria-live="polite"></div></body></html>`, esc(title), kind, brand, toolbar, menu, body, announcementHTML(), footer)
}

func page(w http.ResponseWriter, title, body string)       { renderPage(w, title, "", "checkout", body) }
func portalPage(w http.ResponseWriter, title, body string) { renderPage(w, title, "", "portal", body) }
func statusTag(cell string) string {
	cls := ""
	switch cell {
	case "已支付 · 已送达", "已支付 · 待通知", "已支付 · 已停止", "已支付", "已打款", "启用", "success", "done", "paid", "已结算", "正常", "已送达", "claimed":
		cls = "ok"
	case "待付款", "未支付", "待处理", "pending", "待通知", "待结算":
		cls = "warn"
	case "ignored", "停用", "已驳回", "rejected", "stopped", "已停止":
		cls = "bad"
	default:
		return cell
	}
	labels := map[string]string{"ignored": "已忽略", "pending": "待处理", "claimed": "已认领", "done": "已完成", "stopped": "已停止", "success": "成功"}
	if label := labels[cell]; label != "" {
		cell = label
	}
	return `<span class="tag ` + cls + `">` + esc(cell) + `</span>`
}

func copyValue(value string) string {
	return `<span class="copy-value"><code>` + esc(value) + `</code><button class="copy" type="button" aria-label="复制" title="复制" data-copy>` + icon("copy") + `</button></span>`
}

func secretValue(value string) string {
	return `<details class="secret"><summary>查看密钥</summary>` + copyValue(value) + `</details>`
}
func merchantName(m merchant) string {
	if m.Name != "" {
		return m.Name
	}
	return "商户概览"
}
func notifyLabel(state string) string {
	switch state {
	case "pending":
		return "待通知"
	case "done":
		return "已送达"
	case "stopped":
		return "已停止"
	}
	return state
}
