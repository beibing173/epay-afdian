package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
)

func post(s *server, path, origin string, v url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", path, strings.NewReader(v.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, r)
	return w
}

func TestSetupLoginBackup(t *testing.T) {
	s := testServer(t)
	s.installed.Store(false)
	t.Setenv("SETUP_ALLOW_SKIP", "1")
	form := url.Values{"site_url": {"https://pay.example"}, "afdian_user_id": {"demo"}, "afdian_token": {"example"}, "admin_pass": {"example-secret"}, "global_fee_rate": {"4.5"}, "skip": {"1"}}
	w := post(s, "/setup/finish", "", form)
	if !s.installed.Load() {
		t.Fatal(w.Body.String())
	}
	if post(s, "/setup/finish", "", form).Code != 405 {
		t.Fatal("reinstallation allowed")
	}
	st := s.store.settings()
	if st.BackupHours != 6 || st.BackupKeep != 7 || st.GlobalFeeRate != "4.5" || st.SettleDays != 1 {
		t.Fatal(st)
	}
	login := url.Values{"password": {"example-secret"}}
	if post(s, "/admin/login", "https://wrong.example", login).Code != 403 {
		t.Fatal("foreign origin")
	}
	w = post(s, "/admin/login", "https://pay.example", login)
	cookies := w.Result().Cookies()
	if w.Code != 302 || len(cookies) != 1 || !cookies[0].Secure || !cookies[0].HttpOnly {
		t.Fatal(w.Code, cookies)
	}
	r := httptest.NewRequest("GET", "/admin/", nil)
	r.AddCookie(cookies[0])
	if !s.isAdmin(r) || s.checkAdmin("bad") {
		t.Fatal("login validation failed")
	}
	s.tickBackup()
	files, err := filepath.Glob(filepath.Join(s.store.backupDir(), "*.db"))
	check(t, err)
	if len(files) != 1 || s.store.metaTime("last_backup") == 0 {
		t.Fatal("backup missing")
	}
	restored, err := openStore(files[0])
	check(t, err)
	defer restored.close()
	ic, ok, err := restored.installConfig()
	check(t, err)
	if !ok || ic.AdminHash == "" || ic.AdminPass != "" || restored.settings() != st {
		t.Fatal("backup restore mismatch")
	}
}

func TestLegacyInstallation(t *testing.T) {
	s := testServer(t)
	store := s.store
	check(t, store.db.Update(func(tx *bolt.Tx) error {
		return putJSON(tx.Bucket([]byte("meta")), "install", installConfig{InstalledAt: 1, AdminPass: "legacy-password", SiteURL: "https://pay.example"})
	}))
	check(t, store.saveSettings(settings{GlobalFeeRate: "7"}))
	ic, ok, err := store.installConfig()
	check(t, err)
	s.applyConfig(ic.apply(config{}))
	if !ok || ic.AdminPass != "" || !s.checkAdmin("legacy-password") {
		t.Fatal("password not migrated")
	}
	st := store.settings()
	if st.GlobalFeeRate != "7" || st.BackupHours != 6 {
		t.Fatal(st)
	}
	st.BackupHours = 0
	check(t, store.saveSettings(st))
	s.tickBackup()
	if len(store.backups()) != 0 {
		t.Fatal("explicit opt-out ignored")
	}
	check(t, store.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte("meta"))
		if strings.Contains(string(b.Get([]byte("install"))), "legacy-password") {
			t.Fatal("plaintext in active record")
		}
		return b.Put([]byte("install"), []byte("malformed"))
	}))
	if _, _, err = store.installConfig(); err == nil {
		t.Fatal("damaged installation treated as fresh")
	}
}

func TestBackupFailureAndConcurrentSnapshots(t *testing.T) {
	s := testServer(t)
	path := s.store.backupDir()
	check(t, os.WriteFile(path, []byte("block"), 0600))
	s.tickBackup()
	if s.store.metaTime("last_backup") != 0 {
		t.Fatal("failure recorded as success")
	}
	check(t, os.Remove(path))
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.store.backup(2); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if len(s.store.backups()) != 2 {
		t.Fatal(s.store.backups())
	}
}

