package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// notifyDue 把已支付订单按易支付格式通知商户，失败按间隔重试。
func (s *server) notifyDue(ctx context.Context) {
	orders, err := s.store.orders()
	if err != nil {
		slog.Error("读取订单失败", "error", err)
		return
	}
	for _, o := range orders {
		if ctx.Err() != nil {
			return
		}
		if !o.Paid || o.NotifyState != "pending" || o.NextNotify > time.Now().Unix() {
			continue
		}
		state, message := s.notify(ctx, o)
		o.NotifyState, o.NotifyTries = state, o.NotifyTries+1
		if state == "pending" {
			o.NextNotify = time.Now().Unix() + backoff(o.NotifyTries)
		}
		if err := s.store.saveOrder(o); err != nil {
			slog.Error("保存通知状态失败", "error", err)
		}
		if err := s.store.addNotifyLog(notifyLog{
			ID: newID(), OrderNo: o.OutTradeNo, URL: o.NotifyURL,
			Result: message, CreatedAt: time.Now().Unix(),
		}); err != nil {
			slog.Error("通知日志写入失败", "out_trade_no", o.OutTradeNo, "error", err)
		}
		if state != "done" {
			slog.Warn("商户通知未完成", "out_trade_no", o.OutTradeNo, "state", state, "result", message)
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
	resp, err := s.http.Do(req)
	if err != nil {
		return "pending", "通知请求失败: " + err.Error()
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	text := strings.TrimSpace(string(body))
	if resp.StatusCode == http.StatusOK && strings.EqualFold(text, "success") {
		return "done", "success"
	}
	return "pending", "HTTP " + resp.Status + " / " + text
}

// reconcile 定时用爱发电 API 全量对账，兜住漏掉的 Webhook。
func (s *server) reconcile(ctx context.Context) {
	orders, err := s.store.orders()
	if err != nil {
		return
	}
	pending := map[string]order{}
	for _, o := range orders {
		if !o.Paid {
			pending[o.OutTradeNo] = o
		}
	}
	if len(pending) == 0 {
		return
	}
	for page := 1; page <= 20; page++ {
		list, total, err := s.afdianClient().query(ctx, map[string]int{"page": page})
		if err != nil {
			s.logCallback("reconcile", "对账查单失败", fmt.Sprintf("第 %d 页：%v", page, err), "", "")
			slog.Warn("对账查单失败", "page", page, "error", err)
			if s.reconcileFails.Add(1) == 3 {
				s.alert("对账连续失败", "爱发电查单接口连续 3 次报错："+err.Error())
			}
			return
		}
		s.reconcileFails.Store(0)
		for _, a := range list {
			if ctx.Err() != nil {
				return
			}
			o, ok := pending[a.CustomOrderID]
			if !ok || a.Status != 2 {
				continue
			}
			got, e := parseCents(a.TotalAmount)
			if e != nil || got != o.PayAmount {
				s.logCallback("reconcile", "对账金额不匹配", fmt.Sprintf("订单 %s 期望 ¥%s，爱发电 ¥%s", o.OutTradeNo, formatYuan(o.PayAmount), a.TotalAmount), a.TradeNo, "")
				s.noteSuspect(a, fmt.Sprintf("期望 ¥%s，爱发电 ¥%s", formatYuan(o.PayAmount), a.TotalAmount), "对账金额不匹配")
				slog.Warn("对账金额不匹配，跳过", "order", o.OutTradeNo)
				continue
			}
			if e = s.markPaid(a); e != nil {
				s.logCallback("reconcile", "对账入账被拒", fmt.Sprintf("订单 %s：%v", o.OutTradeNo, e), a.TradeNo, "")
				slog.Warn("对账入账被拒", "order", o.OutTradeNo, "error", e)
			} else {
				s.logCallback("reconcile", "对账补单成功", "订单 "+o.OutTradeNo+" 漏掉的回调已补上", a.TradeNo, "")
				delete(pending, a.CustomOrderID)
			}
		}
		if page >= total || len(pending) == 0 {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}
