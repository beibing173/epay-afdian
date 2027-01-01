package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type server struct {
	mu             sync.RWMutex
	cfg            config
	store          *store
	afdian         *afdianClient
	http           *http.Client
	webhookKey     *rsa.PublicKey
	installed      atomic.Bool
	reconcileFails atomic.Int32 // 连续对账查单失败次数
}

// 安装完成时会在运行中替换配置与爱发电客户端，所以读取一律走访问器。
func (s *server) getConfig() config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

func (s *server) afdianClient() *afdianClient {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.afdian
}

func (s *server) applyConfig(c config) {
	s.mu.Lock()
	s.cfg = c
	s.afdian = c.newAfdian(s.http)
	s.mu.Unlock()
	s.installed.Store(true)
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		indexPage(w)
	})
	mux.HandleFunc("/submit.php", s.handleSubmit)
	mux.HandleFunc("/mapi.php", s.handleMapi)
	mux.HandleFunc("/api.php", s.handleAPI)
	mux.HandleFunc("/pay/cashier", s.handleCashier)
	mux.HandleFunc("/pay/go", s.handlePayGo)
	mux.HandleFunc("/pay/status", s.handlePayStatus)
	mux.HandleFunc("/pay/return", s.handlePayReturn)
	// Go 1.21 的 ServeMux 尚不支持 "POST /path" 写法，方法判定放在 handler 内。
	mux.HandleFunc("/afdian", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		s.handleWebhook(w, r)
	})
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		respondJSON(w, map[string]any{"status": "ok", "installed": s.installed.Load()})
	})
	s.registerSetup(mux)
	s.registerAdmin(mux)
	s.registerMerchant(mux)
	return s.setupGate(mux)
}

// setupGate：还没安装时，除了安装向导和健康检查，其它页面一律跳到 /setup。
func (s *server) setupGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.installed.Load() {
			next.ServeHTTP(w, r)
			return
		}
		p := r.URL.Path
		if p == "/healthz" || p == "/setup" || strings.HasPrefix(p, "/setup/") || p == "/favicon.ico" {
			next.ServeHTTP(w, r)
			return
		}
		http.Redirect(w, r, "/setup", http.StatusFound)
	})
}

func respondJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

func newTradeNo() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return "EP" + time.Now().Format("20060102150405") + strings.ToUpper(hex.EncodeToString(b))
}

// createEpayOrder 是 submit.php / mapi.php 共用的下单逻辑：验签 → 算钱 → 落库。
func (s *server) createEpayOrder(params map[string]string) (order, merchant, error) {
	pid := params["pid"]
	m, err := s.store.merchant(pid)
	if err != nil || m.Status != 1 {
		return order{}, merchant{}, fmt.Errorf("商户不存在或已停用")
	}
	if !verifyEpaySign(params, m.Key, params["sign"]) {
		return order{}, m, fmt.Errorf("签名校验失败")
	}
	outTradeNo := params["out_trade_no"]
	if outTradeNo == "" || len(outTradeNo) > 64 || strings.ContainsAny(outTradeNo, "| \t\r\n") {
		return order{}, m, fmt.Errorf("订单号不合法")
	}
	name := params["name"]
	if name == "" {
		return order{}, m, fmt.Errorf("商品名称不能为空")
	}
	money, err := parseCents(params["money"])
	if err != nil || money <= 0 {
		return order{}, m, fmt.Errorf("金额不合法（请传如 100.00 的元字符串）")
	}
	for _, kv := range [][2]string{{"notify_url", params["notify_url"]}, {"return_url", params["return_url"]}} {
		u, e := url.Parse(kv[1])
		if e != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return order{}, m, fmt.Errorf("%s 不合法", kv[0])
		}
	}

	rateStr := m.effectiveRate(s.store.settings().GlobalFeeRate)
	rate, err := parseRate(rateStr)
	if err != nil {
		return order{}, m, fmt.Errorf("商户费率配置有误: %w", err)
	}
	fee := feeOf(money, rate)
	mode := m.mode()
	payAmount := money
	if mode == feeModeUser {
		payAmount = money + fee
	}
	if payAmount < 500 {
		return order{}, m, fmt.Errorf("爱发电自选金额最低 5 元，当前实付 ¥%s", formatYuan(payAmount))
	}

	o := order{
		OutTradeNo:  outTradeNo,
		TradeNo:     newTradeNo(),
		PID:         pid,
		Type:        params["type"],
		Name:        name,
		Money:       money,
		FeeAmount:   fee,
		PayAmount:   payAmount,
		FeeMode:     mode,
		FeeRate:     rateStr,
		RemarkNeed:  m.RemarkRequired,
		NotifyURL:   params["notify_url"],
		ReturnURL:   params["return_url"],
		Param:       params["param"],
		ClientIP:    params["clientip"],
		Status:      "unpaid",
		NotifyState: "pending",
		CreatedAt:   time.Now().Unix(),
	}
	if o.Type == "" {
		o.Type = "alipay"
	}
	if o.RemarkNeed {
		shop := m.Name
		if shop == "" {
			shop = m.PID
		}
		o.RemarkExpect = remarkText(m.RemarkTemplate, o, shop)
	}
	if err = s.store.createOrder(o); err != nil {
		if err == errExists {
			old, e := s.store.order(pid, outTradeNo)
			if e == nil && old.PayAmount == payAmount {
				return old, m, nil // 幂等：同一订单号重复下单返回原订单
			}
		}
		return order{}, m, fmt.Errorf("创建订单失败: %w", err)
	}
	return o, m, nil
}

