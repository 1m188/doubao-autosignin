package runner

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"doubao-autosignin/internal/doubao"
	"doubao-autosignin/internal/notify"
)

type fakeSigner struct{}

func (fakeSigner) SignURL(rawURL, _ string) (string, error) {
	sep := "?"
	if strings.Contains(rawURL, "?") {
		sep = "&"
	}
	return rawURL + sep + "a_bogus=FAKE", nil
}

type recordedRequest struct {
	Method string
	Host   string
	Path   string
	Body   string
	Cookie string
	Query  string
}

type fakeTransport struct {
	mu       sync.Mutex
	requests []recordedRequest
	handler  func(req recordedRequest) (int, map[string]string, string)
}

func (f *fakeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		body, _ = io.ReadAll(req.Body)
		_ = req.Body.Close()
	}
	rec := recordedRequest{
		Method: req.Method,
		Host:   req.URL.Host,
		Path:   req.URL.Path,
		Body:   string(body),
		Cookie: req.Header.Get("Cookie"),
		Query:  req.URL.RawQuery,
	}
	f.mu.Lock()
	f.requests = append(f.requests, rec)
	f.mu.Unlock()

	status, headers, respBody := f.handler(rec)
	h := http.Header{}
	for k, v := range headers {
		h.Set(k, v)
	}
	return &http.Response{
		StatusCode: status,
		Header:     h,
		Body:       io.NopCloser(strings.NewReader(respBody)),
	}, nil
}

func (f *fakeTransport) count(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.requests {
		if r.Path == path {
			n++
		}
	}
	return n
}

func (f *fakeTransport) last(path string) (recordedRequest, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.requests) - 1; i >= 0; i-- {
		if f.requests[i].Path == path {
			return f.requests[i], true
		}
	}
	return recordedRequest{}, false
}