func TestRatesAmountsAndDates(t *testing.T) {
	for _, r := range []string{"100.01", "101", "-1", "1.-1", "1.+1", "1.000", "NaN", "1."} {
		if _, err := parseRate(r); err == nil {
			t.Errorf("invalid rate %q", r)
		}
	}
	if feeOf(25, 600) != 2 || feeOf(maxAmount, 10000) != maxAmount {
		t.Fatal("fee rounding or overflow")
	}
	for _, s := range []string{"1.234", "-1", "1e3", "92233720368547758.07"} {
		if _, err := parseCents(s); err == nil {
			t.Error(s)
		}
	}
	ts := time.Date(2024, 2, 28, 23, 59, 59, 0, cstZone)
	if dNAt(ts.Unix(), 1) != ts.Unix()+1 || dNAt(ts.Unix(), 2) != ts.Unix()+86401 {
		t.Fatal("D+N")
	}
	if !strings.Contains(settlementLabel(time.Now().Unix()+3600), "待结算") {
		t.Fatal("future ledger already settled")
	}
}

func TestDirectJumpAndRemark(t *testing.T) {
	s := testServer(t)
	st := defaultSettings()
	st.DirectJump = true
	check(t, s.store.saveSettings(st))
	m := testMerchant(t, s, "1", "user")
	for _, remark := range []bool{false, true} {
		m.RemarkRequired = remark
		check(t, s.store.saveMerchant(m))
		no, want := "direct", "/pay/go?"
		if remark {
			no, want = "remark", "/pay/cashier?"
		}
		v := url.Values{}
		for k, p := range orderParams(m, no, "https://shop.example/notify") {
			v.Set(k, p)
		}
		w := post(s, "/mapi.php", "https://shop.example", v)
		var result struct {
			PayURL  string `json:"payurl"`
			TradeNo string `json:"trade_no"`
		}
		check(t, json.Unmarshal(w.Body.Bytes(), &result))
		if !strings.Contains(result.PayURL, want) {
			t.Fatal(w.Body.String())
		}
		o, err := s.store.orderByTradeNo(result.TradeNo)
		check(t, err)
		a := payment(o, "AF"+no)
		if remark {
			if s.markPaid(a) == nil {
				t.Fatal("missing remark accepted")
			}
			a.Remark = o.RemarkExpect
		}
		check(t, s.markPaid(a))
		w = httptest.NewRecorder()
		s.routes().ServeHTTP(w, httptest.NewRequest("GET", "/pay/return?order_no="+o.TradeNo, nil))
		u, err := url.Parse(w.Header().Get("Location"))
		check(t, err)
		if u.Host != "shop.example" || u.Query().Get("money") != "100.00" || u.Query().Get("sign") == "" {
			t.Fatal(u)
		}
	}
}

func TestCallbackPolicy(t *testing.T) {
	for _, ip := range []string{"::1", "127.0.0.1", "10.0.0.1", "169.254.169.254", "::ffff:192.168.1.12", "fd00::1", "100.64.1.1"} {
		if publicDestination(netip.MustParseAddr(ip)) {
			t.Error(ip)
		}
	}
	if !publicDestination(netip.MustParseAddr("1.1.1.1")) {
		t.Fatal("public address rejected")
	}
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected connection") }))
	defer local.Close()
	if resp, err := publicHTTP.Get(local.URL); err == nil {
		resp.Body.Close()
		t.Fatal("loopback connection permitted")
	}
}

