package main

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

var reservedNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"), netip.MustParsePrefix("2002::/16"),
}

func publicDestination(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsGlobalUnicast() || addr.IsPrivate() || addr.Zone() != "" {
		return false
	}
	for _, p := range reservedNetworks {
		if p.Contains(addr) {
			return false
		}
	}
	return true
}

// 商户控制的目标使用独立连接池，在实际拨号时检查解析后的 IP，覆盖重定向。
func outboundClient(allowPrivate bool) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	dial := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	if !allowPrivate {
		dial.Control = func(_, address string, _ syscall.RawConn) error {
			target, err := netip.ParseAddrPort(address)
			if err != nil || !publicDestination(target.Addr()) {
				return errors.New("仅允许公网回调地址")
			}
			return nil
		}
	}
	tr.DialContext = dial.DialContext
	return &http.Client{Transport: tr, Timeout: 10 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 4 || !strings.EqualFold(req.URL.Hostname(), via[0].URL.Hostname()) || via[len(via)-1].URL.Scheme == "https" && req.URL.Scheme != "https" {
			return http.ErrUseLastResponse
		}
		return nil
	}}
}

var publicHTTP = outboundClient(false)

func (s *server) notifyClient() *http.Client {
	if s.callbackHTTP != nil {
		return s.callbackHTTP
	}
	return publicHTTP
}

func (s *server) browserRequestAllowed(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site == "cross-site" || site == "same-site" {
		return false
	}
	raw := r.Header.Get("Origin")
	if raw == "" {
		raw = r.Referer()
	}
	if raw == "" {
		return true
	}
	origin, err := url.Parse(raw)
	if err != nil || origin.Host == "" {
		return false
	}
	if s.installed.Load() {
		base, err := url.Parse(s.getConfig().SiteURL)
		if err == nil && base.Host != "" {
			return strings.EqualFold(origin.Host, base.Host) && origin.Scheme == base.Scheme
		}
	}
	return strings.EqualFold(origin.Host, r.Host)
}

func (s *server) httpPolicy(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Cache-Control", "no-store")
		p := r.URL.Path
		if strings.HasPrefix(p, "/admin/") || strings.HasPrefix(p, "/merchant/") || strings.HasPrefix(p, "/setup") {
			w.Header().Set("X-Frame-Options", "DENY")
			if r.Method == http.MethodPost && !s.browserRequestAllowed(r) {
				http.Error(w, "请从本站页面提交", http.StatusForbidden)
				return
			}
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if p == "/mapi.php" || p == "/submit.php" || p == "/api.php" {
			if r.Method != http.MethodGet && r.Method != http.MethodPost {
				w.Header().Set("Allow", "GET, POST")
				http.Error(w, "只支持 GET 和 POST", http.StatusMethodNotAllowed)
				return
			}
		}
		if r.Method == http.MethodPost && p != "/afdian" && !strings.HasPrefix(p, "/setup/") {
			if err := r.ParseForm(); err != nil {
				http.Error(w, "表单过大或格式错误", 400)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
