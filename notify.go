package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
)

// notifyDue 把已支付订单按易支付格式通知商户，失败按间隔重试。
func (s *server) notifyDue(ctx context.Context) {
	if !s.notifying.CompareAndSwap(false, true) {
		return
	}
	defer s.notifying.Store(false)
	orders, err := s.store.dueOrders(time.Now().Unix())
	if err != nil {
		slog.Error("读取通知队列失败", "error", err)
		return
	}
	if len(orders) == 0 {
		return
	}
	jobs := make(chan order)
	var wg sync.WaitGroup
	for i := 0; i < min(4, len(orders)); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for o := range jobs {
				if ctx.Err() != nil {
					return
				}
				state, message := s.notify(ctx, o)
				if ctx.Err() != nil && state != "done" {
					return
				}
				if err := s.store.finishNotify(o, state, message); err != nil {
					s.alert("保存通知状态失败", o.TradeNo+"："+err.Error())
				}
				if state != "done" {
					slog.Warn("商户通知未完成", "trade_no", o.TradeNo, "state", state)
				}
			}
		}()
	}
	defer wg.Wait()
	defer close(jobs)
	for _, o := range orders {
		select {
		case jobs <- o:
		case <-ctx.Done():
			return
		}
	}
}

func backoff(tries int) int64 {
	switch {
	case tries < 2:
		return 30
	case tries < 5:
		return 120
	case tries < 9:
		return 600
	default:
		return 3600
	}
}

func (s *server) notify(ctx context.Context, o order) (string, string) {
	m, err := s.store.merchant(o.PID)
	if err != nil {
		return "stopped", "商户不存在"
	}
	params := map[string]string{
		"pid": o.PID, "trade_no": o.TradeNo, "out_trade_no": o.OutTradeNo,
		"type": o.Type, "name": o.Name, "money": formatYuan(o.Money), // 通知按原订单金额
		"trade_status": "TRADE_SUCCESS", "param": o.Param,
		"addtime": fmtTime(o.CreatedAt, "2006-01-02 15:04:05"),
		"endtime": fmtTime(o.PaidAt, "2006-01-02 15:04:05"),
	}
	target, err := signedURL(o.NotifyURL, params, m.Key)
	if err != nil {
		return "stopped", "通知地址不合法: " + err.Error()
	}
	c, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(c, http.MethodGet, target, nil)
	if err != nil {
		return "stopped", "构造通知请求失败"
	}
	resp, err := s.notifyClient().Do(req)
	if err != nil {
		return "pending", fmt.Sprintf("通知请求失败（%T），请检查地址、网络与证书", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, (4<<10)+1))
	if err != nil || len(body) > 4<<10 {
		return "pending", "响应读取失败或超过 4 KB"
	}
	text := strings.TrimSpace(string(body))
	if resp.StatusCode == http.StatusOK && strings.EqualFold(text, "success") {
		return "done", "success"
	}
	return "pending", "HTTP " + resp.Status + " / " + text
}

// 每轮先看最新一页，再从持久化的页码继续。限制单轮开销，不永久跳过深页。
func (s *server) reconcile(ctx context.Context) {
	if !s.reconciling.CompareAndSwap(false, true) {
		return
	}
	defer s.reconciling.Store(false)
	pending, err := s.store.pendingRefs()
	if err != nil {
		s.alert("读取待对账订单失败", err.Error())
		return
	}
	if len(pending) == 0 {
		return
	}
	start := int(s.store.metaTime("reconcile_page"))
	page := 1
	for count := 0; count < 20; count++ {
		if count > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
		list, total, err := s.afdianClient().query(ctx, map[string]int{"page": page})
		if err != nil {
			s.logCallback("reconcile", "对账查单失败", fmt.Sprintf("第 %d 页：%v", page, err), "", "")
			if s.reconcileFails.Add(1) == 3 {
				s.alert("对账连续失败", "爱发电查单连续 3 轮报错："+err.Error())
			}
			return
		}
		for _, a := range list {
			if ctx.Err() != nil {
				return
			}
			if a.Status != 2 || !pending[a.CustomOrderID] {
				continue
			}
			if err := s.markPaid(a); err != nil {
				s.logCallback("reconcile", "对账入账被拒", fmt.Sprintf("订单 %s：%v", a.CustomOrderID, err), a.TradeNo, "")
			} else {
				s.logCallback("reconcile", "对账已处理", "订单 "+a.CustomOrderID, a.TradeNo, "")
				delete(pending, a.CustomOrderID)
			}
		}
		next := page + 1
		if page == 1 && start > 2 && start <= total {
			next = start
		}
		if page >= total || len(pending) == 0 {
			next = 1
		}
		s.store.setMetaTime("reconcile_page", int64(next))
		if next == 1 {
			break
		}
		page = next
	}
	s.reconcileFails.Store(0)
}
