package runner

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"doubao-autosignin/internal/config"
	"doubao-autosignin/internal/doubao"
	"doubao-autosignin/internal/logger"
	"doubao-autosignin/internal/notify"
)

// SigninOutcome summarizes a single account's sign-in run.
type SigninOutcome struct {
	ConfigPath         string
	AccountName        string
	Event              notify.EventType
	Date               string
	RewardAmount       int
	RewardType         string
	RewardStatus       int
	ContinuousDays     int
	TotalDays          int
	TotalAmount        int
	RemainingAmount    int
	HasRemaining       bool
	LatestRecord       string
	RewardExpireAt     string
	CredentialExpireAt time.Time
	Detail             string
	LogID              string
	NotifyErr          error
	Err                error
}

// StatusOutcome summarizes a read-only status query for one account.
type StatusOutcome struct {
	ConfigPath         string
	AccountName        string
	Date               string
	CheckedInToday     bool
	TaskStatus         int
	RewardAmount       int
	ContinuousDays     int
	TotalDays          int
	TotalAmount        int
	RemainingAmount    int
	HasRemaining       bool
	LatestRecord       string
	RewardExpireAt     string
	CredentialExpireAt time.Time
	Err                error
}

// Runner coordinates heartbeat, signing, API calls, quota lookup, and notifications.
type Runner struct {
	httpClient *http.Client
	signer     doubao.URISigner
	log        *logger.Logger
	now        func() time.Time
}

// NewWithLogger creates a Runner with an optional file logger.
func NewWithLogger(httpClient *http.Client, sg doubao.URISigner, log *logger.Logger) *Runner {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	return &Runner{
		httpClient: httpClient,
		signer:     sg,
		log:        log,
		now:        time.Now,
	}
}

