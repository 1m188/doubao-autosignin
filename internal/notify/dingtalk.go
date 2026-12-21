package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// DingTalkNotifier sends Markdown messages via a DingTalk custom robot webhook.
type DingTalkNotifier struct {
	webhook    string
	secret     string
	httpClient *http.Client
	now        func() time.Time
}

// NewDingTalkNotifier creates a DingTalkNotifier. Returns nil if webhook is empty.
func NewDingTalkNotifier(webhook, secret string, httpClient *http.Client) *DingTalkNotifier {
	w := strings.TrimSpace(webhook)
	if w == "" {
		return nil
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	return &DingTalkNotifier{
		webhook:    w,
		secret:     strings.TrimSpace(secret),
		httpClient: httpClient,
		now:        time.Now,
	}
}

type dingTalkPayload struct {
	MsgType  string           `json:"msgtype"`
	Markdown dingTalkMarkdown `json:"markdown"`
}

type dingTalkMarkdown struct {
	Title string `json:"title"`
	Text  string `json:"text"`
}

type dingTalkResponse struct {
	ErrCode int    `json:"errcode"`
	ErrMsg  string `json:"errmsg"`
}

// Send formats and posts the notification to DingTalk.
func (d *DingTalkNotifier) Send(ctx context.Context, msg Message) error {
	targetURL, err := d.signedURL()
	if err != nil {
		return err
	}
	title, text := FormatMarkdown(msg)
	payload := dingTalkPayload{
		MsgType:  "markdown",
		Markdown: dingTalkMarkdown{Title: title, Text: text},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal dingtalk payload: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("build dingtalk request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := d.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("send dingtalk notification: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("read dingtalk response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("dingtalk returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var dtResp dingTalkResponse
	if err := json.Unmarshal(body, &dtResp); err != nil {
		return fmt.Errorf("decode dingtalk response: %w", err)
	}
	if dtResp.ErrCode != 0 {
		return fmt.Errorf("dingtalk error (errcode=%d): %s", dtResp.ErrCode, dtResp.ErrMsg)
	}
	return nil
}

func (d *DingTalkNotifier) signedURL() (string, error) {
	if d.secret == "" {
		return d.webhook, nil
	}
	parsed, err := url.Parse(d.webhook)
	if err != nil {
		return "", fmt.Errorf("invalid dingtalk webhook URL: %w", err)
	}
	ts := strconv.FormatInt(d.now().UnixMilli(), 10)
	stringToSign := ts + "\n" + d.secret
	mac := hmac.New(sha256.New, []byte(d.secret))
	mac.Write([]byte(stringToSign))
	sign := base64.StdEncoding.EncodeToString(mac.Sum(nil))

	q := parsed.Query()
	q.Set("timestamp", ts)
	q.Set("sign", sign)
	parsed.RawQuery = q.Encode()
	return parsed.String(), nil
}

func FormatMarkdown(msg Message) (string, string) {
	ts := msg.Timestamp
	if ts.IsZero() {
		ts = time.Now()
	}
	timeStr := ts.Local().Format("2006-01-02 15:04:05")

	var statusLabel string
	switch msg.Event {
	case EventSigninSuccess:
		statusLabel = "签到成功"
	case EventAlreadySigned:
		statusLabel = "今日已签到"
	case EventAuthExpired:
		statusLabel = "登录凭据已失效"
	default:
		statusLabel = "签到失败"
	}

	title := fmt.Sprintf("豆包签到 - %s（%s）", statusLabel, msg.AccountName)
	lines := []string{fmt.Sprintf("### 豆包自动签到：%s", statusLabel)}
	lines = append(lines, fmt.Sprintf("- **账号**：%s", msg.AccountName))
	if strings.TrimSpace(msg.Date) != "" {
		lines = append(lines, fmt.Sprintf("- **签到日期**：%s", msg.Date))
	}
	if msg.RewardAmount > 0 {
		switch msg.Event {
		case EventSigninSuccess:
			lines = append(lines, fmt.Sprintf("- **今日领取额度**：+%d", msg.RewardAmount))
		case EventAlreadySigned:
			lines = append(lines, fmt.Sprintf("- **今日奖励额度**：%d（今日已领取）", msg.RewardAmount))
		default:
			lines = append(lines, fmt.Sprintf("- **今日奖励额度**：%d", msg.RewardAmount))
		}
	}
	if msg.RewardType != "" || msg.RewardStatus > 0 {
		var parts []string
		if msg.RewardType != "" {
			parts = append(parts, "类型="+msg.RewardType)
		}
		if msg.RewardStatus > 0 {
			parts = append(parts, fmt.Sprintf("状态=%d", msg.RewardStatus))
		}
		lines = append(lines, "- **奖励状态**："+strings.Join(parts, "，"))
	}
	if msg.ContinuousDays > 0 || msg.TotalDays > 0 {
		lines = append(lines, fmt.Sprintf("- **连续签到 / 累计签到**：%d 天 / %d 天", msg.ContinuousDays, msg.TotalDays))
	}
	if msg.TotalAmount > 0 {
		lines = append(lines, fmt.Sprintf("- **活动累计额度**：%d", msg.TotalAmount))
	}
	if msg.HasRemaining {
		lines = append(lines, fmt.Sprintf("- **当前额度余额**：%d", msg.RemainingAmount))
	}
	if strings.TrimSpace(msg.LatestRecord) != "" {
		lines = append(lines, "- **最新额度流水**："+msg.LatestRecord)
	}
	if strings.TrimSpace(msg.RewardExpireAt) != "" {
		lines = append(lines, "- **活动额度有效期至**："+msg.RewardExpireAt)
	}
	if !msg.CredentialExpireAt.IsZero() {
		lines = append(lines, "- **登录凭据有效期至**："+msg.CredentialExpireAt.Local().Format("2006-01-02 15:04:05"))
	}
	if strings.TrimSpace(msg.Detail) != "" {
		lines = append(lines, "- **说明**："+msg.Detail)
	}
	if strings.TrimSpace(msg.LogID) != "" {
		lines = append(lines, "- **LogID**："+msg.LogID)
	}
	if msg.Event == EventAuthExpired {
		lines = append(lines, "- **处理建议**：请重新执行 `doubao-autosignin login -c <配置文件>` 更新该账号登录凭据。")
	}
	lines = append(lines, "- **时间**："+timeStr)
	return title, strings.Join(lines, "\n\n")
}
