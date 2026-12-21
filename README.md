# 豆包自动签到工具（doubao-autosignin）

面向服务器 / 命令行环境的豆包每日签到工具：扫码登录获取长期登录凭据 `sid_guard`，每天自动完成签到、回查签到结果与额度，并通过钉钉机器人发送通知。

- **纯 Go 单二进制**：内嵌官方 `bdms-sdk`，在本地通过 [goja](https://github.com/dop251/goja) 执行生成 `a_bogus`，无需安装 Node.js 或启动浏览器。
- **服务器可用的扫码登录**：`login` 把官方二维码保存到 `logs/login-qr.png`（可选 `-terminal-qr` 在终端显示）；用手机豆包 App 扫码并确认后，服务器端自动收到登录结果并把 `sid_guard` 等凭据原子写入 YAML 配置。
- **只保存长期凭据**：配置文件中只保存 `sid_guard`（以及辅助 Cookie、设备参数）；`sessionid` 等短期会话 Cookie 不落盘，每次运行时通过 `token/beat/web` 用 `sid_guard` 换取到内存中使用。
- **幂等签到**：先查活动详情；如果今日已签到直接跳过；未签到才提交一次领取请求，并回查确认。遇到 `710010702` 不会自动重试，避免重复提交消耗当天资格。
- **通知信息丰富**：钉钉 Markdown 通知包含签到结果、今日奖励额度、连续 / 累计签到天数、活动累计额度、当前额度余额、最新额度流水、活动额度有效期、登录凭据有效期和 LogID（可用时）。
- **多账号与独立通知**：每个账号一个 YAML 文件；`-c` 可以指定单个文件或账号目录；每个账号可配置独立的钉钉机器人。
- **日志与退出码**：日志写入当前目录 `logs/YYYYMMDD.log`；退出码区分成功、普通错误和登录凭据失效。
- **不带内置定时器**：由 cron / systemd timer / Windows 任务计划程序等外部工具控制执行时间。

## 构建

需要 **Go 1.26+**（内嵌 JS 引擎 goja 的最低版本要求）。构建产物统一输出到 `bin/` 目录。

Linux / macOS：

```bash
mkdir -p bin
go build -o bin/doubao-autosignin ./cmd/doubao-autosignin
```

Windows（PowerShell）：

```powershell
New-Item -ItemType Directory -Force bin | Out-Null
go build -o bin\doubao-autosignin.exe ./cmd/doubao-autosignin
```

交叉编译 Linux 示例：

```bash
mkdir -p bin
GOOS=linux GOARCH=amd64 go build -o bin/doubao-autosignin-linux-amd64 ./cmd/doubao-autosignin
```

运行测试：

```bash
go test ./...
```

## 快速开始

### 1. 创建账号配置

复制示例文件（真实账号配置已被 `.gitignore` 忽略，不会提交到 Git）：

```bash
cp configs/account.example.yaml configs/alice.yaml
```

按需填写 `name`、`notify.dingtalk`；`auth` 中的凭据由下一步的 `login` 自动写入。

### 2. 扫码登录获取凭据

```bash
./bin/doubao-autosignin login -c configs/alice.yaml
```

程序默认会把官方二维码保存到 `logs/login-qr.png` 并等待扫码：

```text
请使用手机豆包 App 扫描二维码并确认登录。
二维码图片: /path/to/logs/login-qr.png（登录结束后自动删除）
二维码有效期至: 2026-01-02 03:06:00（过期会自动刷新）
提示: 请在登录进程运行期间用 scp 等方式下载二维码图片到本地；若终端支持，可加 -terminal-qr 直接在终端显示。
等待扫码确认登录中...
```

在 `login` 进程运行期间把服务器上的 `logs/login-qr.png` 下载到本地打开（例如使用 `scp`），用手机豆包 App 扫码并确认登录。确认后，服务器上的 `login` 进程会自动获取登录凭据并写入 `configs/alice.yaml`。

如果终端字体和行高适合，也可以加 `-terminal-qr` 直接在终端渲染二维码；部分终端环境下终端二维码可能无法被识别，因此默认只输出 PNG 图片。

> 当前 `login` 仅支持扫码登录，不提供账号密码或手机短信验证码登录。

常用参数：

- `-c <文件>`：登录成功后把凭据写入/更新到指定 YAML 文件（保留已有注释和 `notify` 配置）。不指定时只在终端打印凭据，不落盘。
- `-timeout 10m`：等待登录的最长时间（默认 10 分钟）；二维码约 60 秒过期，程序会自动重新获取并刷新二维码图片。
- `-terminal-qr`：在终端额外渲染二维码（实验性、默认关闭）。

`login` 成功后，配置文件中会写入：

- `auth.sid_guard`：长期登录凭据（通常约 1 年有效，具体以 `expires_at` 为准）
- `auth.ttwid`、`auth.odin_tt`、`auth.passport_csrf_token`：辅助 Cookie
- `auth.device_id`、`auth.web_id`、`auth.tea_uuid`、`auth.fp`：登录时生成的设备参数，后续固定使用
- `auth.expires_at`：从服务端 Cookie 到期时间换算出的凭据有效期（RFC3339）

### 3. 查看状态（只读）

```bash
./bin/doubao-autosignin status -c configs/alice.yaml
./bin/doubao-autosignin status -c configs/
```

输出示例：

```text
[主账号] 今日已签到 | task_status=3 | 今日奖励: 400 | 连续 1 天 / 累计 2 天 | 活动累计: 600 | 当前额度余额: 592
  最新额度流水: +400 活动奖励 2026-01-02 03:04:05
  活动额度有效期至: 2027-01-02 03:04:05
  登录凭据有效期至: 2027-01-02T03:04:05+08:00
```

`status` 只调用只读接口，不会提交签到领取。

### 4. 执行签到

```bash
# 单个账号
./bin/doubao-autosignin signin -c configs/alice.yaml

# 整个目录（自动扫描顶层 *.yaml / *.yml，跳过 *.example.yaml、隐藏文件和临时文件）
./bin/doubao-autosignin signin -c configs/
```

执行流程：

1. 用 `sid_guard` 调用 `passport/token/beat/web` 检查登录态并换取内存中的短期会话 Cookie。
2. 查询活动详情，找到 `daily_signin` 任务：
   - 若 `daily_checkin.checked_in_today=true` 或 `task_status=3`，视为今日已签到，幂等跳过领取；
   - 否则先尽力上报 landing 页事件（如果活动投放了签到卡片），再调用一次 `landing/checkin` 领取。
3. 签到后再次查询活动详情确认 `checked_in_today=true`，并检查 `reward_status`（`4` 表示奖励发放失败）。
4. 尽力查询当前额度余额、最新额度流水、活动额度有效期。
5. 若配置了钉钉机器人，发送 Markdown 通知（凭据失效和异常也会通知）。

## 配置文件说明

完整示例见 [`configs/account.example.yaml`](configs/account.example.yaml)。

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| `name` | 否 | 账号备注名，用于终端输出和钉钉通知标题；留空时使用文件名（不含扩展名） |
| `auth.sid_guard` | 是 | 长期登录凭据；由 `login` 自动写入。过期后需重新执行 `login` |
| `auth.ttwid` | 否 | 辅助 Cookie；由 `login` 自动写入 |
| `auth.odin_tt` | 否 | 辅助 Cookie；由 `login` 自动写入 |
| `auth.passport_csrf_token` | 否 | 辅助 Cookie；由 `login` 自动写入 |
| `auth.device_id` / `web_id` / `tea_uuid` / `fp` | 否 | 设备参数；由 `login` 自动生成并固定保存。缺失时会基于 `sid_guard` 确定性推导 |
| `auth.expires_at` | 否 | 登录凭据到期时间（RFC3339），仅用于展示 |
| `notify.dingtalk.webhook` | 否 | 钉钉自定义机器人 Webhook；留空则不发送通知 |
| `notify.dingtalk.secret` | 否 | 钉钉机器人「加签」密钥（`SEC...`）；使用关键词模式时留空 |

`login -c` 更新配置时通过 `yaml.Node` 只修改 `auth` 下的字段，并原子替换文件，保留文件里的注释、排版和其他配置。

## 钉钉通知

支持钉钉自定义机器人的两种安全设置：

- **加签**：填写 `notify.dingtalk.secret`（`SEC` 开头），程序自动附加 `timestamp` 和 HMAC-SHA256 `sign`。
- **自定义关键词**：不填 `secret`；建议把关键词设置为「豆包」或「签到」——通知标题固定包含「豆包签到」，正文包含「签到」字样。

通知标题示例：`豆包签到 - 签到成功（主账号）`。成功通知包含今日领取额度、连续/累计签到天数、活动累计额度、当前额度余额、最新额度流水、活动额度有效期、登录凭据有效期等（字段可用时展示）。

## 退出码

| 退出码 | 含义 |
| --- | --- |
| `0` | 全部账号成功（含今日已签到、幂等跳过） |
| `1` | 配置、网络、接口、通知或参数异常 |
| `2` | 至少一个账号登录凭据失效，需要重新执行 `login` |

对于 `signin -c configs/`：只要存在凭据失效账号就返回 `2`；否则存在其他失败账号返回 `1`；全部成功返回 `0`。

## 定时执行示例

程序不内置调度器，请用系统工具定时运行 `signin`。

Linux（cron，每天 08:10 执行）：

```cron
10 8 * * * cd /opt/doubao-autosignin && ./bin/doubao-autosignin signin -c configs/ >> logs/cron.out 2>&1
```

systemd timer 示例（`/etc/systemd/system/doubao-autosignin.service`）：

```ini
[Unit]
Description=Doubao daily sign-in
After=network-online.target
Wants=network-online.target

[Service]
Type=oneshot
WorkingDirectory=/opt/doubao-autosignin
ExecStart=/opt/doubao-autosignin/bin/doubao-autosignin signin -c configs/
```

`/etc/systemd/system/doubao-autosignin.timer`：

```ini
[Unit]
Description=Run Doubao sign-in daily

[Timer]
OnCalendar=*-*-* 08:10:00
Persistent=true

[Install]
WantedBy=timers.target
```

Windows 任务计划程序：新建基本任务，每天固定时间启动程序，参数填写 `signin -c configs\`，起始于填写程序所在目录。

## 工作方式与注意事项

- **登录**：`get_qrcode` 获取二维码 token 和官方 PNG 二维码（默认保存 `logs/login-qr.png`，可选 `-terminal-qr` 在终端渲染）；`check_qrconnect`（带 `x-tt-passport-csrf-token` 头和 `a_bogus` 签名）轮询状态 `new → scanned → confirmed`；确认后跟随 `redirect_url` 收集 Cookie（含 `sid_guard`），并调用 `passport/account/info/v2` 验证登录态。二维码过期会自动刷新，遇到临时限流会等待后重试，被拒绝或取消会直接退出。
- **请求签名**：`/alice` 接口的 URL 会追加桌面端完整公共查询参数和随机 `msToken`，再由内嵌 `bdms-sdk` 生成 `a_bogus`；请求携带 `Agw-Js-Conv: str` 和桌面端 User-Agent。
- **短期会话不落盘**：`sessionid` 等由心跳接口返回的 Cookie 只存在于当次运行的内存中；程序不会把短期 Cookie 写回配置。
- **凭据失效**：`sid_guard` 自身不会续期；到期或被服务端注销后需要重新执行 `login`。心跳错误、HTTP 401、`x-tt-agw-login: 0` 或业务码 `710012001` 都会被识别为凭据失效并返回退出码 `2`。
- **不要重复提交领取**：`710010702` 表示上游系统错误，工具不会自动重试；遇到该错误时请先用 `status` 或额度流水确认当天是否已经到账，避免重复提交。
- **飞书企业账号限制**：按豆包活动规则，部分企业账号可能无法参与该签到活动；如活动详情中找不到 `daily_signin` 任务，工具会明确报错。
- **安全**：真实账号配置文件包含长期登录凭据，默认被 `.gitignore` 忽略；`login` 写入文件时权限设为 `0600`（Windows 下由系统 ACL 管理）。日志中不会记录 Cookie、`sid_guard`、token 或钉钉密钥。

## 项目结构

```text
cmd/doubao-autosignin/        CLI 入口（login / signin / status）
internal/config/          YAML 账号配置读取、目录发现、原子更新（保留注释）
internal/logger/          按日轮转日志 logs/YYYYMMDD.log
internal/doubao/          豆包 HTTP 客户端、扫码登录、签到、额度查询
internal/signer/          纯 Go 内嵌 bdms-sdk（goja）签名器及 SDK 资源
internal/notify/          钉钉 Markdown + 加签通知
internal/runner/          单账号签到/状态查询流程编排
configs/account.example.yaml  账号配置示例
```

## 免责声明

本项目仅用于个人学习与日常自动签到，请遵守豆包的服务条款与活动规则，合理控制请求频率（建议每天运行一次）。因使用本工具产生的任何账号或数据风险由使用者自行承担。