// SigninAccount executes the idempotent daily sign-in flow for one account config file.
func (r *Runner) SigninAccount(ctx context.Context, cfgPath string) SigninOutcome {
	outcome := SigninOutcome{ConfigPath: cfgPath}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		outcome.AccountName = cfgPath
		outcome.Event = notify.EventError
		outcome.Detail = err.Error()
		outcome.Err = err
		return outcome
	}
	name := cfg.DisplayName(cfgPath)
	outcome.AccountName = name
	outcome.Date = r.now().Format("2006-01-02")
	outcome.CredentialExpireAt = cfg.ExpireTime()

	r.logInfo("[%s] 开始执行签到 (config=%s)", name, cfgPath)
	notifier := buildNotifier(cfg, r.httpClient)

	if err := cfg.Validate(); err != nil {
		r.failOutcome(ctx, notifier, &outcome, fmt.Errorf("%w: %v", doubao.ErrAuthExpired, err))
		return outcome
	}
	if r.signer == nil {
		r.failOutcome(ctx, notifier, &outcome, fmt.Errorf("signer 未初始化"))
		return outcome
	}

	client := doubao.NewClient(r.httpClient, r.signer, cfg.Auth, nil)
	if _, err := client.Heartbeat(ctx); err != nil {
		r.failOutcome(ctx, notifier, &outcome, err)
		return outcome
	}
	r.logInfo("[%s] 登录态检查成功", name)
	if _, err := client.LoadWebIdentity(ctx); err != nil {
		r.logWarn("[%s] 获取活动页 web_id 失败，使用配置中的设备参数: %v", name, err)
	} else {
		r.logInfo("[%s] 已获取当前账号活动页 web_id", name)
	}

	detail, err := client.GetCampaignDetail(ctx)
	if err != nil {
		r.failOutcome(ctx, notifier, &outcome, err)
		return outcome
	}
	task := detail.DailySignin()
	if task == nil {
		err := fmt.Errorf("活动详情中未找到 daily_signin 任务")
		r.failOutcome(ctx, notifier, &outcome, err)
		return outcome
	}
	outcome.TotalAmount = detail.Progress.TotalAmount
	applyTaskToOutcome(&outcome, task)

	alreadySigned := task.DailyCheckIn != nil && task.DailyCheckIn.CheckedInToday
	if alreadySigned || task.TaskStatus == 3 {
		if task.DailyCheckIn != nil && task.DailyCheckIn.RewardStatus == 4 {
			outcome.Event = notify.EventError
			outcome.Detail = "今日已签到，但奖励发放失败（reward_status=4）"
			outcome.Err = fmt.Errorf("今日已签到，但奖励发放失败 (reward_status=4)")
			r.logError("[%s] 今日已签到，但奖励发放失败 (reward_status=4)", name)
		} else {
			outcome.Event = notify.EventAlreadySigned
			outcome.Detail = "今日已完成签到，本次幂等跳过"
			r.logInfo("[%s] 今日已签到，幂等跳过 (continuous=%d, total=%d, total_amount=%d)", name, outcome.ContinuousDays, outcome.TotalDays, outcome.TotalAmount)
		}
		r.fetchQuotaBestEffort(ctx, client, &outcome)
		r.dispatchNotify(ctx, notifier, &outcome)
		return outcome
	}

	// Best-effort pre-checkin report, mirroring the official popup flow.
	if page, err := client.GetLandingPage(ctx); err == nil {
		if card := page.DailySigninCard(); card != nil {
			buttonID := "checkin"
			if len(card.Buttons) > 0 && card.Buttons[0].ButtonID != "" {
				buttonID = card.Buttons[0].ButtonID
			}
			if err := client.ReportCheckinEvent(ctx, card.CardID, buttonID); err != nil {
				r.logWarn("[%s] landing/report 上报失败（不影响主流程）: %v", name, err)
			}
		}
	} else {
		r.logWarn("[%s] 查询 landing 卡片失败（不影响主流程）: %v", name, err)
	}

	claim, err := client.DailyCheckIn(ctx)
	if err != nil {
		if doubao.IsSystemError(err) {
			err = fmt.Errorf("签到失败：上游返回系统错误（710010702），未确认领取；请勿立即重复提交: %w", err)
		}
		r.failOutcome(ctx, notifier, &outcome, err)
		return outcome
	}

	outcome.RewardAmount = claim.RewardAmount
	outcome.RewardType = claim.RewardType
	if outcome.RewardType == "" {
		outcome.RewardType = claim.RewardCode
	}
	outcome.RewardStatus = claim.RewardStatus
	outcome.ContinuousDays = claim.ContinuousDays
	if claim.CheckinDate != "" {
		outcome.Date = claim.CheckinDate
	}
	if claim.Idempotent {
		outcome.Event = notify.EventAlreadySigned
		outcome.Detail = "今日已完成签到（服务端返回已领取）"
		r.logInfo("[%s] 服务端返回今日已领取 (reward=%d)", name, claim.RewardAmount)
	} else {
		outcome.Event = notify.EventSigninSuccess
		outcome.Detail = "签到领取成功"
		r.logInfo("[%s] 签到成功 (reward=%d, continuous=%d)", name, claim.RewardAmount, claim.ContinuousDays)
	}

	rewardFailed := claim.RewardStatus == 4

	// Post-check confirms the server state and refreshes streak/total values.
	if postDetail, err := client.GetCampaignDetail(ctx); err == nil {
		if postTask := postDetail.DailySignin(); postTask != nil {
			outcome.TotalAmount = postDetail.Progress.TotalAmount
			applyTaskToOutcome(&outcome, postTask)
			if postTask.DailyCheckIn != nil && postTask.DailyCheckIn.RewardStatus == 4 {
				rewardFailed = true
			}
			if postTask.DailyCheckIn == nil || !postTask.DailyCheckIn.CheckedInToday {
				outcome.Event = notify.EventError
				outcome.Detail = "领取回执成功，但活动详情回查未确认 checked_in_today"
				outcome.Err = fmt.Errorf("%s", outcome.Detail)
			}
		}
	} else {
		r.logWarn("[%s] 签到后回查活动详情失败（不影响领取回执）: %v", name, err)
	}
	if rewardFailed && outcome.Event != notify.EventError {
		outcome.Event = notify.EventError
		outcome.Detail = "签到已记录，但奖励发放失败（reward_status=4）"
		outcome.Err = fmt.Errorf("%s", outcome.Detail)
		r.logError("[%s] 签到已记录，但奖励发放失败 (reward_status=4)", name)
	}
	r.fetchQuotaBestEffort(ctx, client, &outcome)
	r.dispatchNotify(ctx, notifier, &outcome)
	return outcome
}

