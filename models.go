package main

// 金额统一用「分」(int64) 存储，避免浮点误差。
// money      = 商户传入的订单金额
// feeAmount  = 手续费
// payAmount  = 用户在爱发电实际支付的金额 = custom_price

const (
	feeModeUser     = "user"     // 用户承担：加价到用户实付
	feeModeMerchant = "merchant" // 商户承担：从商户结算里扣
)

type merchant struct {
	PID            string `json:"pid"`
	Key            string `json:"key"`
	Name           string `json:"name"`
	FeeRate        string `json:"fee_rate"` // 空 = 跟随全局默认费率
	FeeMode        string `json:"fee_mode"` // user / merchant
	RemarkRequired bool   `json:"remark_required"`
	Status         int    `json:"status"` // 1 启用 0 停用
	CreatedAt      int64  `json:"created_at"`
}

type order struct {
	OutTradeNo    string `json:"out_trade_no"`    // 易支付商户订单号，同时作为爱发电 custom_order_id
	TradeNo       string `json:"trade_no"`        // 本平台订单号
	AfdianTradeNo string `json:"afdian_trade_no"` // 爱发电订单号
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

type ledger struct {
	ID          string `json:"id"`
	PID         string `json:"pid"`
	OrderNo     string `json:"order_no"`
	Kind        string `json:"kind"`   // order / fee / withdraw
	Amount      int64  `json:"amount"` // 正为入账，负为扣减
	Note        string `json:"note"`
	CreatedAt   int64  `json:"created_at"`
	AvailableAt int64  `json:"available_at"` // D+1 后才可提现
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

type refundCase struct {
	ID        string `json:"id"`
	PID       string `json:"pid"`
	TradeNo   string `json:"trade_no"`
	Money     int64  `json:"money"`
	Reason    string `json:"reason"`
	Status    string `json:"status"` // pending / done
	CreatedAt int64  `json:"created_at"`
}

type notifyLog struct {
	ID        string `json:"id"`
	OrderNo   string `json:"order_no"`
	URL       string `json:"url"`
	Result    string `json:"result"`
	CreatedAt int64  `json:"created_at"`
}

type settings struct {
	GlobalFeeRate string `json:"global_fee_rate"` // 默认 6
	DirectJump    bool   `json:"direct_jump"`     // mapi 下单后直接跳爱发电，不显示确认页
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
