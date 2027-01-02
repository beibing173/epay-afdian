package main

import (
	"strings"
	"time"
)

// 金额统一用「分」(int64) 存储，避免浮点误差。
// money      = 商户传入的订单金额
// feeAmount  = 手续费
// payAmount  = 用户在爱发电实际支付的金额 = custom_price

const (
	feeModeUser     = "user"     // 用户承担：加价到用户实付
	feeModeMerchant = "merchant" // 商户承担：从商户结算里扣

	maxSettleDays = 3650 // D+N 的结算天数上限
	// 商户不填备注模板时用的默认值，含 {out_trade_no} 以兼容原来的备注确认校验
	defaultRemarkTemplate = "订单编号∶{out_trade_no}（请勿更改该备注，否则支付不到账）"
)

type merchant struct {
	PID            string `json:"pid"`
	Key            string `json:"key"`
	Name           string `json:"name"`
	FeeRate        string `json:"fee_rate"` // 空 = 跟随全局默认费率
	FeeMode        string `json:"fee_mode"` // user / merchant
	RemarkRequired bool   `json:"remark_required"`
	RemarkTemplate string `json:"remark_template"` // 自定义备注模板，留空用默认
	Status         int    `json:"status"`          // 1 启用 0 停用
	CreatedAt      int64  `json:"created_at"`
}

type order struct {
	PaymentRef    string `json:"payment_ref,omitempty"` // 新订单用平台单号，旧订单留空
	Received      int64  `json:"received,omitempty"`    // 人工认领时实际收到的金额
	OutTradeNo    string `json:"out_trade_no"`          // 易支付商户订单号，仅在商户内唯一
	TradeNo       string `json:"trade_no"`              // 本平台订单号
	AfdianTradeNo string `json:"afdian_trade_no"`       // 爱发电订单号
	PID           string `json:"pid"`
	Type          string `json:"type"` // alipay / wxpay ...(不参与渠道选择)
	Name          string `json:"name"`
	Money         int64  `json:"money"`
	FeeAmount     int64  `json:"fee_amount"`
	PayAmount     int64  `json:"pay_amount"`
	FeeMode       string `json:"fee_mode"`
	FeeRate       string `json:"fee_rate"`
	RemarkNeed    bool   `json:"remark_need"`
	RemarkExpect  string `json:"remark_expect"`
	NotifyURL     string `json:"notify_url"`
	ReturnURL     string `json:"return_url"`
	Param         string `json:"param"`
	ClientIP      string `json:"client_ip"`
	Status        string `json:"status"` // unpaid / paid
	Paid          bool   `json:"paid"`
	NotifyState   string `json:"notify_state"` // pending / done
	NextNotify    int64  `json:"next_notify"`
	NotifyTries   int    `json:"notify_tries"`
	CreatedAt     int64  `json:"created_at"`
	PaidAt        int64  `json:"paid_at"`
}

func (o order) paymentRef() string {
	if o.PaymentRef != "" {
		return o.PaymentRef
	}
	return o.OutTradeNo
}

func (o order) received() int64 {
	if o.Received > 0 {
		return o.Received
	}
	return o.PayAmount
}

type ledger struct {
	ID          string `json:"id"`
	PID         string `json:"pid"`
	OrderNo     string `json:"order_no"`
	Kind        string `json:"kind"`   // order / fee / withdraw
	Amount      int64  `json:"amount"` // 正为入账，负为扣减
	Note        string `json:"note"`
	CreatedAt   int64  `json:"created_at"`
	AvailableAt int64  `json:"available_at"` // D+N 后才可提现
}

type withdrawal struct {
	ID         string `json:"id"`
	PID        string `json:"pid"`
	Amount     int64  `json:"amount"`
	PayMethod  string `json:"pay_method"`
	PayAccount string `json:"pay_account"`
	Note       string `json:"note"`
	Status     string `json:"status"` // pending / paid / rejected
	CreatedAt  int64  `json:"created_at"`
	HandledAt  int64  `json:"handled_at"`
}

type notifyLog struct {
	PID       string `json:"pid,omitempty"`
	TradeNo   string `json:"trade_no,omitempty"`
	ID        string `json:"id"`
	OrderNo   string `json:"order_no"`
	URL       string `json:"url"`
	Result    string `json:"result"`
	CreatedAt int64  `json:"created_at"`
}

const (
	maxReconcileMinutes = 120
	maxBackupHours      = 168
	maxBackupKeep       = 50
)

