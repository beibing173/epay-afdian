package main

// 本文件移植自 Cloudreve-AfdianPay（Go 版）的爱发电核心。

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type afdianOrder struct {
	UserID        string `json:"user_id"`
	PlanID        string `json:"plan_id"`
	TradeNo       string `json:"out_trade_no"`
	CustomOrderID string `json:"custom_order_id"`
	TotalAmount   string `json:"total_amount"`
	Status        int    `json:"status"`
	Remark        string `json:"remark"`
}

type afdianClient struct {
	userID, token, baseURL string
	http                   HTTPDoer
}

// query 调用爱发电开放接口 /api/open/query-order，签名规则与上游一致。
func (a *afdianClient) query(ctx context.Context, params any) ([]afdianOrder, int, error) {
	p, err := json.Marshal(params)
	if err != nil {
		return nil, 0, err
	}
	ts := time.Now().Unix()
	sum := md5.Sum([]byte(a.token + "params" + string(p) + "ts" + strconv.FormatInt(ts, 10) + "user_id" + a.userID))
	body, _ := json.Marshal(map[string]any{
		"user_id": a.userID, "params": string(p), "ts": ts, "sign": hex.EncodeToString(sum[:]),
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/api/open/query-order", bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.http.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("afdian HTTP %d", resp.StatusCode)
	}
	var result struct {
		EC   int `json:"ec"`
		Data struct {
			List      []json.RawMessage `json:"list"`
			TotalPage int               `json:"total_page"`
		} `json:"data"`
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&result); err != nil {
		return nil, 0, err
	}
	if result.EC != 200 {
		return nil, 0, fmt.Errorf("afdian error %d", result.EC)
	}
	out := make([]afdianOrder, 0, len(result.Data.List))
	for _, raw := range result.Data.List {
		var o afdianOrder
		if e := json.Unmarshal(raw, &o); e != nil {
			continue
		}
		if o.Remark == "" {
			o.Remark = extractRemark(raw)
		}
		out = append(out, o)
	}
	return out, result.Data.TotalPage, nil
}

// pingResult 把连接测试的每一步都拆开，方便安装向导给出"到底哪儿有问题"。
type pingResult struct {
	OK       bool
	Stage    string // request / network / http / decode / api / ok
	HTTPCode int
	EC       int
	EM       string
	Explain  string
	KVString string
	Raw      string
	Err      string
}

// 官方要求 params 为「非空 JSON 对象字符串」，传 "{}" 会被判 400003，
// 所以连接测试统一用 {"page":1}，与实际 query-order 的调用格式一致。
const pingParams = `{"page":1}`

// call 用同一套签名规则请求任一开放接口，并把每一步结果结构化，供诊断使用。
func (a *afdianClient) call(ctx context.Context, path, p string) pingResult {
	r := pingResult{}
	ts := time.Now().Unix()
	sum := md5.Sum([]byte(a.token + "params" + p + "ts" + strconv.FormatInt(ts, 10) + "user_id" + a.userID))
	body, _ := json.Marshal(map[string]any{
		"user_id": a.userID, "params": p, "ts": ts, "sign": hex.EncodeToString(sum[:]),
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+path, bytes.NewReader(body))
	if err != nil {
		r.Stage, r.Err = "request", err.Error()
		return r
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.http.Do(req)
	if err != nil {
		r.Stage, r.Err = "network", err.Error()
		return r
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		r.Stage, r.Err = "network", err.Error()
		return r
	}
	if len(raw) > 300 {
		r.Raw = string(raw[:300])
	} else {
		r.Raw = string(raw)
	}
	if resp.StatusCode != http.StatusOK {
		r.Stage, r.HTTPCode = "http", resp.StatusCode
		return r
	}
	var result struct {
		EC   int    `json:"ec"`
		EM   string `json:"em"`
		Data struct {
			Explain string `json:"explain"`
			Debug   struct {
				KVString string `json:"kv_string"`
			} `json:"debug"`
		} `json:"data"`
	}
	if err = json.Unmarshal(raw, &result); err != nil {
		r.Stage, r.Err = "decode", err.Error()
		return r
	}
	r.EC, r.EM, r.Explain, r.KVString = result.EC, result.EM, result.Data.Explain, result.Data.Debug.KVString
	if result.EC != 200 {
		r.Stage = "api"
		return r
	}
	r.Stage, r.OK = "ok", true
	return r
}

// ping 调 /api/open/ping 检查 user_id + token 签名是否配置正确。
func (a *afdianClient) ping(ctx context.Context) pingResult {
	return a.call(ctx, "/api/open/ping", pingParams)
}

// checkQuery 用真正跑业务的 query-order 复核凭证，避免 ping 接口自身限制造成误判。
func (a *afdianClient) checkQuery(ctx context.Context) pingResult {
	return a.call(ctx, "/api/open/query-order", pingParams)
}

// extractRemark 兼容不同版本接口里订单备注的字段名；官方文档确认字段为 remark。
func extractRemark(raw json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	for _, k := range []string{"remark", "remark_word", "custom_remark", "order_remark", "remark_text", "message", "msg"} {
		if v, ok := m[k].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

// checkout 生成爱发电「自选金额发电」链接；新单使用平台单号，保留旧订单原有引用。
func (a *afdianClient) checkout(o order) string {
	q := url.Values{
		"user_id":         {a.userID},
		"custom_order_id": {o.paymentRef()},
		"custom_price":    {formatYuan(o.PayAmount)},
		"month":           {"1"},
	}
	return "https://ifdian.net/order/create?" + q.Encode()
}

// parseCents 把 "100.00" 这样的元字符串转成分，全程不走浮点。
func parseCents(s string) (int64, error) {
	parts := strings.Split(s, ".")
	if len(parts) > 2 || parts[0] == "" {
		return 0, fmt.Errorf("invalid amount")
	}
	fraction := "00"
	if len(parts) == 2 {
		if len(parts[1]) < 1 || len(parts[1]) > 2 {
			return 0, fmt.Errorf("invalid precision")
		}
		fraction = (parts[1] + "0")[:2]
	}
	digits := parts[0] + fraction
	for _, r := range digits {
		if r < '0' || r > '9' {
			return 0, fmt.Errorf("invalid amount")
		}
	}
	amount, err := strconv.ParseInt(digits, 10, 64)
	if err != nil || amount > maxAmount {
		return 0, fmt.Errorf("amount out of range")
	}
	return amount, nil
}
