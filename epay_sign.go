package main

import (
	"crypto/hmac"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

// epayParams 按彩虹易支付约定取参数：POST 取表单，GET 取查询串。
func epayParams(r *http.Request) map[string]string {
	out := map[string]string{}
	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		for k, v := range r.PostForm {
			if len(v) > 0 {
				out[k] = v[0]
			}
		}
	} else {
		for k, v := range r.URL.Query() {
			if len(v) > 0 {
				out[k] = v[0]
			}
		}
	}
	return out
}

// preSign 按 key 字典序拼 k=v&，去掉 sign / sign_type 和空值。
func preSign(params map[string]string) string {
	keys := make([]string, 0, len(params))
	for k := range params {
		if k == "sign" || k == "sign_type" || params[k] == "" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(params[k])
		b.WriteByte('&')
	}
	return strings.TrimSuffix(b.String(), "&")
}

func epaySign(params map[string]string, key string) string {
	sum := md5.Sum([]byte(preSign(params) + key))
	return hex.EncodeToString(sum[:])
}

func verifyEpaySign(params map[string]string, key, sign string) bool {
	if sign == "" || !hmac.Equal([]byte(strings.ToLower(sign)), []byte(epaySign(params, key))) {
		return false
	}
	return true
}

// signedURL 生成带签名的完整 URL（用于异步通知、同步返回）。
func signedURL(target string, params map[string]string, key string) (string, error) {
	u, err := url.Parse(target)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("回调地址不合法")
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return "", fmt.Errorf("回调地址参数格式错误")
	}
	for k, v := range params {
		q.Set(k, v)
	}
	signBase := map[string]string{}
	for k, v := range q {
		if len(v) > 0 {
			signBase[k] = v[0]
		}
	}
	q.Set("sign", epaySign(signBase, key))
	q.Set("sign_type", "MD5")
	u.RawQuery = q.Encode()
	return u.String(), nil
}
