package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"doubao-autosignin/internal/config"
	"doubao-autosignin/internal/doubao"
	"doubao-autosignin/internal/logger"
	"doubao-autosignin/internal/notify"
	"doubao-autosignin/internal/runner"
	"doubao-autosignin/internal/signer"
)

const (
	exitOK          = 0
	exitError       = 1
	exitAuthExpired = 2
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 {
		printUsage()
		return exitError
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch args[0] {
	case "-h", "--help", "help":
		printUsage()
		return exitOK
	case "login", "signin", "status":
		log := logger.New("logs")
		defer func() { _ = log.Close() }()
		var code int
		switch args[0] {
		case "login":
			code = cmdLogin(ctx, log, args[1:])
		case "signin":
			code = cmdSignin(ctx, log, args[1:])
		case "status":
			code = cmdStatus(ctx, log, args[1:])
		}
		log.Info("命令 %s 执行结束 (exit_code=%d)", args[0], code)
		return code
	default:
		fmt.Fprintf(os.Stderr, "未知子命令: %s\n\n", args[0])
		printUsage()
		return exitError
	}
}

func printUsage() {
	fmt.Fprintln(os.Stderr, `豆包自动签到工具（纯 Go 单二进制，无 Node/浏览器依赖）

用法:
  doubao-autosignin <command> [flags]

子命令:
  login    通过二维码登录获取长期凭据 sid_guard，可写入/更新 YAML 配置
  signin   执行每日签到（幂等）；-c 支持单个 YAML 文件或目录
  status   查询签到状态、额度余额与额度流水（只读）

退出码:
  0  全部成功（含今日已签到）
  1  配置、网络、接口或通知异常
  2  存在账号登录凭据已失效，需要重新执行 login

示例:
  doubao-autosignin login -c configs/alice.yaml
  doubao-autosignin signin -c configs/alice.yaml
  doubao-autosignin signin -c configs/
  doubao-autosignin status -c configs/alice.yaml`)
}

func cmdLogin(ctx context.Context, log *logger.Logger, args []string) int {
	fs := flag.NewFlagSet("login", flag.ContinueOnError)
	cfgPath := fs.String("c", "", "可选：将登录获得的凭据写入/更新到指定 YAML 配置文件")
	timeout := fs.Duration("timeout", 10*time.Minute, "等待扫码确认的最长时间（二维码过期会自动刷新）")
	terminalQR := fs.Bool("terminal-qr", false, "在终端渲染二维码（部分终端字体/行高可能导致无法扫描；默认只保存 logs/login-qr.png）")
	if err := fs.Parse(args); err != nil {
		return exitError
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()

	log.Info("开始执行 login (config=%q)", *cfgPath)
	qrImagePath := filepath.Join("logs", "login-qr.png")
	defer func() { _ = os.Remove(qrImagePath) }()
	var loginSigner doubao.LoginSigner
	var clientSigner doubao.URISigner
	if sg, sgErr := signer.New(); sgErr == nil {
		loginSigner = sg
		clientSigner = sg
	} else {
		log.Warn("初始化登录签名器失败，将使用未签名请求: %v", sgErr)
	}
	lc, err := doubao.NewLoginClient(loginSigner)
	if err != nil {
		log.Error("初始化登录客户端失败: %v", err)
		fmt.Fprintf(os.Stderr, "初始化登录客户端失败: %v\n", err)
		return exitError
	}

	pollInterval := 2500 * time.Millisecond
	rateLimitBackoff := 5 * time.Second
	for {
		if err := ctx.Err(); err != nil {
			log.Error("登录等待被取消或超时: %v", err)
			fmt.Fprintf(os.Stderr, "登录等待已取消或超时: %v\n", err)
			return exitError
		}
		start, err := lc.StartQRLogin(ctx)
		if err != nil {
			if ctx.Err() != nil {
				log.Error("登录等待被取消或超时: %v", ctx.Err())
				fmt.Fprintf(os.Stderr, "登录等待已取消或超时: %v\n", ctx.Err())
				return exitError
			}
			log.Error("获取登录二维码失败: %v", err)
			fmt.Fprintf(os.Stderr, "获取登录二维码失败: %v\n", err)
			return exitError
		}
		log.Info("已获取登录二维码 (token_len=%d, expires_at=%s)", len(start.Token), start.ExpireAt.Local().Format("2006-01-02 15:04:05"))
		if *terminalQR {
			fmt.Println("请使用手机豆包 App 扫描下方二维码并确认登录：")
			if qrText, qrErr := doubao.RenderTerminalQR(start.QRCodeDataURI); qrErr == nil {
				fmt.Print(qrText)
			} else {
				log.Warn("终端渲染二维码失败: %v", qrErr)
				fmt.Fprintf(os.Stderr, "终端渲染二维码失败: %v\n", qrErr)
			}
		}
		if savedPath, saveErr := doubao.SaveQRCodeImage(start.QRCodeDataURI, qrImagePath); saveErr == nil {
			fmt.Printf("请使用手机豆包 App 扫描二维码并确认登录。\n二维码图片: %s（登录结束后自动删除）\n", savedPath)
		} else {
			log.Warn("保存二维码图片失败: %v", saveErr)
			fmt.Fprintf(os.Stderr, "保存二维码图片失败: %v\n", saveErr)
		}
		fmt.Printf("二维码有效期至: %s（过期会自动刷新）\n", start.ExpireAt.Local().Format("2006-01-02 15:04:05"))
		if !*terminalQR {
			fmt.Println("提示: 请在登录进程运行期间用 scp 等方式下载二维码图片到本地；若终端支持，可加 -terminal-qr 直接在终端显示。")
		}
		fmt.Println("等待扫码确认登录中...")

		var poll *doubao.QRPollResult
		lastStatus := ""
		rateLimited := false
		for {
			if err := ctx.Err(); err != nil {
				log.Error("登录等待被取消或超时: %v", err)
				fmt.Fprintf(os.Stderr, "登录等待已取消或超时: %v\n", err)
				return exitError
			}
			p, err := lc.PollQRLogin(ctx, start.Token)
			if err != nil {
				if ctx.Err() != nil {
					log.Error("登录等待被取消或超时: %v", ctx.Err())
					fmt.Fprintf(os.Stderr, "登录等待已取消或超时: %v\n", ctx.Err())
					return exitError
				}
				if errors.Is(err, doubao.ErrQRRateLimited) {
					if !rateLimited {
						rateLimited = true
						log.Warn("查询扫码状态被临时限流，稍后自动重试: %v", err)
						fmt.Println("扫码确认处理中，状态查询被临时限流，稍后自动重试...")
					}
					if !sleepContext(ctx, rateLimitBackoff) {
						log.Error("登录等待被取消或超时: %v", ctx.Err())
						fmt.Fprintf(os.Stderr, "登录等待已取消或超时: %v\n", ctx.Err())
						return exitError
					}
					if !time.Now().Before(start.ExpireAt) {
						fmt.Println("二维码已过期，正在刷新...")
						break
					}
					continue
				}
				var apiErr *doubao.QRAPIError
				if errors.As(err, &apiErr) {
					log.Error("查询扫码状态失败: %v", err)
					fmt.Fprintf(os.Stderr, "查询扫码状态失败: %v\n", err)
					return exitError
				}
				log.Warn("轮询二维码状态失败，稍后重试: %v", err)
			} else {
				if rateLimited {
					rateLimited = false
					log.Info("扫码状态查询已恢复")
				}
				if p.Status == "busy" {
					// 2156/2157: transient "服务繁忙" right after confirmation.
				} else {
					if p.Status != lastStatus {
						log.Info("扫码状态变更: %s (raw=%s)", p.Status, p.RawStatus)
						switch p.Status {
						case "waiting":
							fmt.Println("等待扫码...")
						case "scanned":
							fmt.Println("已扫码，请在手机上确认登录...")
						case "confirmed":
							fmt.Println("已确认登录，正在获取凭据...")
						case "expired":
							fmt.Println("二维码已过期，正在刷新...")
						case "refused":
							fmt.Println("本次登录已取消或被拒绝。")
						}
						lastStatus = p.Status
					}
					if p.Status == "confirmed" {
						poll = p
						break
					}
					if p.Status == "refused" {
						log.Error("登录被拒绝或取消")
						fmt.Fprintln(os.Stderr, "登录已被拒绝或取消，请重新执行 login")
						return exitError
					}
					if p.Status == "expired" {
						break
					}
				}
			}
			if !time.Now().Before(start.ExpireAt) {
				fmt.Println("二维码等待超时，正在刷新...")
				break
			}
			if !sleepContext(ctx, pollInterval) {
				log.Error("登录等待被取消或超时: %v", ctx.Err())
				fmt.Fprintf(os.Stderr, "登录等待已取消或超时: %v\n", ctx.Err())
				return exitError
			}
		}

		if poll == nil {
			continue
		}

		result, err := lc.CompleteQRLogin(ctx, poll)
		if err != nil {
			log.Error("完成登录失败: %v", err)
			fmt.Fprintf(os.Stderr, "完成登录失败: %v\n", err)
			return exitError
		}
		dev := doubao.NewDevice()
		result.Auth.DeviceID = dev.DeviceID
		result.Auth.WebID = dev.WebID
		result.Auth.TeaUUID = dev.TeaUUID
		result.Auth.FP = dev.FP
		if clientSigner != nil {
			if probe := doubao.NewClient(nil, clientSigner, result.Auth, nil); probe != nil {
				if _, hbErr := probe.Heartbeat(ctx); hbErr == nil {
					if webID, wErr := probe.LoadWebIdentity(ctx); wErr == nil && webID != "" {
						result.Auth.WebID = webID
						result.Auth.TeaUUID = webID
					}
				}
			}
		}

		if strings.TrimSpace(*cfgPath) != "" {
			if err := config.SaveAuth(*cfgPath, result.Auth); err != nil {
				log.Error("登录成功但写入配置文件失败 (%s): %v", *cfgPath, err)
				fmt.Fprintf(os.Stderr, "登录成功，但写入配置文件失败: %v\n", err)
				return exitError
			}
			log.Info("登录成功并已原子写入 %s (user_id=%s, expires_at=%s)", *cfgPath, result.UserID, result.Auth.ExpiresAt)
			fmt.Printf("登录成功！凭据已原子写入: %s\n", *cfgPath)
			if result.UserID != "" {
				fmt.Printf("  用户 ID: %s\n", result.UserID)
			}
			if result.Auth.ExpiresAt != "" {
				fmt.Printf("  凭据有效期至: %s\n", result.Auth.ExpiresAt)
			}
			return exitOK
		}

		log.Info("登录成功（未指定 -c，凭据仅输出到终端, user_id=%s, expires_at=%s）", result.UserID, result.Auth.ExpiresAt)
		fmt.Println("登录成功！（未指定 -c，凭据未写入磁盘）")
		if result.UserID != "" {
			fmt.Printf("user_id:      %s\n", result.UserID)
		}
		fmt.Printf("sid_guard:    %s\n", result.Auth.SidGuard)
		fmt.Printf("ttwid:        %s\n", result.Auth.Ttwid)
		fmt.Printf("odin_tt:      %s\n", result.Auth.OdinTT)
		fmt.Printf("csrf_token:   %s\n", result.Auth.PassportCSRFToken)
		fmt.Printf("device_id:    %s\n", result.Auth.DeviceID)
		fmt.Printf("web_id:       %s\n", result.Auth.WebID)
		fmt.Printf("tea_uuid:     %s\n", result.Auth.TeaUUID)
		fmt.Printf("fp:           %s\n", result.Auth.FP)
		fmt.Printf("expires_at:   %s\n", result.Auth.ExpiresAt)
		return exitOK
	}
}

func sleepContext(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func cmdSignin(ctx context.Context, log *logger.Logger, args []string) int {
	fs := flag.NewFlagSet("signin", flag.ContinueOnError)
	target := fs.String("c", "", "必填：单个账号 YAML 配置文件或配置目录路径")
	if err := fs.Parse(args); err != nil {
		return exitError
	}
	if strings.TrimSpace(*target) == "" {
		fmt.Fprintln(os.Stderr, "缺少必填参数 -c <配置文件或目录>")
		return exitError
	}
	files, err := config.Discover(*target)
	if err != nil {
		log.Error("加载配置失败 (target=%q): %v", *target, err)
		fmt.Fprintf(os.Stderr, "加载配置失败: %v\n", err)
		return exitError
	}
	log.Info("开始执行 signin (target=%q, accounts=%d)", *target, len(files))
	exitCode := exitOK
	for _, f := range files {
		// Use a fresh signer VM per account so cookies/localStorage from one
		// account never leak into another account's signature state.
		sg, err := signer.New()
		if err != nil {
			log.Error("初始化纯 Go 签名器失败: %v", err)
			fmt.Fprintf(os.Stderr, "初始化纯 Go 签名器失败: %v\n", err)
			return exitError
		}
		r := runner.NewWithLogger(nil, sg, log)
		res := r.SigninAccount(ctx, f)
		printSigninOutcome(res)
		if res.Err != nil {
			if errors.Is(res.Err, doubao.ErrAuthExpired) {
				exitCode = exitAuthExpired
			} else if exitCode == exitOK {
				exitCode = exitError
			}
		}
	}
	return exitCode
}

func cmdStatus(ctx context.Context, log *logger.Logger, args []string) int {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	target := fs.String("c", "", "必填：单个账号 YAML 配置文件或配置目录路径")
	if err := fs.Parse(args); err != nil {
		return exitError
	}
	if strings.TrimSpace(*target) == "" {
		fmt.Fprintln(os.Stderr, "缺少必填参数 -c <配置文件或目录>")
		return exitError
	}
	files, err := config.Discover(*target)
	if err != nil {
		log.Error("加载配置失败 (target=%q): %v", *target, err)
		fmt.Fprintf(os.Stderr, "加载配置失败: %v\n", err)
		return exitError
	}
	log.Info("开始执行 status (target=%q, accounts=%d)", *target, len(files))
	exitCode := exitOK
	for _, f := range files {
		sg, err := signer.New()
		if err != nil {
			log.Error("初始化纯 Go 签名器失败: %v", err)
			fmt.Fprintf(os.Stderr, "初始化纯 Go 签名器失败: %v\n", err)
			return exitError
		}
		r := runner.NewWithLogger(nil, sg, log)
		res := r.StatusAccount(ctx, f)
		printStatusOutcome(res)
		if res.Err != nil {
			if errors.Is(res.Err, doubao.ErrAuthExpired) {
				exitCode = exitAuthExpired
			} else if exitCode == exitOK {
				exitCode = exitError
			}
		}
	}
	return exitCode
}

func printSigninOutcome(res runner.SigninOutcome) {
	prefix := fmt.Sprintf("[%s]", res.AccountName)
	balance := ""
	if res.HasRemaining {
		balance = fmt.Sprintf("，当前额度余额: %d", res.RemainingAmount)
	}
	expire := ""
	if !res.CredentialExpireAt.IsZero() {
		expire = fmt.Sprintf("，凭据有效期至 %s", res.CredentialExpireAt.Local().Format("2006-01-02 15:04:05"))
	}
	record := ""
	if res.LatestRecord != "" {
		record = fmt.Sprintf("，最新流水: %s", res.LatestRecord)
	}
	switch res.Event {
	case notify.EventSigninSuccess:
		fmt.Printf("%s 签到成功：今日领取 +%d 额度（连续 %d 天 / 累计 %d 天，活动累计 %d）%s%s%s\n",
			prefix, res.RewardAmount, res.ContinuousDays, res.TotalDays, res.TotalAmount, balance, expire, record)
	case notify.EventAlreadySigned:
		fmt.Printf("%s 今日已签到：今日奖励 %d 额度（连续 %d 天 / 累计 %d 天，活动累计 %d）%s%s%s\n",
			prefix, res.RewardAmount, res.ContinuousDays, res.TotalDays, res.TotalAmount, balance, expire, record)
	case notify.EventAuthExpired:
		fmt.Fprintf(os.Stderr, "%s 登录凭据已失效，请重新执行 login: %v\n", prefix, res.Err)
	default:
		if res.Detail != "" {
			fmt.Fprintf(os.Stderr, "%s 异常: %s（%v）\n", prefix, res.Detail, res.Err)
		} else {
			fmt.Fprintf(os.Stderr, "%s 签到失败: %v\n", prefix, res.Err)
		}
	}
	if res.NotifyErr != nil {
		fmt.Fprintf(os.Stderr, "%s 钉钉推送失败: %v\n", prefix, res.NotifyErr)
	}
}

func printStatusOutcome(res runner.StatusOutcome) {
	prefix := fmt.Sprintf("[%s]", res.AccountName)
	if res.Err != nil {
		fmt.Fprintf(os.Stderr, "%s 查询失败: %v\n", prefix, res.Err)
		return
	}
	balance := ""
	if res.HasRemaining {
		balance = fmt.Sprintf(" | 当前额度余额: %d", res.RemainingAmount)
	}
	state := "未签到"
	if res.CheckedInToday {
		state = "今日已签到"
	}
	fmt.Printf("%s %s | task_status=%d | 今日奖励: %d | 连续 %d 天 / 累计 %d 天 | 活动累计: %d%s\n",
		prefix, state, res.TaskStatus, res.RewardAmount, res.ContinuousDays, res.TotalDays, res.TotalAmount, balance)
	if res.LatestRecord != "" {
		fmt.Printf("  最新额度流水: %s\n", res.LatestRecord)
	}
	if res.RewardExpireAt != "" {
		fmt.Printf("  活动额度有效期至: %s\n", res.RewardExpireAt)
	}
	if !res.CredentialExpireAt.IsZero() {
		fmt.Printf("  登录凭据有效期至: %s\n", res.CredentialExpireAt.Local().Format("2006-01-02 15:04:05"))
	}
}
