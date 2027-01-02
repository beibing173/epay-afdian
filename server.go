package main

import (
	"context"

	"crypto/rsa"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

type server struct {
	mu             sync.RWMutex
	cfg            config
	store          *store
	afdian         *afdianClient
	http           *http.Client
	callbackHTTP   *http.Client
	webhookKey     *rsa.PublicKey
	installed      atomic.Bool
	reconciling    atomic.Bool
	notifying      atomic.Bool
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
	mux.HandleFunc("/web/", serveAsset)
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
	return s.httpPolicy(s.setupGate(mux))
}

// setupGate：还没安装时，除了安装向导和健康检查，其它页面一律跳到 /setup。
func (s *server) setupGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.installed.Load() {
			next.ServeHTTP(w, r)
			return
		}
		p := r.URL.Path
		if strings.HasPrefix(p, "/web/") || p == "/healthz" || p == "/setup" || strings.HasPrefix(p, "/setup/") || p == "/favicon.ico" {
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
	b := randomBytes(8)
	return "EP" + time.Now().In(cstZone).Format("20060102150405") + strings.ToUpper(hex.EncodeToString(b))
}

// createEpayOrder 是 submit.php / mapi.php 共用的下单逻辑：验签 → 算钱 → 落库。
func (s *server) createEpayOrder(params map[string]string) (order, merchant, error) {
	pid := params["pid"]
	m, err := s.store.merchant(pid)
	if err != nil || m.Status != 1 || m.Key == "" {
		return order{}, merchant{}, fmt.Errorf("商户不存在或已停用")
	}
	for k, v := range params {
		if !utf8.ValidString(k) || !utf8.ValidString(v) {
			return order{}, m, fmt.Errorf("请求编码必须为 UTF-8")
		}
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
		if e != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
			return order{}, m, fmt.Errorf("%s 不合法", kv[0])
		}
		if _, e := url.ParseQuery(u.RawQuery); e != nil {
			return order{}, m, fmt.Errorf("%s 参数格式错误", kv[0])
		}
	}

	typ := params["type"]
	if typ == "" {
		typ = "alipay"
	}
	// 商户重试必须与原请求一致，即使其间改了费率也沿用原快照。
	existing := func() (order, merchant, error) {
		old, e := s.store.order(pid, outTradeNo)
		if e != nil {
			return order{}, m, e
		}
		if old.Money != money || old.Type != typ || old.Name != name || old.NotifyURL != params["notify_url"] || old.ReturnURL != params["return_url"] || old.Param != params["param"] {
			return order{}, m, fmt.Errorf("相同订单号的下单参数不一致")
		}
		return old, m, nil
	}
	if old, _, e := existing(); e != errNotFound {
		return old, m, e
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
	if payAmount > maxAmount {
		return order{}, m, fmt.Errorf("金额超出范围")
	}
	if payAmount < 500 {
		return order{}, m, fmt.Errorf("爱发电自选金额最低 5 元，当前实付 ¥%s", formatYuan(payAmount))
	}

	o := order{
		OutTradeNo:  outTradeNo,
		TradeNo:     newTradeNo(),
		PID:         pid,
		Type:        typ,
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
	o.PaymentRef = o.TradeNo
	if o.RemarkNeed {
		shop := m.Name
		if shop == "" {
			shop = m.PID
		}
		o.RemarkExpect = remarkText(m.RemarkTemplate, o, shop)
	}
	if err = s.store.createOrder(o); err != nil {
		if err == errExists {
			return existing()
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
	if err := s.store.addWebhookEvent(webhookEvent{
		ID: newID(), Raw: string(raw), Remote: remote,
		Result: fmt.Sprintf("ec=%d %s", ec, em), CreatedAt: time.Now().Unix(),
	}); err != nil {
		slog.Error("原始回调正文保存失败，该次回调无法重放", "error", err)
		s.recordEvent("error", "原始回调正文保存失败："+err.Error())
	}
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
		if a.Status != 2 {
			s.logCallback("webhook", "订单未完成", fmt.Sprintf("status=%d", a.Status), trade, remote)
			return 200, ""
		}
		if err = s.markPaid(a); err != nil {
			s.logCallback("webhook", "入账被拒", err.Error(), trade, remote)
			slog.Warn("订单入账被拒", "trade", trade, "error", err)
			return 400, "payment does not match order"
		}
	}
	if !matched {
		s.logCallback("webhook", "查单没找到该订单", fmt.Sprintf("爱发电对 out_trade_no=%s 返回 %d 条，都不匹配", trade, len(list)), trade, remote)
		return 500, "order verification pending"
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
	if strings.TrimSpace(a.TradeNo) == "" || len(a.TradeNo) > 128 {
		return errors.New("爱发电交易号无效")
	}
	o, err := s.store.orderByPaymentRef(a.CustomOrderID)
	if err != nil {
		e := fmt.Errorf("找不到对应订单: %w", err)
		s.noteSuspect(a, e.Error(), "付款引用无法唯一匹配")
		return e
	}
	if o.Paid {
		if o.AfdianTradeNo != a.TradeNo {
			s.noteSuspect(a, errAlreadyPaid.Error(), "重复付款")
			return errAlreadyPaid
		}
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
	err = s.creditOrder(o, a.TradeNo, "", false)
	if errors.Is(err, errAlreadyPaid) {
		s.noteSuspect(a, err.Error(), "重复付款")
	}
	return err
}

// creditOrder 是入账的唯一实现：自动回调、对账补单、人工认领都走它。
// 真正的写入在 store.creditOrderTx 的单个事务里完成，避免并发重复入账。
func (s *server) creditOrder(o order, afdianTradeNo, claimID string, override bool) error {
	now := time.Now().Unix()
	avail := dNAt(now, s.store.settings().settleDays())
	credited, err := s.store.creditOrderTx(o, afdianTradeNo, now, avail, claimID, override)
	if err != nil {
		if claimID != "" {
			s.recordEvent("error", "认领失败 "+o.TradeNo+"："+err.Error())
			return err
		}
		slog.Error("订单入账失败", "out_trade_no", o.OutTradeNo, "error", err)
		s.alert("入账失败", "订单 "+o.OutTradeNo+"："+err.Error())
		return err
	}
	if !credited {
		return nil // 已被别的路径入账，幂等
	}
	slog.Info("订单已支付", "pid", o.PID, "out_trade_no", o.OutTradeNo, "pay_amount", formatYuan(o.PayAmount))
	return nil
}

// noteSuspect 把对不上号的付款单独记一笔，后台「疑似订单」页可人工认领或忽略。
func (s *server) noteSuspect(a afdianOrder, reason, source string) {
	pid, expect := "", ""
	if o, err := s.store.orderByPaymentRef(a.CustomOrderID); err == nil {
		pid, expect = o.PID, formatYuan(o.PayAmount)
	}
	if err := s.store.addSuspect(suspectCase{
		ID: newID(), AfdianTradeNo: a.TradeNo, OutTradeNo: a.CustomOrderID,
		PID: pid, Reason: source + "：" + reason, Expect: expect,
		Got: a.TotalAmount, Remark: prefix(a.Remark, 200),
		Status: "pending", CreatedAt: time.Now().Unix(),
	}); err != nil {
		slog.Error("疑似订单登记失败", "trade", a.TradeNo, "error", err)
		s.recordEvent("error", "疑似订单登记失败（"+a.TradeNo+"）："+err.Error())
	}
	s.logCallback("suspect", "登记疑似订单", source+"："+reason, a.TradeNo, "")
}

// 只接受唯一的平台单号。事务内再次检查疑似记录、实收和交易归属。
func (s *server) claimSuspect(id, trade string, override bool) error {
	c, err := s.store.suspect(id)
	if err != nil || c.Status != "pending" {
		return errors.New("疑似订单不存在或已处理")
	}
	o, err := s.store.orderByTradeNo(strings.TrimSpace(trade))
	if err != nil {
		return errors.New("平台单号不存在或不唯一")
	}
	if err = s.creditOrder(o, c.AfdianTradeNo, id, override); err != nil {
		return err
	}
	s.logCallback("diagnose", "人工认领入账完成", fmt.Sprintf("疑似订单 %s 认领到 %s，实收 %s，应付 %s", id, o.TradeNo, c.Got, formatYuan(o.PayAmount)), c.AfdianTradeNo, "")
	return nil
}