type settings struct {
	GlobalFeeRate  string `json:"global_fee_rate"` // 默认 6
	SettleDays     int    `json:"settle_days"`     // D+N，1~3650，默认 1
	DirectJump     bool   `json:"direct_jump"`     // mapi 下单后直接跳爱发电，不显示确认页
	ReconcileMin   int    `json:"reconcile_min"`   // 自动对账间隔（分钟），1~120，默认 5
	AfdianFeeRate  string `json:"afdian_fee_rate"` // 预估爱发电抽成（%），仅用于记账展示，默认 6
	BackupHours    int    `json:"backup_hours"`    // 自动备份间隔（小时），1~168，默认 6；0 关闭
	BackupKeep     int    `json:"backup_keep"`     // 备份保留份数，1~50，默认 7
	AlertWebhook   string `json:"alert_webhook"`   // 启动/异常时 POST 告警的地址，留空关闭
	Announcement   string `json:"announcement"`    // 页面底部公告，纯文本
	AnnouncementOn bool   `json:"announcement_on"` // 是否显示公告
}

func (st settings) settleDays() int {
	if st.SettleDays < 1 || st.SettleDays > maxSettleDays {
		return 1
	}
	return st.SettleDays
}

func (st settings) reconcileMinutes() int {
	if st.ReconcileMin < 1 || st.ReconcileMin > maxReconcileMinutes {
		return 5
	}
	return st.ReconcileMin
}

// afdianRate 返回预估抽成的万分比；填错就退回 6%，绝不影响实际收款。
func (st settings) afdianRate() int64 {
	r, err := parseRate(st.AfdianFeeRate)
	if err != nil {
		return 600
	}
	return r
}

func (st settings) backupInterval() time.Duration {
	h := st.BackupHours
	if h < 1 || h > maxBackupHours {
		h = 6
	}
	return time.Duration(h) * time.Hour
}

func (st settings) backupKeep() int {
	if st.BackupKeep < 1 || st.BackupKeep > maxBackupKeep {
		return 7
	}
	return st.BackupKeep
}

// normalizeRemarkTemplate 收敛商户填的模板，避免超长内容撑爆收银台和爱发电备注。
func normalizeRemarkTemplate(template string) string {
	t := strings.TrimSpace(template)
	if r := []rune(t); len(r) > 200 {
		t = string(r[:200])
	}
	return t
}

// remarkText 按商户自定义模板渲染「买家要填进爱发电订单备注」的那行字。
// 支持 {out_trade_no} {trade_no} {money} {pay_amount} {shop} 变量。
func remarkText(template string, o order, shop string) string {
	t := normalizeRemarkTemplate(template)
	if t == "" {
		t = defaultRemarkTemplate
	}
	return strings.NewReplacer(
		"{out_trade_no}", o.OutTradeNo,
		"{trade_no}", o.TradeNo,
		"{money}", formatYuan(o.Money),
		"{pay_amount}", formatYuan(o.PayAmount),
		"{shop}", shop,
	).Replace(t)
}

// remarkMatches 备注确认：保留「包含订单号」的宽松匹配（默认模板本来就有订单号），
// 商户自定义模板时，remark 里出现渲染后的整段文案也算通过，避免自定义内容造成漏单。
func remarkMatches(o order, remark string) bool {
	if strings.Contains(remark, o.OutTradeNo) {
		return true
	}
	return o.RemarkExpect != "" && strings.Contains(remark, o.RemarkExpect)
}

func (m merchant) effectiveRate(global string) string {
	if m.FeeRate != "" {
		return m.FeeRate
	}
	return global
}

func (m merchant) mode() string {
	if m.FeeMode == feeModeMerchant {
		return feeModeMerchant
	}
	return feeModeUser
}

// callbackLog 记录每一次爱发电 Webhook 与对账动作，用于回答「到底有没有回调、卡在哪一步」。
type callbackLog struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"` // webhook / reconcile / diagnose
	Result    string `json:"result"`
	Detail    string `json:"detail"`
	TradeNo   string `json:"trade_no"`
	Remote    string `json:"remote"`
	CreatedAt int64  `json:"created_at"`
}

// suspectCase：金额、备注、订单号等条件对不上的付款，单独列出来等人认领，
// 不再只是往日志里写一行然后被忽略。
type suspectCase struct {
	ClaimedTradeNo string `json:"claimed_trade_no,omitempty"`
	ID             string `json:"id"`
	AfdianTradeNo  string `json:"afdian_trade_no"`
	OutTradeNo     string `json:"out_trade_no"`
	PID            string `json:"pid"`
	Reason         string `json:"reason"`
	Expect         string `json:"expect"`
	Got            string `json:"got"`
	Remark         string `json:"remark"`
	Status         string `json:"status"` // pending / claimed / ignored
	CreatedAt      int64  `json:"created_at"`
	HandledAt      int64  `json:"handled_at"`
}

// webhookEvent 存完整的原始回调正文，便于后台一键重放。
type webhookEvent struct {
	ID        string `json:"id"`
	Raw       string `json:"raw"`
	Result    string `json:"result"`
	Remote    string `json:"remote"`
	CreatedAt int64  `json:"created_at"`
}

// runtimeEvent 记录启动、备份失败、告警等运行事件，容器重启后仍可回看。
type runtimeEvent struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"` // boot / backup / alert / error
	Detail    string `json:"detail"`
	CreatedAt int64  `json:"created_at"`
}
