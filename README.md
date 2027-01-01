# epay-afdian

**对外是彩虹易支付（PHP 版）协议，对内把收款透传到爱发电。**

一个独立部署的 Go 服务：现有按易支付接口对接的商户程序不用改一行代码，照旧传 `pid` / `key`、调 `submit.php`、收异步通知；服务端把「支付宝 / 微信」那层渠道替换为爱发电自选金额发电订单，付款完成后按易支付格式回调商户。内置多商户管理、手续费双模式、余额流水、D+1 人工提现与简易后台。

**一条 Docker 命令就能起，首次打开网页跟着安装引导填爱发电凭证并测试连接，装完立刻生效，不用写 `.env`、不用重启。**

> 爱发电核心（自选金额下单、开放 API 查单、Webhook RSA 验签、通知重试、定时对账）移植自 [essesoul/Cloudreve-AfdianPay](https://github.com/essesoul/Cloudreve-AfdianPay) 的 Go 重写分支；本项目的易支付协议层、收银台、多商户与结算逻辑为独立实现。

---

## 特性

- **单容器一键部署**：一条 `docker run`，默认端口 **1457**，数据卷持久化，自带健康检查。
- **安装引导界面**：首次启动自动进入 `/setup`，填站点地址、后台密码、爱发电 `user_id` / `API Token`，点「测试连接」实时反馈结果，**连不上会明确告诉你是哪一步有问题**（DNS、超时、证书、HTTP 状态、返回内容、凭证签名），没测过不让你装完。
- **协议兼容**：`submit.php` / `mapi.php` / `api.php` / 异步通知 / 同步返回，MD5 参数排序签名与彩虹易支付一致。
- **大白话收银台**：付款前明确列出商品金额、手续费、实际应付，再由用户点击跳转爱发电。
- **多商户**：每个商户独立 `pid` / `key`、费率、手续费承担方式、备注确认开关、启停状态。
- **统一 UI**：自写设计系统，无外部 CDN 依赖，自动适配深色模式与手机屏幕，收银台、向导、后台、商户中心视觉一致。
- **回调诊断页**：记录每次爱发电 Webhook 与对账结果，能一键按订单号查爱发电并逐项比对金额/订单号/备注，手动对账与补单。
- **商户自助中心**：商户用 `pid` + `key` 登录 `/merchant/`，自查订单、余额流水、提现、通知日志与接入信息，只看得到自己名下的数据。
- **手续费双模式**：用户承担（加价到实付）或商户承担（结算时扣减），全局默认 6%，可按商户覆盖。
- **订单双重确认**：以 `custom_order_id`（即商户订单号）为主，可选开启爱发电订单备注校验。
- **可靠到账**：Webhook 只作触发器，金额与状态一律以主动查单结果为准；通知失败自动重试，另有每 5 分钟全量对账兜底。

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

## 快速开始（一条命令）

```bash
docker run -d --name epay-afdian \
  -p 1457:1457 \
  -v epay-data:/app/data \
  --restart unless-stopped \
  ghcr.io/beibing173/epay-afdian:latest
```

然后打开 **`http://服务器IP:1457/setup`**，按页面提示填完、点「测试连接」、再点「完成安装」。装好后有两个入口：`/admin/login` 是平台管理后台（建商户、处理提现），`/merchant/login` 是商户自助中心（商户用 pid + key 登录）。

如果镜像还没发布到 GHCR，或想从源码构建，等价的两条命令：

```bash
git clone https://github.com/beibing173/epay-afdian.git && cd epay-afdian
docker compose up -d --build          # 同样监听 1457，不需要 .env
```

单容器、单二进制、单文件数据库（`/app/data/epay.db`），**同一时间只能运行一个实例**。有域名时把 1457 反代到域名，安装向导里的「站点地址」和爱发电后台的「通知地址」都填域名。

### 安装引导会检查什么

| 步骤 | 行为 |
| --- | --- |
| 填表 | 站点地址（默认按当前访问地址预填）、后台密码（≥6 位）、默认手续费率、爱发电 `user_id` 与 `API Token` |
| 测试连接 | 调 `/api/open/ping` 验证签名；成功显示 `ec=200`，失败按原因分类给出排查建议 |
| 完成安装 | 服务端**再测一次**，通过才写库并立即切换配置；不通过只回报问题、不落库、不留半截状态 |
| 装完提示 | 给出后台地址与要填进爱发电后台的 Webhook 地址 `https://你的域名/afdian` |

连接失败时的诊断是分层的：域名解析失败 / 连接超时 / 证书校验失败 / HTTP 非 200 / 返回不是 JSON（附返回片段）/ 能连上但 `ec≠200`（附服务端期望的签名拼接串，并列出 Token 带空格、账号不匹配、系统时间不准等常见原因）。安装后后台「**爱发电连接检查**」用的是同一套诊断，随时可复测。

> 极端情况（爱发电临时故障也要先装好）：给容器加 `-e SETUP_ALLOW_SKIP=1`，向导会多一个「连接测试没过也要先装好」按钮。

### 无人值守 / 高级环境变量

不想要安装引导时，把下面四项作为环境变量注入容器，首次启动会自动落库并跳过 `/setup`（已安装后这些变量不再覆盖库里的配置）：

| 变量 | 说明 | 默认值 |
| --- | --- | --- |
| `SITE_URL` | 服务对外地址，不带末尾斜杠 | 预置安装时必填 |
| `AFDIAN_USER_ID` | 爱发电开发者后台的 user_id | 预置安装时必填 |
| `AFDIAN_TOKEN` | 爱发电开发者后台的 API Token | 预置安装时必填 |
| `ADMIN_PASSWORD` | `/admin/` 后台登录密码 | 预置安装时必填 |
| `PORT` | HTTP 监听端口 | `1457` |
| `DB_PATH` | bbolt 数据文件路径 | `data/epay.db` |
| `GLOBAL_FEE_RATE` | 首次安装时的全局默认手续费百分比 | `6` |
| `SETUP_ALLOW_SKIP` | 允许跳过连接测试直接安装 | `0` |
| `AFDIAN_API_BASE` | 爱发电 API 根地址（自建代理/联调用） | `https://ifdian.net` |

本机直接跑（Go 1.21+）：`go build -trimpath -o epay-afdian . && ./epay-afdian`，同样会进入安装引导；Windows PowerShell 用 `go build -o epay-afdian.exe .` 后 `.\epay-afdian.exe`。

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

## 入口与对接地址

以站点地址 `https://pay.example.com` 为例（即安装向导里填的「站点地址」，反代 + SSL 时填域名，不要填 `http://IP:1457`）：

| 谁在用 | 打开 / 填写的地址 |
| --- | --- |
| 商户程序「易支付接口地址 / 支付网关」 | **`https://pay.example.com`**（站点根，不带 `submit.php`；程序会自己拼 `/submit.php`）。配置项若明确要完整提交地址，才填 `https://pay.example.com/submit.php` |
| 商户程序 PID / KEY | 平台后台建商户时设的 `pid` / `key`，商户也可在商户中心「接入信息」页自查 |
| 商户程序 `notify_url` / `return_url` | 商户自己站点的回调地址，平台会自动 GET 过去，**不用在平台填** |
| 商户查账、提现 | `https://pay.example.com/merchant/login`（pid + 商户密钥） |
| 平台管理员 | `https://pay.example.com/admin/login`（安装时设的后台密码） |
| 爱发电开发者后台「通知地址」 | `https://pay.example.com/afdian`（**平台侧只填这一次**） |

## 商户中心

商户用自己的 `pid` + 商户密钥登录 `/merchant/login`，cookie 带 HMAC 签名、24 小时有效；商户被停用或改密钥后旧登录立即失效。所有查询都按 `pid` 过滤，看不到别的商户的数据。

| 页面 | 用途 |
| --- | --- |
| 概览 | 商户名、余额、可提现余额、订单数、已支付数、当前费率与手续费模式、最近订单 |
| 我的订单 | 只看自己名下订单，含订单金额、手续费、用户实付、支付与通知状态 |
| 余额流水 | 订单原额入账 + 单独手续费扣减，附 D+1 可提时间 |
| 提现 | 显示可提余额，自助申请（收款方式、账号、备注），查看自己的申请与处理状态 |
| 退款登记 | 只能登记自己名下的订单号；爱发电无退款 API，仅登记后人工处理 |
| 通知日志 | 只显示自己订单的异步通知结果 |
| 接入信息 | PID、密钥、手续费率、全部接口地址与 MD5 签名规则说明 |

提现申请复用与后台一致的 `availableForWithdraw` 校验：超额、未过 D+1、收款账号为空都会被拦下。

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
| 爱发电连接检查 | 校验 API 签名与连通性，失败给出具体原因 |
| 回调诊断 | 看回调到没到、卡在哪一步，立即对账、按订单号诊断、手动补单 |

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

商户程序里「易支付接口地址 / 支付网关」填**站点根地址** `https://pay.example.com`，不要带 `/submit.php`；各接口的完整路径见下表。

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
| `POST /mapi.php` | 返回 `code` / `trade_no` / `payurl` / `realmoney`（不返回 `qrcode`） |
| `GET /api.php?act=order` | 查单，传 `pid`+`key` 与 `trade_no` 或 `out_trade_no`，`status`: 1 已支付 / 0 未支付 |
| `GET /api.php?act=query` | 查商户余额与费率 |
| `GET /api.php?act=refund` | 返回不支持，并登记人工处理单 |
| `POST /afdian` | 爱发电 Webhook（通知地址） |
| `GET /healthz` | 存活检查，返回 `{"status":"ok","installed":true}` |

**异步通知**：向商户 `notify_url` 发 GET，参数含 `pid`、`trade_no`、`out_trade_no`、`type`、`name`、`money`、`trade_status=TRADE_SUCCESS`、`param`、`addtime`、`endtime`、`sign`、`sign_type=MD5`。其中 **`money` 始终是商户原订单金额**，不含手续费。商户必须返回纯文本 `success`，否则按 30s / 2min / 10min 间隔重试。**同步返回**：付款成功后跳 `return_url`，带同名签名参数；收银台会每 3 秒轮询支付状态并自动跳转。

### 下单后是扫码还是自动跳转

`mapi.php` **只返回 `payurl`、不返回 `qrcode`**。ACG-Faka 一类的易支付插件在 `qrcode` 非空且通道有本地收银台模板时，会把这个网址画成二维码让买家扫码；只给 `payurl` 才会走 `TYPE_REDIRECT`，由浏览器直接打开链接，不需要改商店插件的任何代码。

- **默认**（后台「全局设置」不勾）：`payurl` 指向本平台的金额确认页，点「去付款」到爱发电，付款后页面轮询会自动带回商家。
- **勾选「下单后直接跳爱发电付款页」**：`payurl` 指向 `/pay/go`，302 直达爱发电，连确认页都跳过；代价是付款后不会自动跳回商家页面（异步通知、查单、发货都不受影响）。

`submit.php` 的页面跳转方式不受该开关影响，始终显示确认页。

## 目录结构

```
.
├── main.go          启动、安装状态判定、定时任务、优雅退出
├── config.go         环境变量、安装配置校验、费率与金额换算
├── setup.go          安装引导页、连接测试与分级诊断
├── models.go         商户/订单/流水/提现等结构
├── store.go          bbolt 存储、安装配置、余额与 D+1 可提计算
├── epay_sign.go      易支付 MD5 签名
├── epay_handlers.go submit.php / mapi.php / api.php / 收银台跳转
├── cashier.go        收银台页面
├── server.go         路由、安装门禁、下单公共逻辑、Webhook 与入账
├── notify.go         商户异步通知重试、定时对账
├── afdian.go         爱发电 API 查单、ping、自选金额链接
├── webhook.go        爱发电 Webhook RSA 验签
├── ui.go             统一设计系统（CSS 变量、深色模式、导航、表格与卡片）
├── admin.go          平台管理后台
├── diagnose.go       回调诊断、查单比对与手动补单
├── merchant_portal.go 商户自助中心（登录、订单、余额、提现、接入信息）
├── Dockerfile / docker-compose.yml / .env.example
├── .github/workflows/docker-image.yml   GHCR 自动构建
└── README.md
```

## 注意事项

- 钱进的是平台自己的爱发电账号，资金归集后再分账属于「二清」敏感区；**建议自用小规模，不要对外经营**。把爱发电当作收款网关也可能与其服务条款冲突，请自行确认。
- 自选金额最低 5 元，不满足时直接拒绝下单；金额一律以「分」为整数运算。
- 反向代理需保留原始请求体与 POST 方法，`/afdian` 不要加鉴权。
- 安装配置写在数据卷的数据库里，升级时保留数据卷；忘记后台密码只能清空数据卷重新安装。
- 数据库是单文件 bbolt，备份前先停服务；仓库不含任何密钥、`.env`、数据库文件与测试代码。