func (s *server) cashierURL(o order) string {
	return s.getConfig().SiteURL + "/pay/cashier?order_no=" + url.QueryEscape(o.TradeNo)
}

// ---------- 爱发电 Webhook ----------

func (s *server) handleWebhook(w http.ResponseWriter, r *http.Request) {
	remote := r.RemoteAddr
	if x := r.Header.Get("X-Forwarded-For"); x != "" {
		remote = x
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		s.logCallback("webhook", "请求体读不了", err.Error(), "", remote)
		respondJSON(w, map[string]any{"ec": 400, "em": "invalid JSON"})
		return
	}
	ec, em := s.processWebhook(r.Context(), raw, remote)
	// 存完整原始正文，后台可以一键重放；只保留最近 50 条。
	_ = s.store.addWebhookEvent(webhookEvent{
		ID: newID(), Raw: string(raw), Remote: remote,
		Result: fmt.Sprintf("ec=%d %s", ec, em), CreatedAt: time.Now().Unix(),
	})
	respondJSON(w, map[string]any{"ec": ec, "em": em})
}

// processWebhook 返回爱发电要求的 ec/em；重放时直接复用，逻辑只存在一份。
func (s *server) processWebhook(ctx context.Context, raw []byte, remote string) (int, string) {
	var event struct {
		Data struct {
			Sign  string      `json:"sign"`
			Type  string      `json:"type"`
			Order afdianOrder `json:"order"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &event); err != nil {
		s.logCallback("webhook", "请求体不是合法 JSON", err.Error()+" 片段："+prefix(string(raw), 200), "", remote)
		return 400, "invalid JSON"
	}
	if event.Data.Type != "order" || event.Data.Order.TradeNo == "" {
		s.logCallback("webhook", "测试事件/非订单事件", "type="+event.Data.Type+"，已回 ec=200", "", remote)
		return 200, ""
	}
	trade := event.Data.Order.TradeNo
	s.logCallback("webhook", "收到订单回调", "爱发电订单号 "+trade+"，正文："+prefix(string(raw), 250), trade, remote)
	if len(trade) > 128 {
		s.logCallback("webhook", "订单号异常", "长度超限", trade, remote)
		return 400, "invalid trade number"
	}
	// 签名是爱发电 2025-07-01 新增的：带签名就严格验；不带签名仍允许进入，
	// 因为下面一定会主动调 API 查单，只信 API 结果，伪造请求也造不出入账。
	if event.Data.Sign != "" {
		if err := verifyWebhook(s.webhookKey, event.Data.Order, event.Data.Sign); err != nil {
			s.logCallback("webhook", "验签失败", err.Error(), trade, remote)
			slog.Warn("webhook 验签失败", "error", err)
			return 403, "invalid webhook signature"
		}
	} else {
		s.logCallback("webhook", "未带签名", "以 API 查单结果为准", trade, remote)
		slog.Warn("webhook 未带签名，将以 API 查单结果为准", "trade", trade)
	}
	list, _, err := s.afdianClient().query(ctx, map[string]string{"out_trade_no": trade})
	if err != nil {
		s.logCallback("webhook", "查单失败", err.Error(), trade, remote)
		slog.Warn("webhook 查单失败", "error", err)
		return 500, "order verification unavailable"
	}
	matched := false
	for _, a := range list {
		if a.TradeNo != trade {
			continue
		}
		matched = true
		if err = s.markPaid(a); err != nil {
			s.logCallback("webhook", "入账被拒", err.Error(), trade, remote)
			slog.Warn("订单入账被拒", "trade", trade, "error", err)
			return 400, "payment does not match order"
		}
	}
	if !matched {
		s.logCallback("webhook", "查单没找到该订单", fmt.Sprintf("爱发电对 out_trade_no=%s 返回 %d 条，都不匹配", trade, len(list)), trade, remote)
	} else {
		s.logCallback("webhook", "回调处理完成", "查单匹配并已按结果处理", trade, remote)
	}
	return 200, ""
}

// markPaid 校验金额/订单号/备注，然后入账并排队通知；不匹配时留下疑似订单待人认领。
func (s *server) markPaid(a afdianOrder) error {
	if a.Status != 2 {
		return nil // 未支付完成
	}
	o, err := s.store.orderByNo(a.CustomOrderID)
	if err != nil {
		e := fmt.Errorf("找不到对应订单: %w", err)
		s.noteSuspect(a, e.Error(), "custom_order_id 在本地订单库里没有对应订单")
		return e
	}
	if o.Paid {
		return nil // 幂等
	}
	got, err := parseCents(a.TotalAmount)
	if err != nil || got != o.PayAmount {
		e := fmt.Errorf("金额不一致: 期望 %s 实收 %s", formatYuan(o.PayAmount), a.TotalAmount)
		s.noteSuspect(a, e.Error(), "金额不匹配")
		return e
	}
	if o.RemarkNeed && !remarkMatches(o, a.Remark) {
		e := fmt.Errorf("订单备注不匹配（期望包含 %s 或 %s，实际 %q）", o.OutTradeNo, o.RemarkExpect, a.Remark)
		s.noteSuspect(a, e.Error(), "备注不匹配")
		return e
	}
	if err = s.creditOrder(o, a.TradeNo); err != nil {
		return err
	}
	s.resolveSuspects(a.TradeNo, "claimed")
	return nil
}

// creditOrder 是入账的唯一实现：自动回调、对账补单、人工认领都走它。
func (s *server) creditOrder(o order, afdianTradeNo string) error {
	now := time.Now().Unix()
	o.Paid, o.PaidAt = true, now
	o.Status = "paid"
	o.NotifyState, o.NextNotify, o.NotifyTries = "pending", now, 0
	o.AfdianTradeNo = afdianTradeNo
	if err := s.store.saveOrder(o); err != nil {
		return err
	}
	// 余额：记原额 + 单独手续费流水（商户承担模式才扣）
	avail := dNAt(now, s.store.settings().settleDays())
	m, e := s.store.merchant(o.PID)
	if e != nil {
		m = merchant{PID: o.PID}
	}
	_ = s.store.addLedger(ledger{
		ID: newID(), PID: o.PID, OrderNo: o.OutTradeNo, Kind: "order",
		Amount: o.Money, Note: "订单入账", CreatedAt: now, AvailableAt: avail,
	})
	if m.mode() == feeModeMerchant && o.FeeAmount > 0 {
		_ = s.store.addLedger(ledger{
			ID: newID(), PID: o.PID, OrderNo: o.OutTradeNo, Kind: "fee",
			Amount: -o.FeeAmount, Note: "手续费（" + o.FeeRate + "%）",
			CreatedAt: now, AvailableAt: avail,
		})
	}
	slog.Info("订单已支付", "pid", o.PID, "out_trade_no", o.OutTradeNo, "pay_amount", formatYuan(o.PayAmount))
	return nil
}

// noteSuspect 把对不上号的付款单独记一笔，后台「疑似订单」页可人工认领或忽略。
func (s *server) noteSuspect(a afdianOrder, reason, source string) {
	if _, ok := s.store.findSuspect(a.TradeNo); ok {
		return // 同一笔爱发电订单只留一条待处理
	}
	pid, expect := "", ""
	if o, err := s.store.orderByNo(a.CustomOrderID); err == nil {
		pid, expect = o.PID, formatYuan(o.PayAmount)
	}
	_ = s.store.addSuspect(suspectCase{
		ID: newID(), AfdianTradeNo: a.TradeNo, OutTradeNo: a.CustomOrderID,
		PID: pid, Reason: source + "：" + reason, Expect: expect,
		Got: a.TotalAmount, Remark: prefix(a.Remark, 200),
		Status: "pending", CreatedAt: time.Now().Unix(),
	})
	s.logCallback("suspect", "登记疑似订单", source+"："+reason, a.TradeNo, "")
}

func (s *server) resolveSuspects(afdianTradeNo, status string) {
	for _, c := range s.store.suspects() {
		if c.AfdianTradeNo == afdianTradeNo && c.Status == "pending" {
			c.Status, c.HandledAt = status, time.Now().Unix()
			_ = s.store.addSuspect(c)
		}
	}
}

// claimSuspect 人工认领：管理员确认钱确实到了，指定对应商户订单号后强制入账。
func (s *server) claimSuspect(id, outTradeNo string) error {
	c, err := s.store.suspect(id)
	if err != nil || c.Status != "pending" {
		return fmt.Errorf("疑似订单不存在或已处理")
	}
	o, err := s.store.orderByNo(strings.TrimSpace(outTradeNo))
	if err != nil {
		return fmt.Errorf("本地找不到商户订单号 %s", outTradeNo)
	}
	if !o.Paid {
		if err = s.creditOrder(o, c.AfdianTradeNo); err != nil {
			return err
		}
	}
	c.OutTradeNo, c.Status, c.HandledAt = o.OutTradeNo, "claimed", time.Now().Unix()
	if err = s.store.addSuspect(c); err != nil {
		return err
	}
	s.logCallback("diagnose", "人工认领入账完成", "疑似订单 "+id+" 认领到 "+o.OutTradeNo, c.AfdianTradeNo, "")
	return nil
}