func writeTestConfig(t *testing.T, dir, webhook string) string {
	t.Helper()
	path := filepath.Join(dir, "alice.yaml")
	content := `name: "测试账号"
auth:
  sid_guard: "sg_test"
  device_id: "1234567890123456"
notify:
  dingtalk:
    webhook: "` + webhook + `"
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

func TestSigninAccountClaimsOnceAndNotifies(t *testing.T) {
	fixedNow := time.Date(2026, 1, 2, 3, 4, 5, 0, time.Local)
	expireUnix := time.Date(2027, 1, 2, 3, 4, 5, 0, time.Local).Unix()

	detailCalls := 0
	var dingPayload struct {
		MsgType  string `json:"msgtype"`
		Markdown struct {
			Title string `json:"title"`
			Text  string `json:"text"`
		} `json:"markdown"`
	}

	ft := &fakeTransport{}
	ft.handler = func(req recordedRequest) (int, map[string]string, string) {
		if req.Host == "oapi.dingtalk.com" {
			_ = json.Unmarshal([]byte(req.Body), &dingPayload)
			return 200, nil, `{"errcode":0,"errmsg":"ok"}`
		}
		if req.Host == "accounts.doubao.com" && req.Path == "/passport/token/beat/web/" {
			return 200, map[string]string{"Set-Cookie": "sessionid=sess123; Path=/; Domain=.doubao.com"}, `{"message":"success","data":{"error_code":0}}`
		}
		switch req.Path {
		case "/alice/user/launch":
			return 200, nil, `{"code":0,"data":{"config":{"web_id":"1234567890123456789"}}}`
		case "/alice/ug/campaign/v3/detail/":
			detailCalls++
			if detailCalls == 1 {
				return 200, nil, `{"code":0,"data":{"campaign_group_code":"pc_incentive_task_mvp_v3","progress":{"total_amount":200},"tasks":[{"campaign_code":"daily_signin","campaign_group_code":"pc_incentive_task_mvp_v3","task_kind":"daily_signin","task_status":1,"daily_checkin":{"checked_in_today":false,"continuous_days":0,"last_checkin_date":"2026-01-01","reward":{"reward_amount":200,"reward_type":"quota_grant"},"reward_status":0,"total_days":1}}]}}`
			}
			return 200, nil, `{"code":0,"data":{"campaign_group_code":"pc_incentive_task_mvp_v3","progress":{"total_amount":600},"tasks":[{"campaign_code":"daily_signin","campaign_group_code":"pc_incentive_task_mvp_v3","task_kind":"daily_signin","task_status":3,"daily_checkin":{"checked_in_today":true,"continuous_days":1,"last_checkin_date":"2026-01-02","reward":{"reward_amount":400,"reward_type":"quota_grant"},"reward_status":3,"total_days":2}}]}}`
		case "/alice/ug/campaign/landing/get":
			return 200, nil, `{"code":0,"data":{"chosen_type":1,"landing_cards":[{"card_code":"daily_signin","card_id":"card_1","task_code":"daily_signin","title":"每日签到","buttons":[{"button_id":"checkin","content":"签到"}]}]}}`
		case "/alice/ug/campaign/landing/report":
			return 200, nil, `{"code":0,"data":{}}`
		case "/alice/ug/campaign/landing/checkin":
			if !strings.Contains(req.Body, `"scene":"pc_incentive_task_mvp_v3"`) {
				t.Errorf("unexpected checkin body: %s", req.Body)
			}
			if !strings.Contains(req.Cookie, "sessionid=sess123") {
				t.Errorf("checkin request missing heartbeat session cookie: %s", req.Cookie)
			}
			return 200, nil, `{"code":0,"data":{"checked_in":true,"checkin_date":"2026-01-02","continuous_days":1,"idempotent":false,"reward_amount":400,"reward_type":"quota_grant","reward_status":3}}`
		case "/alice/ug/campaign/quota/records/":
			return 200, nil, `{"code":0,"data":{"records":[{"amount":"400","create_time_ms":1700000000000,"task_code":"daily_signin","task_name":"活动奖励","unit":"积分"},{"amount":"200","create_time_ms":1699996400000,"task_code":"daily_signin","task_name":"活动奖励","unit":"积分"}],"has_more":false}}`
		case "/alice/commerce/sale/subscription/quota/summary/":
			return 200, nil, `{"code":0,"data":{"quota_remaining_amount":592,"member_info":{"hasActiveSubscription":true,"usr_type":1},"incentive_quota_section":{"window_limit_groups":[{"feature_group_name":"活动奖励","window_limits":[{"window_type":3,"total_amount":"600","used_amount":"8","end_time":` + jsonInt64(expireUnix) + `}]}]}}}`
		default:
			t.Fatalf("unexpected request: %s %s%s", req.Method, req.Host, req.Path)
			return 500, nil, `{}`
		}
	}

	cfgPath := writeTestConfig(t, t.TempDir(), "https://oapi.dingtalk.com/robot/send?access_token=demo")
	r := NewWithLogger(&http.Client{Transport: ft, Timeout: 5 * time.Second}, fakeSigner{}, nil)
	r.now = func() time.Time { return fixedNow }

	res := r.SigninAccount(context.Background(), cfgPath)
	if res.Err != nil || res.NotifyErr != nil {
		t.Fatalf("unexpected errors: err=%v notifyErr=%v", res.Err, res.NotifyErr)
	}
	if res.Event != notify.EventSigninSuccess {
		t.Fatalf("unexpected event: %s (%s)", res.Event, res.Detail)
	}
	if res.RewardAmount != 400 || res.ContinuousDays != 1 || res.TotalDays != 2 || res.TotalAmount != 600 {
		t.Fatalf("unexpected outcome numbers: %+v", res)
	}
	if !res.HasRemaining || res.RemainingAmount != 592 {
		t.Fatalf("unexpected balance: %+v", res)
	}
	if res.RewardExpireAt != "2027-01-02 03:04:05" {
		t.Fatalf("unexpected reward expiry: %q", res.RewardExpireAt)
	}
	if res.LatestRecord == "" || !strings.Contains(res.LatestRecord, "+400") {
		t.Fatalf("unexpected latest record: %q", res.LatestRecord)
	}
	if got := ft.count("/alice/ug/campaign/landing/checkin"); got != 1 {
		t.Fatalf("expected exactly one check-in claim, got %d", got)
	}
	if got := ft.count("/alice/ug/campaign/landing/report"); got != 1 {
		t.Fatalf("expected one landing report, got %d", got)
	}
	if got := ft.count("/alice/ug/campaign/v3/detail/"); got != 2 {
		t.Fatalf("expected detail before and after claim, got %d", got)
	}
	checkinReq, ok := ft.last("/alice/ug/campaign/landing/checkin")
	if !ok || !strings.Contains(checkinReq.Query, "a_bogus=FAKE") {
		t.Fatalf("checkin request was not signed: %+v", checkinReq)
	}

	if dingPayload.MsgType != "markdown" {
		t.Fatalf("notification not sent: %+v", dingPayload)
	}
	text := dingPayload.Markdown.Text
	for _, want := range []string{"签到成功", "测试账号", "+400", "592", "2027-01-02 03:04:05", "+400"} {
		if !strings.Contains(text, want) {
			t.Errorf("notification missing %q:\n%s", want, text)
		}
	}
}

func TestSigninAccountAlreadySignedSkipsClaim(t *testing.T) {
	fixedNow := time.Date(2026, 1, 2, 3, 4, 5, 0, time.Local)
	var dingText string
	ft := &fakeTransport{}
	ft.handler = func(req recordedRequest) (int, map[string]string, string) {
		if req.Host == "oapi.dingtalk.com" {
			var payload struct {
				Markdown struct {
					Text string `json:"text"`
				} `json:"markdown"`
			}
			_ = json.Unmarshal([]byte(req.Body), &payload)
			dingText = payload.Markdown.Text
			return 200, nil, `{"errcode":0,"errmsg":"ok"}`
		}
		if req.Host == "accounts.doubao.com" {
			return 200, map[string]string{"Set-Cookie": "sessionid=sess123; Path=/; Domain=.doubao.com"}, `{"message":"success","data":{"error_code":0}}`
		}
		switch req.Path {
		case "/alice/user/launch":
			return 200, nil, `{"code":0,"data":{"config":{"web_id":"1234567890123456789"}}}`
		case "/alice/ug/campaign/v3/detail/":
			return 200, nil, `{"code":0,"data":{"progress":{"total_amount":600},"tasks":[{"campaign_code":"daily_signin","task_kind":"daily_signin","task_status":3,"daily_checkin":{"checked_in_today":true,"continuous_days":1,"last_checkin_date":"2026-01-02","reward":{"reward_amount":400,"reward_type":"quota_grant"},"reward_status":3,"total_days":2}}]}}`
		case "/alice/commerce/sale/subscription/quota/summary/":
			return 200, nil, `{"code":0,"data":{"quota_remaining_amount":592}}`
		case "/alice/ug/campaign/quota/records/":
			return 200, nil, `{"code":0,"data":{"records":[]}}`
		default:
			t.Fatalf("unexpected request in already-signed flow: %s %s", req.Method, req.Path)
			return 500, nil, `{}`
		}
	}
	cfgPath := writeTestConfig(t, t.TempDir(), "https://oapi.dingtalk.com/robot/send?access_token=demo")
	r := NewWithLogger(&http.Client{Transport: ft, Timeout: 5 * time.Second}, fakeSigner{}, nil)
	r.now = func() time.Time { return fixedNow }

	res := r.SigninAccount(context.Background(), cfgPath)
	if res.Err != nil || res.NotifyErr != nil {
		t.Fatalf("unexpected errors: err=%v notifyErr=%v", res.Err, res.NotifyErr)
	}
	if res.Event != notify.EventAlreadySigned {
		t.Fatalf("expected already_signed, got %s (%s)", res.Event, res.Detail)
	}
	if got := ft.count("/alice/ug/campaign/landing/checkin"); got != 0 {
		t.Fatalf("already signed account must not submit claim, got %d", got)
	}
	if !strings.Contains(dingText, "今日已签到") || !strings.Contains(dingText, "592") {
		t.Fatalf("unexpected notification:\n%s", dingText)
	}
}

func TestSigninAccountAuthExpiredNotifies(t *testing.T) {
	var dingText string
	ft := &fakeTransport{}
	ft.handler = func(req recordedRequest) (int, map[string]string, string) {
		if req.Host == "oapi.dingtalk.com" {
			var payload struct {
				Markdown struct {
					Text string `json:"text"`
				} `json:"markdown"`
			}
			_ = json.Unmarshal([]byte(req.Body), &payload)
			dingText = payload.Markdown.Text
			return 200, nil, `{"errcode":0,"errmsg":"ok"}`
		}
		if req.Host == "accounts.doubao.com" {
			return 200, nil, `{"message":"error","data":{"error_code":23,"description":"session expired"}}`
		}
		t.Fatalf("unexpected signed request after heartbeat failure: %s", req.Path)
		return 500, nil, `{}`
	}
	cfgPath := writeTestConfig(t, t.TempDir(), "https://oapi.dingtalk.com/robot/send?access_token=demo")
	r := NewWithLogger(&http.Client{Transport: ft, Timeout: 5 * time.Second}, fakeSigner{}, nil)
	res := r.SigninAccount(context.Background(), cfgPath)
	if res.Event != notify.EventAuthExpired {
		t.Fatalf("expected auth_expired, got %s", res.Event)
	}
	if !errors.Is(res.Err, doubao.ErrAuthExpired) {
		t.Fatalf("expected ErrAuthExpired, got %v", res.Err)
	}
	if res.NotifyErr != nil {
		t.Fatalf("notification error: %v", res.NotifyErr)
	}
	if !strings.Contains(dingText, "登录凭据已失效") {
		t.Fatalf("unexpected notification:\n%s", dingText)
	}
}

func jsonInt64(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