func TestDashboardPagesAndIsolation(t *testing.T) {
	s := testServer(t)
	m := testMerchant(t, s, "001", "user")
	other := testMerchant(t, s, "002", "merchant")
	a, b := testOrder(t, s, m, "shared"), testOrder(t, s, other, "shared")
	check(t, s.markPaid(payment(a, "AF1")))
	check(t, s.markPaid(payment(b, "AF2")))
	due, err := s.store.dueOrders(time.Now().Unix())
	check(t, err)
	for _, o := range due {
		check(t, s.store.finishNotify(o, "done", "log-"+o.TradeNo))
	}
	w := post(s, "/merchant/login", "https://pay.example", url.Values{"pid": {m.PID}, "key": {m.Key}})
	if w.Code != 302 {
		t.Fatal(w.Code)
	}
	mc := w.Result().Cookies()[0]
	ac := &http.Cookie{Name: adminCookie, Value: s.adminToken()}
	h := s.routes()
	for _, path := range []string{"/admin/", "/admin/merchants", "/admin/ledger", "/admin/orders?pid=001&q=shared", "/admin/logs", "/admin/settings", "/admin/callbacks", "/admin/suspects", "/admin/runtime", "/merchant/", "/merchant/orders", "/merchant/ledger", "/merchant/logs", "/merchant/api", "/merchant/settings"} {
		r := httptest.NewRequest("GET", path, nil)
		merchantPage := strings.HasPrefix(path, "/merchant")
		if merchantPage {
			r.AddCookie(mc)
		} else {
			r.AddCookie(ac)
		}
		w = httptest.NewRecorder()
		h.ServeHTTP(w, r)
		body := w.Body.String()
		if w.Code != 200 || strings.Contains(body, "%!") || !strings.Contains(body, "</html>") {
			t.Errorf("page %s failed (%d)", path, w.Code)
		}
		if (merchantPage || strings.Contains(path, "?pid=")) && strings.Contains(body, b.TradeNo) {
			t.Error("unexpected order in filtered view", path)
		}
		if path == "/merchant/logs" && !strings.Contains(body, "log-"+a.TradeNo) {
			t.Fatal("missing log")
		}
	}
	m.Status = 0
	check(t, s.store.saveMerchant(m))
	r := httptest.NewRequest("GET", "/merchant/", nil)
	r.AddCookie(mc)
	if _, ok := s.merchantOf(r); ok {
		t.Fatal("disabled merchant session still active")
	}
	if _, err := s.store.updateRemarks(m, true, "test"); err == nil {
		t.Fatal("stale session changed merchant")
	}
}

func TestConcurrentClaimSingleCredit(t *testing.T) {
	s := testServer(t)
	m := testMerchant(t, s, "001", "user")
	a, b := testOrder(t, s, m, "first"), testOrder(t, s, m, "second")
	check(t, s.store.addSuspect(suspectCase{ID: "case", AfdianTradeNo: "AF", Got: "106", Status: "pending"}))
	done := make(chan error, 2)
	for _, o := range []order{a, b} {
		go func(no string) { done <- s.claimSuspect("case", no, false) }(o.TradeNo)
	}
	e1, e2 := <-done, <-done
	if (e1 == nil) == (e2 == nil) {
		t.Fatal("expected a single winner", e1, e2)
	}
	ls, err := s.store.ledger(m.PID)
	check(t, err)
	if len(ls) != 1 {
		t.Fatal(ls)
	}
	c, err := s.store.suspect("case")
	check(t, err)
	paid, err := s.store.orderByTradeNo(c.ClaimedTradeNo)
	check(t, err)
	if c.Status != "claimed" || !paid.Paid || paid.OutTradeNo != ls[0].OrderNo {
		t.Fatal("inconsistent claim")
	}
}

func TestConcurrentInstall(t *testing.T) {
	s := testServer(t)
	c := make(chan error, 2)
	for _, rate := range []string{"4", "5"} {
		go func(r string) {
			c <- s.store.saveInstallConfig(&installConfig{InstalledAt: 1, AdminPass: "admin-test", GlobalFeeRate: r})
		}(rate)
	}
	e1, e2 := <-c, <-c
	if (e1 == nil) == (e2 == nil) {
		t.Fatal("expected one installation", e1, e2)
	}
	ic, ok, err := s.store.installConfig()
	check(t, err)
	if !ok || s.store.settings().GlobalFeeRate != ic.GlobalFeeRate {
		t.Fatal("partial installation")
	}
}

func TestWebhookAndSignatureBoundaries(t *testing.T) {
	s := testServer(t)
	m := testMerchant(t, s, "1", "merchant")
	p := orderParams(m, "signed", "https://shop.example/callback")
	p["money"] = "10"
	if _, _, err := s.createEpayOrder(p); err == nil {
		t.Fatal("changed request accepted")
	}
	r := httptest.NewRequest("POST", "/afdian", strings.NewReader(`{"data":{"type":"order","order":{"out_trade_no":"AF"},"sign":"invalid"}}`))
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, r)
	if !strings.Contains(w.Body.String(), `"ec":403`) {
		t.Fatal(w.Body.String())
	}
	if len(s.store.webhookEvents()) != 1 {
		t.Fatal("callback not captured")
	}
}
