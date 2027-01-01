package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

type config struct {
	SiteURL      string
	AfdianUserID string
	AfdianToken  string
	Port         string
	DBPath       string
	AdminPass    string
	GlobalRate   string
}

func loadConfig() (config, error) {
	c := config{
		SiteURL:      strings.TrimRight(os.Getenv("SITE_URL"), "/"),
		AfdianUserID: os.Getenv("AFDIAN_USER_ID"),
		AfdianToken:  os.Getenv("AFDIAN_TOKEN"),
		Port:         envDefault("PORT", "5000"),
		DBPath:       envDefault("DB_PATH", "data/epay.db"),
		AdminPass:    os.Getenv("ADMIN_PASSWORD"),
		GlobalRate:   envDefault("GLOBAL_FEE_RATE", "6"),
	}
	for _, kv := range [][2]string{
		{"SITE_URL", c.SiteURL},
		{"AFDIAN_USER_ID", c.AfdianUserID},
		{"AFDIAN_TOKEN", c.AfdianToken},
		{"ADMIN_PASSWORD", c.AdminPass},
	} {
		if kv[1] == "" {
			return c, fmt.Errorf("缺少必填环境变量 %s", kv[0])
		}
	}
	if !strings.HasPrefix(c.SiteURL, "http://") && !strings.HasPrefix(c.SiteURL, "https://") {
		return c, fmt.Errorf("SITE_URL 必须以 http:// 或 https:// 开头")
	}
	if _, err := strconv.Atoi(c.Port); err != nil {
		return c, fmt.Errorf("PORT 不是数字")
	}
	if _, err := parseRate(c.GlobalRate); err != nil {
		return c, fmt.Errorf("GLOBAL_FEE_RATE 不合法: %w", err)
	}
	return c, nil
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
	return whole*100 + f, nil
}

// feeOf 按万分比计算手续费（四舍五入到分）。
func feeOf(money int64, rate10000 int64) int64 {
	return (money*rate10000 + 5000) / 10000
}

func formatYuan(cents int64) string {
	sign := ""
	if cents < 0 {
		sign = "-"
		cents = -cents
	}
	return fmt.Sprintf("%s%d.%02d", sign, cents/100, cents%100)
}
