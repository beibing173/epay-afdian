package main

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"time"
)

// ---------- submit.php：页面收银台 ----------

func (s *server) handleSubmit(w http.ResponseWriter, r *http.Request) {
	params := epayParams(r)
	o, _, err := s.createEpayOrder(params)
	if err != nil {
		slog.Warn("submit.php 下单失败", "error", err)
		renderError(w, err.Error())
		return
	}
	renderCashier(w, s, o)
}

// ---------- mapi.php：API 下单 ----------

func (s *server) handleMapi(w http.ResponseWriter, r *http.Request) {
	params := epayParams(r)
	o, _, err := s.createEpayOrder(params)
	if err != nil {
		respondJSON(w, map[string]any{"code": -1, "msg": err.Error()})
		return
	}
	// 只给 payurl、不给 qrcode：ACG-Faka 的易支付插件在 qrcode 非空且通道有本地
	// 收银台模板时，会把这个网址渲染成二维码让买家扫码；只返回 payurl 才会走
	// TYPE_REDIRECT 由浏览器自动跳转。
	payurl := s.cashierURL(o)
	if s.store.settings().DirectJump {
		// 跳过金额确认页，直接 302 到爱发电付款页
		payurl = s.getConfig().SiteURL + "/pay/go?order_no=" + url.QueryEscape(o.TradeNo)
	}
	respondJSON(w, map[string]any{
		"code": 1, "msg": "success",
		"trade_no": o.TradeNo, "out_trade_no": o.OutTradeNo,
		"payurl": payurl, "urlscheme": "",
		"money": formatYuan(o.Money), "realmoney": formatYuan(o.PayAmount),
	})
}

// ---------- api.php：查单 / 商户信息 / 退款 ----------

func (s *server) handleAPI(w http.ResponseWriter, r *http.Request) {
	params := epayParams(r)
	pid, key := params["pid"], params["key"]
	m, err := s.store.merchant(pid)
	if err != nil || m.Status != 1 || key != m.Key {
		respondJSON(w, map[string]any{"code": -1, "msg": "商户校验失败"})
		return
	}
	switch params["act"] {
	case "order":
		s.apiOrder(w, params, m)
	case "query":
		s.apiQuery(w, m)
	case "refund":
		s.apiRefund(w, params, m)
	default:
		respondJSON(w, map[string]any{"code": -1, "msg": "不支持的操作"})
	}
}

func (s *server) apiOrder(w http.ResponseWriter, p map[string]string, m merchant) {
	var o order
	var err error
	if p["trade_no"] != "" {
		o, err = s.store.orderByTradeNo(p["trade_no"])
	} else if p["out_trade_no"] != "" {
		o, err = s.store.order(m.PID, p["out_trade_no"])
	} else {
		respondJSON(w, map[string]any{"code": -1, "msg": "请传 trade_no 或 out_trade_no"})
		return
	}
	if err != nil || o.PID != m.PID {
		respondJSON(w, map[string]any{"code": -1, "msg": "订单不存在"})
		return
	}
	status := 0
	if o.Paid {
		status = 1
	}
	respondJSON(w, map[string]any{
		"code": 1, "msg": "查询成功",
		"trade_no": o.TradeNo, "out_trade_no": o.OutTradeNo,
		"pid": o.PID, "type": o.Type, "name": o.Name,
		"money": formatYuan(o.Money), "status": status,
		"addtime": time.Unix(o.CreatedAt, 0).Format("2006-01-02 15:04:05"),
		"endtime": func() string {
			if o.PaidAt > 0 {
				return time.Unix(o.PaidAt, 0).Format("2006-01-02 15:04:05")
			}
			return ""
		}(),
		"param": o.Param,
	})
}

func (s *server) apiQuery(w http.ResponseWriter, m merchant) {
	balance, err := s.store.balanceOf(m.PID)
	if err != nil {
		respondJSON(w, map[string]any{"code": -1, "msg": "查询余额失败"})
		return
	}
	available, _ := s.store.availableForWithdraw(m.PID, time.Now().Unix())
	respondJSON(w, map[string]any{
		"code": 1, "msg": "查询成功",
		"pid": m.PID, "name": m.Name,
		"balance": formatYuan(balance), "available": formatYuan(available),
		"fee_rate": m.effectiveRate(s.store.settings().GlobalFeeRate),
		"fee_mode": m.mode(),
	})
}

func (s *server) apiRefund(w http.ResponseWriter, p map[string]string, m merchant) {
	var o order
	var err error
	if p["trade_no"] != "" {
		o, err = s.store.orderByTradeNo(p["trade_no"])
	} else {
		o, err = s.store.order(m.PID, p["out_trade_no"])
	}
	money := o.Money
	if err == nil && p["money"] != "" {
		if v, e := parseCents(p["money"]); e == nil {
			money = v
		}
	}
	_ = s.store.addRefundCase(refundCase{
		ID: newID(), PID: m.PID, TradeNo: p["trade_no"], Money: money,
		Reason: p["reason"], Status: "pending", CreatedAt: time.Now().Unix(),
	})
	respondJSON(w, map[string]any{"code": -1, "msg": "该渠道不支持在线退款，已登记由管理员人工处理"})
}

// ---------- 收银台 / 支付跳转 / 状态 / 同步返回 ----------

func (s *server) cashierOrder(w http.ResponseWriter, r *http.Request) (order, bool) {
	no := r.URL.Query().Get("order_no")
	if no == "" {
		renderError(w, "缺少订单号")
		return order{}, false
	}
	o, err := s.store.orderByTradeNo(no)
	if err != nil {
		renderError(w, "订单不存在")
		return order{}, false
	}
	return o, true
}

func (s *server) handleCashier(w http.ResponseWriter, r *http.Request) {
	o, ok := s.cashierOrder(w, r)
	if ok {
		renderCashier(w, s, o)
	}
}

func (s *server) handlePayGo(w http.ResponseWriter, r *http.Request) {
	o, ok := s.cashierOrder(w, r)
	if !ok {
		return
	}
	http.Redirect(w, r, s.afdianClient().checkout(o), http.StatusFound)
}

func (s *server) handlePayStatus(w http.ResponseWriter, r *http.Request) {
	o, ok := s.cashierOrder(w, r)
	if !ok {
		return
	}
	respondJSON(w, map[string]any{
		"paid":       o.Paid,
		"return_url": s.getConfig().SiteURL + "/pay/return?order_no=" + url.QueryEscape(o.TradeNo),
	})
}

func (s *server) handlePayReturn(w http.ResponseWriter, r *http.Request) {
	o, ok := s.cashierOrder(w, r)
	if !ok {
		return
	}
	if !o.Paid {
		renderWaiting(w, o)
		return
	}
	m, err := s.store.merchant(o.PID)
	if err != nil {
		renderError(w, "商户不存在")
		return
	}
	target, err := signedURL(o.ReturnURL, map[string]string{
		"pid": o.PID, "trade_no": o.TradeNo, "out_trade_no": o.OutTradeNo,
		"type": o.Type, "name": o.Name, "money": formatYuan(o.Money),
		"trade_status": "TRADE_SUCCESS", "param": o.Param,
	}, m.Key)
	if err != nil {
		renderError(w, fmt.Sprintf("同步返回地址不合法: %v", err))
		return
	}
	http.Redirect(w, r, target, http.StatusFound)
}
