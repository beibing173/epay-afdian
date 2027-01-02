package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	bolt "go.etcd.io/bbolt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func testServer(t *testing.T) *server {
	t.Helper()
	db, err := openStore(filepath.Join(t.TempDir(), "test.db"))
	check(t, err)
	t.Cleanup(db.close)
	key, err := parsePublicKey()
	check(t, err)
	s := &server{store: db, http: http.DefaultClient, webhookKey: key}
	s.applyConfig(config{SiteURL: "https://pay.example", AfdianUserID: "demo"})
	return s
}

func testMerchant(t *testing.T, s *server, pid, mode string) merchant {
	t.Helper()
	m := merchant{PID: pid, Status: 1, Key: "key-" + pid, FeeMode: mode}
	check(t, s.store.saveMerchant(m))
	return m
}

func orderParams(m merchant, no, target string) map[string]string {
	p := map[string]string{"pid": m.PID, "out_trade_no": no, "name": "测试订单", "money": "100", "notify_url": target, "return_url": "https://shop.example/return", "param": "foo"}
	p["sign"] = epaySign(p, m.Key)
	return p
}

func testOrder(t *testing.T, s *server, m merchant, no string) order {
	t.Helper()
	o, _, err := s.createEpayOrder(orderParams(m, no, "https://shop.example/notify"))
	check(t, err)
	return o
}

func payment(o order, id string) afdianOrder {
	return afdianOrder{TradeNo: id, Status: 2, TotalAmount: formatYuan(o.PayAmount), CustomOrderID: o.paymentRef()}
}

func TestMerchantIsolationAndSnapshots(t *testing.T) {
	s := testServer(t)
	a, b := testMerchant(t, s, "1", "user"), testMerchant(t, s, "2", "user")
	x, y := testOrder(t, s, a, "shared"), testOrder(t, s, b, "shared")
	if s.afdian.checkout(x) == s.afdian.checkout(y) || x.paymentRef() != x.TradeNo {
		t.Fatal("payment references collide")
	}
	a.FeeMode = "merchant"
	check(t, s.store.saveMerchant(a))
	if retry := testOrder(t, s, a, "shared"); retry.TradeNo != x.TradeNo || retry.PayAmount != 10600 {
		t.Fatal("retry changed order")
	}
	p := orderParams(a, "shared", "https://other.example")
	if _, _, err := s.createEpayOrder(p); err == nil {
		t.Fatal("accepted changed callback")
	}
	check(t, s.markPaid(payment(x, "A")))
	balances, err := s.store.balances(time.Now().Unix())
	bal := balances[a.PID].total
	check(t, err)
	if bal != 10000 {
		t.Fatalf("user mode credited %d", bal)
	}
	other, err := s.store.orderByTradeNo(y.TradeNo)
	check(t, err)
	if other.Paid {
		t.Fatal("credited wrong merchant")
	}
	if !errors.Is(s.markPaid(payment(y, "A")), errPaymentUsed) {
		t.Fatal("provider transaction reused")
	}
	z := testOrder(t, s, a, "second")
	a.FeeMode = "user"
	check(t, s.store.saveMerchant(a))
	check(t, s.markPaid(payment(z, "B")))
	balances, err = s.store.balances(time.Now().Unix())
	bal = balances[a.PID].total
	check(t, err)
	if bal != 19400 {
		t.Fatalf("merchant mode balance %d", bal)
	}
	orders, err := s.store.orders()
	check(t, err)
	_, _, credit, _ := fundingSummary(orders, s.store.settings())
	if credit != bal {
		t.Fatal("summary differs from ledger")
	}
}

func TestConcurrentCallbacksAndNotify(t *testing.T) {
	s := testServer(t)
	m := testMerchant(t, s, "1", "user")
	var calls atomic.Int32
	shop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		p := epayParams(r)
		if !verifyEpaySign(p, m.Key, p["sign"]) || p["money"] != "100.00" || p["existing"] != "1" || p["out_trade_no"] != "shared" {
			t.Error("bad callback")
		}
		fmt.Fprint(w, "SUCCESS\n")
	}))
	defer shop.Close()
	s.callbackHTTP = outboundClient(true)
	o, _, err := s.createEpayOrder(orderParams(m, "shared", shop.URL+"?existing=1"))
	check(t, err)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/open/query-order" {
			t.Error("wrong API")
		}
		respondJSON(w, map[string]any{"ec": 200, "data": map[string]any{"list": []afdianOrder{payment(o, "AF")}, "total_page": 1}})
	}))
	defer api.Close()
	s.afdian.baseURL = api.URL
	ctx := context.Background()
	raw := []byte(`{"data":{"type":"order","order":{"out_trade_no":"AF","total_amount":"1.00"}}}`)
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ec, msg := s.processWebhook(ctx, raw, "test"); ec != 200 {
				t.Error(ec, msg)
			}
		}()
	}
	s.reconcile(ctx)
	wg.Wait()
	s.notifyDue(ctx)
	s.notifyDue(ctx)
	ls, err := s.store.ledger(m.PID)
	check(t, err)
	if len(ls) != 1 || calls.Load() != 1 {
		t.Fatal("duplicate ledger or notification", len(ls), calls.Load())
	}
	for _, pid := range []string{"1", "2"} {
		logs, err := s.store.notifyLogs(pid)
		check(t, err)
		if pid == "1" && len(logs) != 1 || pid == "2" && len(logs) != 0 {
			t.Fatal("log isolation failed")
		}
	}
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest("GET", "/pay/go?order_no="+o.TradeNo, nil))
	if !strings.HasPrefix(w.Header().Get("Location"), "/pay/return?") {
		t.Fatal("can repay paid order")
	}
}

