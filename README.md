# epay-afdian

**对外是彩虹易支付（PHP 版）协议，对内把收款透传到爱发电。**

一个独立部署的 Go 服务：现有按易支付接口对接的商户程序不用改一行代码，照旧传 `pid` / `key`、调 `submit.php`、收异步通知；服务端把「支付宝 / 微信」那层渠道替换为爱发电自选金额发电订单，付款完成后按易支付格式回调商户。内置多商户管理、手续费双模式、余额流水、D+1 人工提现与简易后台。

> 爱发电核心（自选金额下单、开放 API 查单、Webhook RSA 验签、通知重试、定时对账）移植自 [essesoul/Cloudreve-AfdianPay](https://github.com/essesoul/Cloudreve-AfdianPay) 的 Go 重写分支；本项目的易支付协议层、收银台、多商户与结算逻辑为独立实现。

---

## 特性

- **协议兼容**：`submit.php` / `mapi.php` / `api.php` / 异步通知 / 同步返回，MD5 参数排序签名与彩虹易支付一致。
- **大白话收银台**：付款前明确列出商品金额、手续费、实际应付，再由用户点击跳转爱发电。
- **多商户**：每个商户独立 `pid` / `key`、费率、手续费承担方式、备注确认开关、启停状态。
- **手续费双模式**：用户承担（加价到实付）或商户承担（结算时扣减），全局默认 6%，可按商户覆盖。
- **订单双重确认**：以 `custom_order_id`（即商户订单号）为主，可选开启爱发电订单备注校验。
- **可靠到账**：Webhook 只作触发器，金额与状态一律以主动查单结果为准；通知失败自动重试，另有每 5 分钟全量对账兜底。
- **轻量运维**：单文件 bbolt 数据库、单二进制、Docker Compose 一键起，附带简易管理后台。

## 工作流程

```mermaid
flowchart LR
    A[商户程序<br/>易支付协议] -->|submit.php / mapi.php<br/>MD5 签名| B[epay-afdian]
    B -->|收银台确认金额| C[用户]
    C -->|去付款| D[爱发电<br/>自选金额发电]
    D -->|POST /afdian<br/>Webhook| B
    B -->|/api/open/query-order<br/>主动查单确认| D
    B -->|GET notify_url<br/>money=原金额 + 签名| A
    A -->|纯文本 success| B
    B -->|余额流水 / 提现登记| E[管理后台]
```

## 快速开始

### Docker Compose（推荐）

```sh
git clone https://github.com/beibing173/epay-afdian.git
cd epay-afdian
cp .env.example .env
# 编辑 .env，填好下面四个必填项
docker compose up -d --build
docker compose logs -f
```

服务监听本机 `5000` 端口，需要用 Nginx / Caddy 反代到 `SITE_URL` 对应的域名。数据库位于 `./data`，**同一时间只能运行一个实例**。

### 本机运行（Go 1.21+）

Linux / macOS：

```sh
export SITE_URL=https://pay.example.com
export AFDIAN_USER_ID=你的user_id
export AFDIAN_TOKEN=你的api_token
export ADMIN_PASSWORD=自己设的后台密码
go build -trimpath -o epay-afdian . && ./epay-afdian
```

Windows PowerShell：

```powershell
$env:SITE_URL = 'https://pay.example.com'
$env:AFDIAN_USER_ID = '你的user_id'
$env:AFDIAN_TOKEN = '你的api_token'
$env:ADMIN_PASSWORD = '自己设的后台密码'
go build -o epay-afdian.exe .
.\epay-afdian.exe
```

程序本身**不读取 `.env`**，配置一律走环境变量；`.env` 仅供 `docker compose` 的 `env_file` 注入。

### 环境变量

| 变量 | 说明 | 默认值 |
| --- | --- | --- |
| `SITE_URL` | 服务对外地址，不带末尾斜杠，用于生成收银台与回调地址 | 必填 |
| `AFDIAN_USER_ID` | 爱发电开发者后台的 user_id | 必填 |
| `AFDIAN_TOKEN` | 爱发电开发者后台的 API Token | 必填 |
| `ADMIN_PASSWORD` | `/admin/` 后台登录密码 | 必填 |
| `PORT` | HTTP 监听端口 | `5000` |
| `DB_PATH` | bbolt 数据文件路径 | `data/epay.db` |
| `GLOBAL_FEE_RATE` | 全局默认手续费百分比 | `6` |

启动后访问 `https://你的域名/admin/`，用 `ADMIN_PASSWORD` 登录，第一件事建议点「**爱发电连接检查**」，它会调用 `/api/open/ping` 验证 `user_id` + `API Token` 的签名配置是否正确。

## 爱发电后台配置

1. 打开 [开发者后台](https://ifdian.net/dashboard/dev)，记下 **user_id**，在页面底部生成 **API Token**。
2. 开启**自选金额发电**，否则 `custom_price` 不生效。金额下限 5 元，币种 CNY。
3. 把**通知地址**填为 `https://你的域名/afdian`，保存并确认无报错。

Webhook 细节（已按官方文档核对）：

| 项 | 说明 |
| --- | --- |
| 请求 | `POST`，形如 `{"ec":200,"em":"ok","data":{"type":"order","order":{...},"sign":"..."}}` |
| 必须响应 | `{"ec":200,"em":""}`，否则爱发电认为推送失败 |
| 验签 | `sign` 为 `RSA-SHA256(out_trade_no + user_id + plan_id + total_amount)`，用官方公钥验；签名功能于 2025-07-01 上线 |
| 订单字段 | `custom_order_id` 可由前端 URL 传参、`remark` 为订单留言、`status=2` 为交易成功、`total_amount` 为真实付款金额 |
| 兜底 | 官方说明服务器异常时可能漏推，因此服务每 5 分钟用 `query-order` 全量对账 |

安全上，回调只作为触发器：验签通过后一定会主动调 API 查单，**只采信 API 返回的金额、状态与自定义订单号**。签名缺失时也会继续查单（老配置兼容），伪造请求无法造成错误入账。

## 管理后台

| 页面 | 用途 |
| --- | --- |
| 概览 | 商户数、订单数、待处理提现、全局费率、爱发电账号 |
| 商户 | 新增/编辑商户：ID、密钥、名称、费率、承担方式、备注确认、启停 |
| 订单 | 订单号、金额、手续费、实付、模式、支付与通知状态 |
| 余额流水 | 订单原额入账 + 单独手续费扣减，附 D+1 可提时间 |
| 提现 | D+1、不限金额的表单申请，管理员标记「已打款 / 驳回」 |
| 退款登记 | 易支付 `act=refund` 的人工处理单 |
| 通知日志 | 每次发给商户 `notify_url` 的结果 |
| 全局设置 | 修改全局默认手续费 |
| 爱发电连接检查 | 校验 API 签名与连通性 |

### 手续费双模式

以 100 元订单、6% 费率为例：

| 模式 | 用户实付 | 通知商户的 `money` | 商户余额 |
| --- | --- | --- | --- |
| 用户承担（加价） | 106.00 | 100.00 | 记原额 100.00 |
| 商户承担（结算扣减） | 100.00 | 100.00 | 记原额 100.00，再单独记 -6.00 手续费流水 |

费率以万分比整数计算并四舍五入到分，全程不用浮点。两种模式对易支付协议层完全一致，差异只体现在 `custom_price` 与记账。

### 提现规则

平台使用**一个爱发电账号**统一收款，只做记账，不会自动打款。订单支付完成的次日零点（东八区）后可计入可提现余额；提现走表单申请 + 后台人工确认打款，金额不限。爱发电没有退款 API，`act=refund` 只登记、不实际退款。

## 商户端对接（易支付原装协议）

**签名算法**：把所有请求参数按 key 字典序排序，排除 `sign` / `sign_type` 和空值，拼成 `k=v&...`（去掉末尾 `&`），末尾直接拼商户密钥，取 MD5 小写。

```python
raw = "&".join(f"{k}={v}" for k, v in sorted(params.items())
               if k not in ("sign", "sign_type") and v != "")
sign = hashlib.md5((raw + KEY).encode()).hexdigest()
```

**下单必填参数**（`GET` 或表单 `POST`）：`pid`、`type`、`out_trade_no`、`notify_url`、`return_url`、`name`、`money`（元字符串，如 `100.00`）、`sign`、`sign_type=MD5`；可选 `param`、`clientip`。`type` 传 `alipay` / `wxpay` 均可，只原样回传，不参与渠道选择。

| 接口 | 说明 |
| --- | --- |
| `GET/POST /submit.php` | 返回收银台确认页，点「去付款」跳转爱发电 |
| `POST /mapi.php` | 返回 `code` / `trade_no` / `payurl` / `qrcode` / `realmoney` |
| `GET /api.php?act=order` | 查单，传 `pid`+`key` 与 `trade_no` 或 `out_trade_no`，`status`: 1 已支付 / 0 未支付 |
| `GET /api.php?act=query` | 查商户余额与费率 |
| `GET /api.php?act=refund` | 返回不支持，并登记人工处理单 |
| `GET /healthz` | 存活检查 |

**异步通知**：向商户 `notify_url` 发 GET，参数含 `pid`、`trade_no`、`out_trade_no`、`type`、`name`、`money`、`trade_status=TRADE_SUCCESS`、`param`、`addtime`、`endtime`、`sign`、`sign_type=MD5`。其中 **`money` 始终是商户原订单金额**，不含手续费。商户必须返回纯文本 `success`，否则按 30s / 2min / 10min 间隔重试。**同步返回**：付款成功后跳 `return_url`，带同名签名参数；收银台会每 3 秒轮询支付状态并自动跳转。

## 目录结构

```
.
├── main.go          启动、定时任务、优雅退出
├── config.go         环境变量、费率与金额换算
├── models.go         商户/订单/流水/提现等结构
├── store.go          bbolt 存储、余额与 D+1 可提计算
├── epay_sign.go       易支付 MD5 签名
├── epay_handlers.go  submit.php / mapi.php / api.php / 收银台跳转
├── cashier.go        收银台页面
├── server.go         路由、下单公共逻辑、Webhook 与入账
├── notify.go         商户异步通知重试、定时对账
├── afdian.go         爱发电 API 查单、ping、自选金额链接
├── webhook.go        爱发电 Webhook RSA 验签
├── admin.go          简易管理后台
├── Dockerfile / docker-compose.yml / .env.example
└── README.md
```

## 注意事项

- 钱进的是平台自己的爱发电账号，资金归集后再分账属于「二清」敏感区；**建议自用小规模，不要对外经营**。把爱发电当作收款网关也可能与其服务条款冲突，请自行确认。
- 自选金额最低 5 元，不满足时直接拒绝下单；金额一律以「分」为整数运算。
- 反向代理需保留原始请求体与 POST 方法，`/afdian` 不要加鉴权。
- 数据库是单文件 bbolt，备份前先停服务；升级时保留 `data` 卷。
- 仓库不含任何密钥、`.env`、数据库文件与测试代码。
