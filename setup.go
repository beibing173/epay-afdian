package main

// 首次启动的安装引导：一页填完 -> 测连接（给出具体诊断）-> 落库即时生效，无需重启、无需 .env。

import (
	"context"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const setupCSS = `
.wrap{max-width:660px;margin:28px auto}
.card{padding:30px}
h2{font-size:15px;margin:26px 0 4px;padding-top:20px;border-top:1px solid #f0f1f3}
h2:first-of-type{border-top:0;padding-top:0}
.hint{color:#8a9099;font-size:12px;line-height:1.8;margin:6px 0 12px}
.field{margin-bottom:12px;font-size:13px}
.field label{display:block;color:#646a73;margin-bottom:5px}
.field input{width:100%;padding:10px 12px;border:1px solid #dcdfe6;border-radius:8px;font-size:14px;box-sizing:border-box}
.field input:focus{outline:none;border-color:#2b6cf6}
.ghost{background:#f2f5ff;color:#2b6cf6;font-weight:600}
.ghost:hover{background:#e5ecff}
.okbox{background:#eaf7ee;border:1px solid #b7e2c3;color:#1d6b39;border-radius:10px;padding:14px;margin:16px 0;font-size:13px;line-height:1.8}
.badbox{background:#fdeeee;border:1px solid #f5c2c2;color:#a12626;border-radius:10px;padding:14px;margin:16px 0;font-size:13px;line-height:1.8}
.warnbox{background:#fff8e6;border:1px solid #ffe4a3;color:#8a6514;border-radius:10px;padding:12px;margin:12px 0;font-size:12px;line-height:1.8}
.okbox b,.badbox b{font-size:15px}
ul{margin:8px 0 0;padding-left:20px}
code{background:#f2f3f5;border-radius:4px;padding:2px 5px;font-size:12px;word-break:break-all}
`

func setupPage(w http.ResponseWriter, title, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><title>%s</title>
<style>%s%s</style></head><body><div class="wrap"><div class="card">%s</div></div></body></html>`,
		html.EscapeString(title), pageCSS, setupCSS, body)
}

func (s *server) registerSetup(mux *http.ServeMux) {
	mux.HandleFunc("/setup", func(w http.ResponseWriter, r *http.Request) {
		if s.installed.Load() {
			setupPage(w, "已经装好了", `<h1>已经装好了 ✅</h1><div class="sub">这台服务已经完成初始化，不需要再装一次。</div>
<div class="okbox">去 <a href="/admin/">管理后台</a> 建商户吧。想改配置就进后台，或者在启动时用环境变量覆盖。</div>`)
			return
		}
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		setupPage(w, "安装引导", setupForm(guessSiteURL(r), os.Getenv("SETUP_ALLOW_SKIP") == "1", ""))
	})
	mux.HandleFunc("/setup/test", s.handleSetupTest)
	mux.HandleFunc("/setup/finish", s.handleSetupFinish)
}

func guessSiteURL(r *http.Request) string {
	host := r.Header.Get("X-Forwarded-Host")
	if host == "" {
		host = r.Host
	}
	scheme := r.Header.Get("X-Forwarded-Proto")
	if scheme != "https" {
		scheme = "http"
	}
	if host == "" {
		host = "127.0.0.1:1457"
	}
	return scheme + "://" + host
}

func setupForm(siteURL string, allowSkip bool, errHTML string) string {
	skip := ""
	if allowSkip {
		skip = `<button type="button" class="btn ghost" style="margin-top:10px" onclick="finish(true)">连接测试没过也要先装好（SETUP_ALLOW_SKIP）</button>`
	}
	return fmt.Sprintf(`<h1>三分钟装好</h1>
<div class="sub">第一次启动才出现这一页。从上往下把带 * 的框填完，点「测试连接」，没问题再点「完成安装」，配置会立刻生效，不用重启容器。</div>
%s
<form id="f" autocomplete="off">
<h2>① 站点与后台</h2>
<div class="field"><label>* 站点地址（对外访问本服务的完整地址，不带末尾斜杠）</label>
<input name="site_url" value="%s" placeholder="https://pay.example.com" required></div>
<div class="hint">已经按你当前打开页面的地址自动填好了；用反代 + SSL 就保持 <code>https://你的域名</code>，本机测试才是 <code>http://127.0.0.1:1457</code>。这个框在页面最顶上，留空时点按钮会自动补上。爱发电回调、收银台和给商户的跳转都基于它生成。</div>
<div class="field"><label>* 后台登录密码（至少 6 位）</label><input name="admin_pass" type="password" placeholder="自己记牢，忘了只能删数据卷重装" required></div>
<div class="field"><label>* 全局默认手续费 %%（商户可单独覆盖）</label><input name="global_fee_rate" value="6" required></div>

<h2>② 爱发电收款账号</h2>
<div class="hint">在 <a href="https://ifdian.net/dashboard/dev" target="_blank">爱发电开发者后台</a> 拿这两个值，两个必须来自同一个账号；还要在后台开启「自选金额发电」。</div>
<div class="field"><label>* user_id</label><input name="afdian_user_id" placeholder="开发者后台的 user_id" required></div>
<div class="field"><label>* API Token</label><input name="afdian_token" type="password" placeholder="复制时别带空格或换行" required></div>

<div id="result"></div>
<button type="button" class="btn ghost" onclick="testConn()">① 测试连接</button>
<button type="button" class="btn" style="margin-top:12px" onclick="finish(false)">② 完成安装</button>
%s
</form>
<script>
// 用 URLSearchParams 发 x-www-form-urlencoded，避免 multipart 被反代/服务端解析差异吞掉。
function form(){return new URLSearchParams(new FormData(document.getElementById('f')))}
function show(html){document.getElementById('result').innerHTML=html}
function esc(s){var d=document.createElement('div');d.textContent=s==null?'':s;return d.innerHTML}
function focusField(name){
  var el=document.querySelector('[name="'+name+'"]'); if(!el)return;
  el.style.borderColor='#e8543f'; el.style.boxShadow='0 0 0 3px rgba(232,84,63,.15)';
  el.scrollIntoView({behavior:'smooth',block:'center'});
  setTimeout(function(){try{el.focus()}catch(e){}},300);
}
// 站点地址在页面最顶上，容易被滑过去；留空就按当前页面地址自动补，并明确告诉用户补成了什么。
function precheck(){
  var site=document.querySelector('[name="site_url"]'), auto='';
  if(site&&!site.value.trim()){site.value=location.origin;auto=location.origin}
  var need={site_url:'站点地址',admin_pass:'后台登录密码',global_fee_rate:'全局默认手续费率',afdian_user_id:'user_id',afdian_token:'API Token'};
  for(var k in need){
    var el=document.querySelector('[name="'+k+'"]');
    if(!el||!el.value.trim()){
      show('<div class="badbox"><b>❌ 表单还差东西</b><br>'+need[k]+' 不能为空，已经帮你跳到这个输入框（红框那个）。</div>');
      focusField(k);return null;
    }
  }
  return auto;
}
function render(d){
  var cls=d.ok?'okbox':'badbox',h='<div class="'+cls+'"><b>'+esc(d.title)+'</b><br>'+esc(d.detail);
  if(d.hints&&d.hints.length){h+='<ul>';d.hints.forEach(function(x){h+='<li>'+esc(x)+'</li>'});h+='</ul>'}
  if(d.raw){h+='<br>服务端返回：<code>'+esc(d.raw)+'</code>'}
  h+='</div>';
  if(d.warnings&&d.warnings.length){d.warnings.forEach(function(x){h+='<div class="warnbox">'+esc(x)+'</div>'})}
  if(d.field){setTimeout(function(){focusField(d.field)},60)}
  return h;
}
async function testConn(){
  var auto=precheck(); if(auto===null)return;
  show('<div class="hint">正在连爱发电，稍等…'+(auto?'<br>已自动把站点地址补成 <code>'+esc(auto)+'</code>':'')+'</div>');
  try{var r=await fetch('/setup/test',{method:'POST',body:form()});show(render(await r.json()))}
  catch(e){show('<div class="badbox"><b>页面请求失败</b><br>'+esc(e)+'<br>反代请确认 POST 请求体被原样转发到容器 1457 端口。</div>')}
}
async function finish(skip){
  if(precheck()===null)return;
  var fd=form(); if(skip)fd.append('skip','1');
  show('<div class="hint">正在写入配置…</div>');
  try{
    var r=await fetch('/setup/finish',{method:'POST',body:fd}),d=await r.json();
    if(!d.ok){show(render(d));return}
    show('<div class="okbox"><b>装好了 ✅</b><br>后台：<a href="'+esc(d.admin)+'">'+esc(d.admin)+'</a><br>'+
      '爱发电通知地址：<code>'+esc(d.webhook)+'</code><br>把上面这个地址填进开发者后台的「通知地址」，然后进后台建商户。</div>');
    document.querySelectorAll('button').forEach(function(b){b.disabled=true});
  }catch(e){show('<div class="badbox"><b>请求失败</b><br>'+esc(e)+'</div>')}
}
</script>`, errHTML, html.EscapeString(siteURL), skip)
}

// ---------- 连接诊断 ----------

type diag struct {
	OK       bool     `json:"ok"`
	Title    string   `json:"title"`
	Detail   string   `json:"detail"`
	Hints    []string `json:"hints,omitempty"`
	Raw      string   `json:"raw,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
	Admin    string   `json:"admin,omitempty"`
	Webhook  string   `json:"webhook,omitempty"`
	Field    string   `json:"field,omitempty"` // 出错时该聚焦的输入框 name
}

func netHints() []string {
	return []string{
		"先确认容器/服务器能出网：docker exec epay-afdian wget -qO- --timeout=8 https://ifdian.net/api/open/ping",
		"国内服务器如访问不了，检查防火墙、DNS（/etc/resolv.conf）和是否需要代理",
		"爱发电接口是 https://ifdian.net，别把地址填成后台页面地址或主站域名",
	}
}

func diagnose(r pingResult) diag {
	d := diag{OK: r.OK}
	switch r.Stage {
	case "ok":
		d.OK = true
		d.Title = "✅ 连接正常，user_id 和 Token 都没问题"
		d.Detail = fmt.Sprintf("爱发电返回 ec=200 %s，签名校验通过。可以点「完成安装」了。", r.EM)
		return d
	case "request":
		d.Title = "❌ 请求都还没发出去"
		d.Detail = "构造请求时报错：" + r.Err
		d.Hints = []string{"检查 AFDIAN_API_BASE 这类自定义地址是否写成了合法 URL"}
	case "network":
		e := strings.ToLower(r.Err)
		switch {
		case strings.Contains(e, "no such host") || strings.Contains(e, "lookup ") || strings.Contains(e, "server misbehaving"):
			d.Title, d.Detail = "❌ 连不上：域名解析失败", "找不到爱发电服务器地址："+r.Err
		case strings.Contains(e, "timeout") || strings.Contains(e, "deadline") || strings.Contains(e, "timed out"):
			d.Title, d.Detail = "❌ 连不上：连接超时", "等不到爱发电回应："+r.Err
		case strings.Contains(e, "x509") || strings.Contains(e, "certificate") || strings.Contains(e, "tls:"):
			d.Title, d.Detail = "❌ 连不上：HTTPS 证书校验失败", r.Err
		case strings.Contains(e, "refused"):
			d.Title, d.Detail = "❌ 连不上：连接被拒绝", r.Err
		default:
			d.Title, d.Detail = "❌ 连不上：网络请求失败", r.Err
		}
		d.Hints = netHints()
	case "http":
		d.Title = "❌ 爱发电返回了 HTTP 异常状态"
		d.Detail = fmt.Sprintf("HTTP %d（正常应为 200），多半是接口地址不对、被反代拦截或爱发电暂时故障。", r.HTTPCode)
		d.Raw = r.Raw
		d.Hints = netHints()
	case "decode":
		d.Title = "❌ 连上了，但返回内容不是预期的 JSON"
		d.Detail = "爱发电应该返回 {\"ec\":200,...}，实际拿到的是别的内容，常被反代、WAF 或运营商错误页挡住。解析错误：" + r.Err
		d.Raw = r.Raw
		d.Hints = []string{"确认没有把 SITE_URL 或代理地址填到接口地址里", "用 curl -v https://ifdian.net/api/open/ping 看真实返回"}
	case "api":
		// 官方文档错误码：400001 params incomplete / 400002 time was expired /
		// 400003 params was not valid json string / 400004 no valid token found /
		// 400005 sign validation failed / 429 too many requests。
		switch r.EC {
		case 400002:
			d.Title = "❌ 连上了，但这台机器的时间不对"
			d.Detail = "爱发电说 ts 已过期（允许 3600 秒偏差）。签名里带秒级时间戳，容器/服务器时间不准就没法通过。"
			d.Hints = []string{"在容器里跑一下 date 看时间；用 tzdata/ntp 校时，Docker 容器继承宿主机时间，先修宿主机"}
		case 400004:
			d.Title = "❌ 连上了，但爱发电找不到有效凭证"
			d.Detail = "ec=400004 " + r.EM + "。user_id 或 API Token 无效，也可能是开发者权限没开通 / Token 被重置过。"
			d.Hints = []string{
				"去开发者后台重新核对 user_id 与 API Token，两个必须来自同一个账号",
				"确认开发者 API 功能已开通；Token 重新生成过的话，旧的立即失效",
				"确认填的是后台的 user_id，不是昵称、UID 显示名或方案 ID",
			}
		case 400005:
			d.Title = "❌ 连上了，但签名校验没过（Token 不对）"
			d.Detail = "ec=400005 " + r.EM + "。网络、接口和 user_id 基本没问题，就是 Token 与服务端对不上。"
			if r.KVString != "" {
				d.Detail += " 服务端期望的签名拼接串：" + r.KVString
			}
			d.Hints = []string{
				"最常见：Token 首尾带了空格或换行，重新从开发者后台复制一次",
				"确认 Token 与 user_id 是同一个账号的，且没有重新生成过",
				"按上面的 kv_string 可以离线复算 MD5，定位到底哪个字段拼错了",
			}
		case 400003, 400001:
			d.Title = "❌ 连上了，但接口参数格式没被接受"
			d.Detail = fmt.Sprintf("爱发电返回 ec=%d %s，属于服务端参数校验问题，不是凭证错误。", r.EC, r.EM)
			d.Hints = []string{"已自动用 query-order 接口复核过一次；如果仍然失败，可能是爱发电接口临时调整，稍后再试"}
		case 429:
			d.Title = "❌ 连上了，但被爱发电限流了"
			d.Detail = "请求太频繁（ec=429），稍等一两分钟再点测试连接即可，配置本身不一定有问题。"
			d.Hints = []string{"别连续猛点「测试连接」，等一会再试"}
		default:
			d.Title = "❌ 能连上爱发电，但凭证没通过"
			d.Detail = fmt.Sprintf("爱发电返回 ec=%d %s。网络和接口都是通的，问题在 user_id / API Token / 签名上。", r.EC, r.EM)
			d.Hints = []string{
				"最常见：Token 复制时首尾带了空格或换行，重新从开发者后台复制一次",
				"确认 user_id 和 API Token 来自同一个爱发电账号，且开发者权限已开通",
				"签名里带时间戳 ts，检查一下容器/服务器系统时间是否准（date 命令）",
			}
		}
		if r.Explain != "" {
			d.Detail += " 服务端说明：" + r.Explain
		}
	default:
		d.Title, d.Detail = "❌ 连接测试没通过", "未知状态："+r.Stage
	}
	return d
}

// checkSiteURL 只作为提醒：从容器内试着访问自己对外地址，失败不影响安装。
func (s *server) checkSiteURL(ctx context.Context, site string) []string {
	u, err := url.Parse(site)
	if err != nil || u.Host == "" {
		return []string{"站点地址格式看着不太对，安装后回调地址可能也拼不对。"}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, site+"/healthz", nil)
	if err != nil {
		return nil
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return []string{"顺手提醒：从容器里访问 " + site + "/healthz 没成功。若用了反代 + SSL，确认反代转发到容器 1457 端口、证书有效、POST 请求体原样透传；域名未解析或 NAT 回环限制时容器内访问不到自己也属正常，但爱发电回调必须能访问到这个地址。"}
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
	if resp.StatusCode != http.StatusOK {
		return []string{"顺手提醒：" + site + "/healthz 返回了 HTTP " + resp.Status + "，装完检查下反代配置。"}
	}
	return nil
}

func (s *server) setupParams(r *http.Request) (installConfig, diag, bool) {
	// 浏览器 fetch 传 FormData 时是 multipart/form-data，ParseForm 不解析它，
	// 必须显式 ParseMultipartForm；否则用户填满了也会报「一个字段都没收到」。
	var err error
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/form-data") {
		err = r.ParseMultipartForm(1 << 20)
	} else {
		err = r.ParseForm()
	}
	if err != nil {
		return installConfig{}, failDiag("请求读不了", err.Error()), false
	}
	f := r.PostForm
	ic := installConfig{
		SiteURL:       strings.TrimRight(strings.TrimSpace(f.Get("site_url")), "/"),
		AfdianUserID:  strings.TrimSpace(f.Get("afdian_user_id")),
		AfdianToken:   strings.TrimSpace(f.Get("afdian_token")),
		AdminPass:     f.Get("admin_pass"),
		GlobalFeeRate: strings.TrimSpace(f.Get("global_fee_rate")),
	}
	if ic.GlobalFeeRate == "" {
		ic.GlobalFeeRate = "6"
	}
	if err := validateInstall(ic); err != nil {
		got := []string{}
		for _, k := range []string{"site_url", "admin_pass", "global_fee_rate", "afdian_user_id", "afdian_token"} {
			if f.Get(k) != "" {
				got = append(got, k)
			}
		}
		detail := err.Error() + "，页面已经把这个输入框标红并滚过去了。"
		if len(got) == 0 {
			detail += " 服务端一个字段都没收到：反代可能把 POST 请求体丢了（检查 301/302 跳转、proxy_pass 与请求体转发）。"
		} else {
			detail += " 服务端收到的字段：" + strings.Join(got, "、") + "（只列字段名，不含内容）。"
		}
		d := failDiag("❌ 表单还差东西", detail)
		d.Field = installField(ic)
		return ic, d, false
	}
	return ic, diag{}, true
}

// installField 把校验错误对应到具体输入框，前端据此滚动定位。
func installField(ic installConfig) string {
	switch {
	case strings.TrimSpace(ic.SiteURL) == "", !strings.HasPrefix(ic.SiteURL, "http://") && !strings.HasPrefix(ic.SiteURL, "https://"):
		return "site_url"
	case ic.AdminPass == "", len(ic.AdminPass) < 6:
		return "admin_pass"
	case ic.AfdianUserID == "":
		return "afdian_user_id"
	case ic.AfdianToken == "":
		return "afdian_token"
	}
	if _, err := parseRate(ic.GlobalFeeRate); err != nil {
		return "global_fee_rate"
	}
	return ""
}

func failDiag(title, detail string) diag {
	return diag{OK: false, Title: title, Detail: detail}
}

// diagHTML 供后台「爱发电连接检查」复用同一套诊断文案。
func diagHTML(d diag) string {
	bg, border, color := "#eaf7ee", "#b7e2c3", "#1d6b39"
	if !d.OK {
		bg, border, color = "#fdeeee", "#f5c2c2", "#a12626"
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<div style="background:%s;border:1px solid %s;color:%s;border-radius:10px;padding:16px;margin:0 0 18px;font-size:14px;line-height:1.9;text-align:left">
<b>%s</b><br>%s`, bg, border, color, html.EscapeString(d.Title), html.EscapeString(d.Detail))
	if len(d.Hints) > 0 {
		b.WriteString("<ul>")
		for _, h := range d.Hints {
			fmt.Fprintf(&b, "<li>%s</li>", html.EscapeString(h))
		}
		b.WriteString("</ul>")
	}
	if d.Raw != "" {
		fmt.Fprintf(&b, `<br>服务端返回：<code>%s</code>`, html.EscapeString(d.Raw))
	}
	b.WriteString("</div>")
	for _, w := range d.Warnings {
		fmt.Fprintf(&b, `<div class="note">%s</div>`, html.EscapeString(w))
	}
	return b.String()
}

// testAfdian 用表单里的凭证临时建一个客户端去测，不碰正在运行的正式配置。
// ping 只测签名，再用真正跑业务的 query-order 复核，避免 ping 接口自身限制造成误判。
func (s *server) testAfdian(ctx context.Context, ic installConfig) diag {
	c := ic.apply(s.getConfig())
	tmp := c.newAfdian(&http.Client{Timeout: 8 * time.Second})
	r := tmp.ping(ctx)
	if !r.OK {
		q := tmp.checkQuery(ctx)
		if q.OK {
			r = q
			r.EM = "query-order 复核通过"
		} else if r.EC == 400003 || r.EC == 400001 || r.EC == 429 {
			r = q // 这两个结果更贴近真实业务调用
		}
	}
	d := diagnose(r)
	if d.OK {
		d.Warnings = s.checkSiteURL(ctx, c.SiteURL)
	}
	return d
}

func (s *server) handleSetupTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.installed.Load() {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ic, d, ok := s.setupParams(r)
	if !ok {
		respondJSON(w, d)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	respondJSON(w, s.testAfdian(ctx, ic))
}

func (s *server) handleSetupFinish(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.installed.Load() {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ic, d, ok := s.setupParams(r)
	if !ok {
		respondJSON(w, d)
		return
	}
	skip := r.PostForm.Get("skip") == "1" && os.Getenv("SETUP_ALLOW_SKIP") == "1"
	if !skip {
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		d = s.testAfdian(ctx, ic)
		cancel()
		if !d.OK {
			respondJSON(w, d) // 连不上就明确告诉哪儿有问题，不落库、不装半截
			return
		}
	}
	ic.InstalledAt = time.Now().Unix()
	if err := s.store.saveInstallConfig(ic); err != nil {
		respondJSON(w, failDiag("❌ 配置写不进数据库", err.Error()))
		return
	}
	_ = s.store.saveSettings(settings{GlobalFeeRate: ic.GlobalFeeRate})
	c := ic.apply(s.getConfig())
	s.applyConfig(c)
	slog.Info("安装完成，配置已即时生效", "site_url", c.SiteURL, "port", c.Port)
	respondJSON(w, diag{OK: true, Title: "装好了", Admin: "/admin/", Webhook: c.SiteURL + "/afdian"})
}
