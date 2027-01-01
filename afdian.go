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
	http                   *http.Client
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

// ping 调爱发电 /api/open/ping 检查 user_id + token 签名是否配置正确。
func (a *afdianClient) ping(ctx context.Context) (string, error) {
	p := "{}"
	ts := time.Now().Unix()
	sum := md5.Sum([]byte(a.token + "params" + p + "ts" + strconv.FormatInt(ts, 10) + "user_id" + a.userID))
	body, _ := json.Marshal(map[string]any{
		"user_id": a.userID, "params": p, "ts": ts, "sign": hex.EncodeToString(sum[:]),
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/api/open/ping", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var result struct {
		EC   int    `json:"ec"`
		EM   string `json:"em"`
		Data struct {
			Debug struct {
				KVString string `json:"kv_string"`
			} `json:"debug"`
		} `json:"data"`
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&result); err != nil {
		return "", err
	}
	if result.EC == 200 {
		return "签名校验通过（ec=200 " + result.EM + "）", nil
	}
	hint := result.Data.Debug.KVString
	if hint != "" {
		hint = "，服务端期望的拼接串：" + hint
	}
	return fmt.Sprintf("爱发电返回 ec=%d %s%s", result.EC, result.EM, hint), fmt.Errorf("ping 未通过")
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

// checkout 生成爱发电「自选金额发电」链接；custom_order_id 即商户订单号。
func (a *afdianClient) checkout(o order) string {
	q := url.Values{
		"user_id":         {a.userID},
		"custom_order_id": {o.OutTradeNo},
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
	return strconv.ParseInt(digits, 10, 64)
}