func applyTaskToOutcome(outcome *SigninOutcome, task *doubao.Task) {
	if task == nil {
		return
	}
	if task.DailyCheckIn != nil {
		dc := task.DailyCheckIn
		if dc.Reward.RewardAmount > 0 {
			outcome.RewardAmount = dc.Reward.RewardAmount
			outcome.RewardType = dc.Reward.RewardType
		}
		if dc.RewardStatus > 0 {
			outcome.RewardStatus = dc.RewardStatus
		}
		outcome.ContinuousDays = dc.ContinuousDays
		outcome.TotalDays = dc.TotalDays
	}
}

// StatusAccount performs a read-only status query for one account config file.
func (r *Runner) StatusAccount(ctx context.Context, cfgPath string) StatusOutcome {
	outcome := StatusOutcome{ConfigPath: cfgPath}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		outcome.AccountName = cfgPath
		outcome.Err = err
		return outcome
	}
	name := cfg.DisplayName(cfgPath)
	outcome.AccountName = name
	outcome.Date = r.now().Format("2006-01-02")
	outcome.CredentialExpireAt = cfg.ExpireTime()
	r.logInfo("[%s] 开始查询签到状态 (config=%s)", name, cfgPath)

	if err := cfg.Validate(); err != nil {
		outcome.Err = fmt.Errorf("%w: %v", doubao.ErrAuthExpired, err)
		return outcome
	}
	if r.signer == nil {
		outcome.Err = fmt.Errorf("signer 未初始化")
		return outcome
	}
	client := doubao.NewClient(r.httpClient, r.signer, cfg.Auth, nil)
	if _, err := client.Heartbeat(ctx); err != nil {
		outcome.Err = err
		return outcome
	}
	if _, err := client.LoadWebIdentity(ctx); err != nil {
		r.logWarn("[%s] 获取活动页 web_id 失败，使用配置中的设备参数: %v", name, err)
	}
	detail, err := client.GetCampaignDetail(ctx)
	if err != nil {
		outcome.Err = err
		return outcome
	}
	outcome.TotalAmount = detail.Progress.TotalAmount
	task := detail.DailySignin()
	if task == nil {
		outcome.Err = fmt.Errorf("活动详情中未找到 daily_signin 任务")
		return outcome
	}
	outcome.TaskStatus = task.TaskStatus
	if task.DailyCheckIn != nil {
		outcome.CheckedInToday = task.DailyCheckIn.CheckedInToday
		outcome.RewardAmount = task.DailyCheckIn.Reward.RewardAmount
		outcome.ContinuousDays = task.DailyCheckIn.ContinuousDays
		outcome.TotalDays = task.DailyCheckIn.TotalDays
	}
	// Best-effort quota read-only lookup.
	if summary, err := client.GetQuotaSummary(ctx); err == nil {
		outcome.RemainingAmount = int(summary.QuotaRemainingAmount)
		outcome.HasRemaining = true
		outcome.RewardExpireAt = summary.IncentiveExpiry(r.now())
	} else {
		r.logWarn("[%s] 查询额度余额失败（不影响状态查询）: %v", name, err)
	}
	if records, err := client.GetQuotaRecords(ctx); err == nil {
		if latest := records.LatestDailySigninRecord(); latest != nil {
			outcome.LatestRecord = formatQuotaRecord(latest, r.now())
		}
	} else {
		r.logWarn("[%s] 查询额度流水失败（不影响状态查询）: %v", name, err)
	}
	return outcome
}

func (r *Runner) fetchQuotaBestEffort(ctx context.Context, client *doubao.Client, outcome *SigninOutcome) {
	name := outcome.AccountName
	if summary, err := client.GetQuotaSummary(ctx); err != nil {
		r.logWarn("[%s] 查询额度余额失败（不影响签到结果）: %v", name, err)
	} else {
		outcome.RemainingAmount = int(summary.QuotaRemainingAmount)
		outcome.HasRemaining = true
		r.logInfo("[%s] 当前额度余额: %d", name, outcome.RemainingAmount)
		if expiry := summary.IncentiveExpiry(r.now()); expiry != "" {
			outcome.RewardExpireAt = expiry
			r.logInfo("[%s] 活动额度有效期: %s", name, expiry)
		}
	}
	if records, err := client.GetQuotaRecords(ctx); err != nil {
		r.logWarn("[%s] 查询额度流水失败（不影响签到结果）: %v", name, err)
	} else if latest := records.LatestDailySigninRecord(); latest != nil {
		outcome.LatestRecord = formatQuotaRecord(latest, r.now())
		r.logInfo("[%s] 最新额度流水: %s", name, outcome.LatestRecord)
	}
}

