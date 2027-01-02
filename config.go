package main

import (
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// HTTPDoer 便于安装向导里用临时客户端测试连接，而不影响正在运行的正式客户端。
type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

type config struct {
	SiteURL      string
	AfdianUserID string
	AfdianToken  string
	AfdianBase   string // 爱发电 API 根地址，默认 https://ifdian.net
	Port         string
	DBPath       string
	AdminHash    string
	AdminPass    string
	GlobalRate   string
}

// installConfig 是安装向导（或环境变量预置安装）落库的配置，重启后依然生效。
type installConfig struct {
	SiteURL       string `json:"site_url"`
	AfdianUserID  string `json:"afdian_user_id"`
	AfdianToken   string `json:"afdian_token"`
	AdminPass     string `json:"admin_pass,omitempty"`
	AdminHash     string `json:"admin_hash,omitempty"`
	GlobalFeeRate string `json:"global_fee_rate"`
	InstalledAt   int64  `json:"installed_at"`
}

// baseConfig 只读取与安装无关的运行参数，绝不因为"还没配置"而退出，
// 这样一条 docker run 就能先把安装向导跑起来。
func baseConfig() (config, error) {
	c := config{
		SiteURL:      strings.TrimRight(strings.TrimSpace(os.Getenv("SITE_URL")), "/"),
		AfdianUserID: strings.TrimSpace(os.Getenv("AFDIAN_USER_ID")),
		AfdianToken:  strings.TrimSpace(os.Getenv("AFDIAN_TOKEN")),
		AdminPass:    os.Getenv("ADMIN_PASSWORD"),
		AfdianBase:   strings.TrimRight(envDefault("AFDIAN_API_BASE", "https://ifdian.net"), "/"),
		Port:         envDefault("PORT", "1457"),
		DBPath:       envDefault("DB_PATH", "data/epay.db"),
		GlobalRate:   envDefault("GLOBAL_FEE_RATE", "6"),
	}
	if port, err := strconv.Atoi(c.Port); err != nil || port < 1 || port > 65535 {
		return c, fmt.Errorf("PORT 必须在 1~65535 之间")
	}
	if !validBaseURL(c.AfdianBase) {
		return c, fmt.Errorf("AFDIAN_API_BASE 必须以 http:// 或 https:// 开头")
	}
	if _, err := parseRate(c.GlobalRate); err != nil {
		return c, fmt.Errorf("GLOBAL_FEE_RATE 不合法: %w", err)
	}
	return c, nil
}

// configFromEnv 在四项必填环境变量都给了的时候，允许跳过安装向导（无人值守部署）。
func configFromEnv(base config) (installConfig, bool) {
	if base.SiteURL == "" || base.AfdianUserID == "" || base.AfdianToken == "" || base.AdminPass == "" {
		return installConfig{}, false
	}
	return installConfig{
		SiteURL: base.SiteURL, AfdianUserID: base.AfdianUserID,
		AfdianToken: base.AfdianToken, AdminPass: base.AdminPass,
		GlobalFeeRate: base.GlobalRate,
	}, true
}

func validBaseURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && !u.ForceQuery && u.Fragment == ""
}

func validateInstall(ic installConfig) error {
	for _, kv := range [][2]string{
		{"站点地址", ic.SiteURL}, {"爱发电 user_id", ic.AfdianUserID},
		{"爱发电 API Token", ic.AfdianToken}, {"后台密码", ic.AdminPass},
	} {
		if strings.TrimSpace(kv[1]) == "" {
			return fmt.Errorf("%s 不能为空", kv[0])
		}
	}
	if !validBaseURL(ic.SiteURL) {
		return fmt.Errorf("站点地址必须以 http:// 或 https:// 开头")
	}
	if len(ic.AdminPass) < 6 {
		return fmt.Errorf("后台密码至少 6 位")
	}
	if ic.GlobalFeeRate == "" {
		ic.GlobalFeeRate = "6"
	}
	if _, err := parseRate(ic.GlobalFeeRate); err != nil {
		return fmt.Errorf("默认手续费率不合法: %w", err)
	}
	return nil
}

// apply 把落库配置与运行参数合成最终 config。
func (ic installConfig) apply(base config) config {
	c := base
	c.SiteURL = strings.TrimRight(strings.TrimSpace(ic.SiteURL), "/")
	c.AfdianUserID = strings.TrimSpace(ic.AfdianUserID)
	c.AfdianToken = strings.TrimSpace(ic.AfdianToken)
	c.AdminPass = ""
	c.AdminHash = ic.AdminHash
	if ic.GlobalFeeRate != "" {
		c.GlobalRate = ic.GlobalFeeRate
	}
	return c
}

func (c config) newAfdian(client HTTPDoer) *afdianClient {
	return &afdianClient{userID: c.AfdianUserID, token: c.AfdianToken, baseURL: c.AfdianBase, http: client}
}

func envDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// parseRate 把 "6" / "6.5" 解析成万分比整数（6% -> 600），避免浮点。
func parseRate(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" || strings.HasPrefix(s, "-") {
		return 0, fmt.Errorf("费率不能为空或负数")
	}
	for _, ch := range s {
		if ch != '.' && (ch < '0' || ch > '9') {
			return 0, fmt.Errorf("费率格式不对")
		}
	}
	parts := strings.Split(s, ".")
	if len(parts) > 2 || parts[0] == "" {
		return 0, fmt.Errorf("费率格式不对")
	}
	whole, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || whole > 100 {
		return 0, fmt.Errorf("费率须在 0~100 之间")
	}
	frac := "00"
	if len(parts) == 2 {
		if len(parts[1]) < 1 || len(parts[1]) > 2 {
			return 0, fmt.Errorf("费率最多两位小数")
		}
		frac = (parts[1] + "0")[:2]
	}
	f, err := strconv.ParseInt(frac, 10, 64)
	if err != nil {
		return 0, err
	}
	rate := whole*100 + f
	if rate > 10000 {
		return 0, fmt.Errorf("费率须在 0~100 之间")
	}
	return rate, nil
}

// 给最高 100% 的加价留出空间。手续费拆分计算，防止先乘再除溢出。
const maxAmount = math.MaxInt64 / 2

// feeOf 按万分比计算手续费（四舍五入到分）。
func feeOf(money int64, rate10000 int64) int64 {
	return money/10000*rate10000 + (money%10000*rate10000+5000)/10000
}

func formatYuan(cents int64) string {
	sign := ""
	if cents < 0 {
		sign = "-"
		cents = -cents
	}
	return fmt.Sprintf("%s%d.%02d", sign, cents/100, cents%100)
}