func TestSuspectClaim(t *testing.T) {
	s := testServer(t)
	m := testMerchant(t, s, "1", "user")
	o := testOrder(t, s, m, "suspect")
	a := payment(o, "AF")
	a.TotalAmount = "90"
	if s.markPaid(a) == nil {
		t.Fatal("accepted mismatch")
	}
	_ = s.markPaid(a)
	cases := s.store.suspects()
	if len(cases) != 1 {
		t.Fatal("repeated suspect")
	}
	id := cases[0].ID
	if s.claimSuspect(id, o.TradeNo, false) == nil {
		t.Fatal("accepted mismatch without confirmation")
	}
	check(t, s.claimSuspect(id, o.TradeNo, true))
	if s.claimSuspect(id, o.TradeNo, true) == nil || s.store.ignoreSuspect(id) == nil {
		t.Fatal("stale update")
	}
	credited, err := s.store.orderByTradeNo(o.TradeNo)
	check(t, err)
	if !credited.Paid || credited.received() != 9000 {
		t.Fatal(credited)
	}
	if !errors.Is(s.markPaid(payment(o, "OTHER")), errAlreadyPaid) {
		t.Fatal("ignored duplicate payment")
	}
	if len(s.store.suspects()) != 2 {
		t.Fatal("missing duplicate payment case")
	}
}

func TestLegacyDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := bolt.Open(path, 0600, nil)
	check(t, err)
	check(t, db.Update(func(tx *bolt.Tx) error {
		b, e := tx.CreateBucket([]byte("orders"))
		if e != nil {
			return e
		}
		for _, o := range []order{
			{PID: "1", TradeNo: "EP1", OutTradeNo: "same"},
			{PID: "2", TradeNo: "EP2", OutTradeNo: "same"},
			{PID: "1", TradeNo: "EP3", OutTradeNo: "unique", PayAmount: 500, Money: 500},
			{PID: "2", TradeNo: "EP4", OutTradeNo: "done", Paid: true, AfdianTradeNo: "used", NotifyState: "pending"},
		} {
			if e := putJSON(b, orderKey(o.PID, o.OutTradeNo), o); e != nil {
				return e
			}
		}
		return nil
	}))
	check(t, db.Close())
	st, err := openStore(path)
	check(t, err)
	s := &server{store: st}
	if !errors.Is(s.markPaid(afdianOrder{Status: 2, CustomOrderID: "same", TradeNo: "conflict"}), errAmbiguous) {
		t.Fatal("ambiguous legacy payment accepted")
	}
	o, err := st.orderByTradeNo("EP3")
	check(t, err)
	if !errors.Is(s.markPaid(payment(o, "used")), errPaymentUsed) {
		t.Fatal("reused historical payment")
	}
	check(t, s.markPaid(payment(o, "new")))
	st.close()
	st, err = openStore(path)
	check(t, err)
	defer st.close()
	due, err := st.dueOrders(time.Now().Unix())
	check(t, err)
	if len(due) != 2 {
		t.Fatal("missing notifications after restart", due)
	}
	check(t, st.finishNotify(due[0], "pending", "retry"))
	now := time.Now().Unix()
	for delta, want := range map[int64]int{0: 1, 31: 2} {
		queue, err := st.dueOrders(now + delta)
		check(t, err)
		if len(queue) != want {
			t.Fatal("incorrect retry schedule", delta, queue)
		}
	}
}

func TestReconcileContinues(t *testing.T) {
	s := testServer(t)
	o := testOrder(t, s, testMerchant(t, s, "1", "user"), "old")
	s.store.setMetaTime("reconcile_page", 21)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Params string }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		var list []afdianOrder
		switch req.Params {
		case `{"page":1}`:
		case `{"page":21}`:
			list = []afdianOrder{payment(o, "AF")}
		default:
			t.Error("unexpected page", req.Params)
		}
		respondJSON(w, map[string]any{"ec": 200, "data": map[string]any{"list": list, "total_page": 21}})
	}))
	defer api.Close()
	s.afdian.baseURL = api.URL
	s.reconcile(context.Background())
	got, err := s.store.orderByTradeNo(o.TradeNo)
	check(t, err)
	if !got.Paid || s.store.metaTime("reconcile_page") != 1 {
		t.Fatal("deep page missed")
	}
}