func formatQuotaRecord(rec *doubao.QuotaRecord, now time.Time) string {
	if rec == nil {
		return ""
	}
	parts := []string{}
	if rec.Amount != "" {
		parts = append(parts, "+"+strings.TrimSpace(string(rec.Amount)))
	}
	if rec.TaskName != "" {
		parts = append(parts, rec.TaskName)
	} else if rec.TaskCode != "" {
		parts = append(parts, rec.TaskCode)
	}
	if rec.CreateTimeMs > 0 {
		parts = append(parts, time.UnixMilli(int64(rec.CreateTimeMs)).Local().Format("2006-01-02 15:04:05"))
	}
	return strings.Join(parts, " ")
}

func (r *Runner) failOutcome(ctx context.Context, notifier notify.Notifier, outcome *SigninOutcome, err error) {
	if errors.Is(err, doubao.ErrAuthExpired) {
		outcome.Event = notify.EventAuthExpired
		outcome.Detail = err.Error()
		r.logError("[%s] 登录凭据失效，需要重新 login: %v", outcome.AccountName, err)
	} else {
		outcome.Event = notify.EventError
		outcome.Detail = err.Error()
		r.logError("[%s] 签到流程异常: %v", outcome.AccountName, err)
	}
	var apiErr *doubao.APIError
	if errors.As(err, &apiErr) {
		outcome.LogID = apiErr.LogID
	}
	outcome.Err = err
	r.dispatchNotify(ctx, notifier, outcome)
}

func (r *Runner) dispatchNotify(ctx context.Context, notifier notify.Notifier, outcome *SigninOutcome) {
	if notifier == nil {
		r.logInfo("[%s] 未配置通知渠道，跳过推送", outcome.AccountName)
		return
	}
	msg := notify.Message{
		AccountName:        outcome.AccountName,
		Event:              outcome.Event,
		Date:               outcome.Date,
		RewardAmount:       outcome.RewardAmount,
		RewardType:         outcome.RewardType,
		RewardStatus:       outcome.RewardStatus,
		ContinuousDays:     outcome.ContinuousDays,
		TotalDays:          outcome.TotalDays,
		TotalAmount:        outcome.TotalAmount,
		RemainingAmount:    outcome.RemainingAmount,
		HasRemaining:       outcome.HasRemaining,
		LatestRecord:       outcome.LatestRecord,
		RewardExpireAt:     outcome.RewardExpireAt,
		CredentialExpireAt: outcome.CredentialExpireAt,
		Detail:             outcome.Detail,
		LogID:              outcome.LogID,
		Timestamp:          r.now(),
	}
	outcome.NotifyErr = notifier.Send(ctx, msg)
	if outcome.NotifyErr != nil {
		r.logError("[%s] 钉钉推送失败: %v", outcome.AccountName, outcome.NotifyErr)
	} else {
		r.logInfo("[%s] 钉钉推送成功 (event=%s)", outcome.AccountName, outcome.Event)
	}
}

func buildNotifier(cfg *config.AccountConfig, httpClient *http.Client) notify.Notifier {
	if cfg == nil || cfg.Notify.DingTalk == nil {
		return nil
	}
	n := notify.NewDingTalkNotifier(cfg.Notify.DingTalk.Webhook, cfg.Notify.DingTalk.Secret, httpClient)
	if n == nil {
		return nil
	}
	return n
}

func (r *Runner) logInfo(format string, args ...any) {
	if r.log != nil {
		r.log.Info(format, args...)
	}
}

func (r *Runner) logWarn(format string, args ...any) {
	if r.log != nil {
		r.log.Warn(format, args...)
	}
}

func (r *Runner) logError(format string, args ...any) {
	if r.log != nil {
		r.log.Error(format, args...)
	}
}
