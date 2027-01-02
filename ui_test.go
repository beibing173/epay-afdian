package main

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEmbeddedFrontend(t *testing.T) {
	s := testServer(t)
	for _, installed := range []bool{false, true} {
		s.installed.Store(installed)
		for file, want := range map[string]string{"mark.svg": "image/svg+xml", "shore.svg": "image/svg+xml", "site.css": "text/css", "site.js": "text/javascript"} {
			w := httptest.NewRecorder()
			s.routes().ServeHTTP(w, httptest.NewRequest("GET", "/web/"+file, nil))
			if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), want) || w.Body.Len() == 0 {
				t.Errorf("asset %s unavailable, installed=%v: %d %s", file, installed, w.Code, w.Header().Get("Content-Type"))
			}
		}
	}
}

func TestCashierRemarkEscaping(t *testing.T) {
	s := testServer(t)
	m := testMerchant(t, s, "1001", "user")
	m.RemarkRequired = true
	m.RemarkTemplate = "订单 <商品> {out_trade_no}"
	check(t, s.store.saveMerchant(m))
	o := testOrder(t, s, m, strings.Repeat("9", 64))
	w := httptest.NewRecorder()
	renderCashier(w, s, o)
	body := w.Body.String()
	for _, part := range []string{"&lt;商品&gt;", o.OutTradeNo, "106.00", "复制备注", "data-copy", "/pay/go?order_no=" + o.TradeNo} {
		if !strings.Contains(body, part) {
			t.Errorf("missing cashier field %q", part)
		}
	}
	if strings.Contains(body, "<商品>") {
		t.Fatal("unescaped remark")
	}
}