func TestRefundUnsupported(t *testing.T) {
	s := testServer(t)
	m := testMerchant(t, s, "1", "user")
	o := testOrder(t, s, m, "a")
	check(t, s.markPaid(payment(o, "AF")))
	v := url.Values{"act": {"refund"}, "pid": {m.PID}, "key": {m.Key}, "trade_no": {o.TradeNo}}
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest("GET", "/api.php?"+v.Encode(), nil))
	var result struct {
		Code int
		Msg  string
	}
	check(t, json.Unmarshal(w.Body.Bytes(), &result))
	if result.Code != -1 || result.Msg != "该渠道不支持在线退款" {
		t.Fatal(w.Body.String())
	}
	check(t, s.store.db.View(func(tx *bolt.Tx) error {
		if tx.Bucket([]byte("refunds")) != nil {
			t.Error("unexpected refund storage")
		}
		return nil
	}))
	r := httptest.NewRequest("GET", "/merchant/refund", nil)
	r.AddCookie(&http.Cookie{Name: merchantCookie, Value: s.merchantToken(m)})
	w = httptest.NewRecorder()
	s.routes().ServeHTTP(w, r)
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/merchant/" {
		t.Fatal("legacy refund link must redirect to overview")
	}
}

func TestMerchantLoginRoundTrip(t *testing.T) {
	s := testServer(t)
	m := testMerchant(t, s, "店铺-01", "user")
	w := post(s, "/merchant/login", "https://pay.example", url.Values{"pid": {m.PID}, "key": {m.Key}})
	if w.Code != 302 {
		t.Fatal(w.Code)
	}
	r := httptest.NewRequest("GET", "/merchant/", nil)
	r.AddCookie(w.Result().Cookies()[0])
	if got, ok := s.merchantOf(r); !ok || got.PID != m.PID {
		t.Fatal("merchant cookie did not round trip")
	}
	m.Key = "rotated"
	check(t, s.store.saveMerchant(m))
	if _, ok := s.merchantOf(r); ok {
		t.Fatal("old cookie remained active")
	}
}

func TestFailedNotificationRetry(t *testing.T) {
	s := testServer(t)
	m := testMerchant(t, s, "1", "user")
	var calls atomic.Int32
	shop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(503)
		}
		fmt.Fprint(w, "success")
	}))
	defer shop.Close()
	s.callbackHTTP = outboundClient(true)
	o, _, err := s.createEpayOrder(orderParams(m, "retry", shop.URL))
	check(t, err)
	check(t, s.markPaid(payment(o, "AF")))
	ctx := context.Background()
	s.notifyDue(ctx)
	s.notifyDue(ctx)
	if calls.Load() != 1 {
		t.Fatal("premature retry")
	}
	due, err := s.store.dueOrders(time.Now().Unix() + 31)
	check(t, err)
	if len(due) != 1 || due[0].NotifyTries != 1 {
		t.Fatal(due)
	}
	state, message := s.notify(ctx, due[0])
	check(t, s.store.finishNotify(due[0], state, message))
	queue, err := s.store.dueOrders(time.Now().Unix() + 3600)
	check(t, err)
	if state != "done" || len(queue) != 0 || calls.Load() != 2 {
		t.Fatal(state, queue)
	}
}

func TestCreditRollback(t *testing.T) {
	s := testServer(t)
	o := testOrder(t, s, testMerchant(t, s, "1", "merchant"), "rollback")
	// 在事务末尾通过不可解析的旧记录触发错误，验证之前的写入都被撤销。
	check(t, s.store.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte("suspects")).Put([]byte("bad"), []byte("{"))
	}))
	if err := s.markPaid(payment(o, "AF")); err == nil {
		t.Fatal("expected failure")
	}
	cur, err := s.store.orderByTradeNo(o.TradeNo)
	check(t, err)
	pending, err := s.store.pendingRefs()
	check(t, err)
	due, err := s.store.dueOrders(time.Now().Unix())
	check(t, err)
	ls, err := s.store.ledger(o.PID)
	check(t, err)
	if cur.Paid || !pending[o.paymentRef()] || len(due) != 0 || len(ls) != 0 {
		t.Fatal("partial credit after rollback")
	}
	check(t, s.store.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte("suspects")).Delete([]byte("bad"))
	}))
	check(t, s.markPaid(payment(o, "AF")))
}
