package doubao

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"doubao-autosignin/internal/config"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

type fakeSigner struct{}

func (fakeSigner) SignURL(rawURL, _ string) (string, error) {
	sep := "?"
	if strings.Contains(rawURL, "?") {
		sep = "&"
	}
	return rawURL + sep + "a_bogus=FAKE", nil
}

func makeResponse(status int, body string, headers map[string]string) *http.Response {
	h := http.Header{}
	for k, v := range headers {
		h.Set(k, v)
	}
	if h.Get("Content-Type") == "" {
		h.Set("Content-Type", "application/json")
	}
	return &http.Response{
		StatusCode: status,
		Header:     h,
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func newTestClient(rt roundTripFunc) *Client {
	auth := config.AuthConfig{SidGuard: "sg_test", Ttwid: "ttwid_test", DeviceID: "1234567890123456"}
	hc := &http.Client{Transport: rt, Timeout: 5 * time.Second}
	return NewClient(hc, fakeSigner{}, auth, nil)
}

func TestHeartbeatAndSignedRequest(t *testing.T) {
	var beatCookie, aliceCookie, aliceURL, aliceHeader string
	var beatSeen, aliceSeen bool

	client := newTestClient(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/passport/token/beat/web/":
			beatSeen = true
			beatCookie = req.Header.Get("Cookie")
			return makeResponse(200, `{"message":"success","data":{"error_code":0}}`, map[string]string{
				"Set-Cookie": "sessionid=sess123; Path=/; Domain=.doubao.com; HttpOnly",
			}), nil
		case "/alice/ug/campaign/v3/detail/":
			aliceSeen = true
			aliceCookie = req.Header.Get("Cookie")
			aliceURL = req.URL.String()
			aliceHeader = req.Header.Get("Agw-Js-Conv")
			if req.Header.Get("Origin") != BaseURL {
				t.Errorf("unexpected origin: %q", req.Header.Get("Origin"))
			}
			return makeResponse(200, `{"code":0,"msg":"success","data":{"campaign_code":"pc_incentive_task_mvp_v3","progress":{"total_amount":600},"tasks":[{"campaign_code":"daily_signin","task_kind":"daily_signin","task_status":3,"daily_checkin":{"checked_in_today":true,"continuous_days":1,"last_checkin_date":"2026-01-02","reward":{"reward_amount":400,"reward_type":"quota"},"reward_status":3,"total_days":2}}]}}`, nil), nil
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	session, err := client.Heartbeat(context.Background())
	if err != nil {
		t.Fatalf("Heartbeat failed: %v", err)
	}
	if !beatSeen || beatCookie != "sid_guard=sg_test" {
		t.Fatalf("unexpected heartbeat cookie: %q", beatCookie)
	}
	if session["sessionid"] != "sess123" {
		t.Fatalf("unexpected session: %+v", session)
	}

	detail, err := client.GetCampaignDetail(context.Background())
	if err != nil {
		t.Fatalf("GetCampaignDetail failed: %v", err)
	}
	if !aliceSeen {
		t.Fatal("detail request not sent")
	}
	for _, want := range []string{"a_bogus=FAKE", "msToken=", "aid=497858", "doubao_device_platform=web", "device_id=&", "web_id=", "tea_uuid="} {
		if !strings.Contains(aliceURL, want) {
			t.Fatalf("signed URL missing expected param %q: %s", want, aliceURL)
		}
	}
	parsedURL, err := url.Parse(aliceURL)
	if err != nil {
		t.Fatalf("parse signed URL: %v", err)
	}
	q := parsedURL.Query()
	if q.Get("web_id") == "" || q.Get("web_id") != q.Get("tea_uuid") {
		t.Fatalf("web_id and tea_uuid must be equal: web_id=%q tea_uuid=%q", q.Get("web_id"), q.Get("tea_uuid"))
	}
	for _, want := range []string{"sid_guard=sg_test", "sessionid=sess123", "msToken=", "ttwid=ttwid_test"} {
		if !strings.Contains(aliceCookie, want) {
			t.Errorf("cookie missing %q: %s", want, aliceCookie)
		}
	}
	if aliceHeader != "str" {
		t.Errorf("unexpected Agw-Js-Conv header: %q", aliceHeader)
	}
	task := detail.DailySignin()
	if task == nil || task.DailyCheckIn == nil || !task.DailyCheckIn.CheckedInToday {
		t.Fatalf("unexpected detail: %+v", detail)
	}
	if detail.Progress.TotalAmount != 600 || task.DailyCheckIn.Reward.RewardAmount != 400 || task.DailyCheckIn.TotalDays != 2 {
		t.Fatalf("unexpected detail values: %+v", detail)
	}
}

func TestAuthExpiredSignals(t *testing.T) {
	t.Run("heartbeat error_code", func(t *testing.T) {
		client := newTestClient(func(req *http.Request) (*http.Response, error) {
			return makeResponse(200, `{"message":"error","data":{"error_code":23,"description":"session expired"}}`, nil), nil
		})
		_, err := client.Heartbeat(context.Background())
		if !errors.Is(err, ErrAuthExpired) {
			t.Fatalf("expected ErrAuthExpired, got %v", err)
		}
	})

	t.Run("http 401", func(t *testing.T) {
		client := newTestClient(func(req *http.Request) (*http.Response, error) {
			return makeResponse(401, `{"code":710012001}`, nil), nil
		})
		_, err := client.GetCampaignDetail(context.Background())
		if !errors.Is(err, ErrAuthExpired) {
			t.Fatalf("expected ErrAuthExpired, got %v", err)
		}
	})

	t.Run("agw login header", func(t *testing.T) {
		client := newTestClient(func(req *http.Request) (*http.Response, error) {
			return makeResponse(200, `{"code":0,"data":{}}`, map[string]string{"x-tt-agw-login": "0"}), nil
		})
		_, err := client.GetCampaignDetail(context.Background())
		if !errors.Is(err, ErrAuthExpired) {
			t.Fatalf("expected ErrAuthExpired, got %v", err)
		}
	})

	t.Run("business code", func(t *testing.T) {
		client := newTestClient(func(req *http.Request) (*http.Response, error) {
			return makeResponse(200, `{"code":710012001,"msg":"login required"}`, nil), nil
		})
		_, err := client.GetCampaignDetail(context.Background())
		if !errors.Is(err, ErrAuthExpired) {
			t.Fatalf("expected ErrAuthExpired, got %v", err)
		}
	})
}

func TestFlexTypesAndExpirySearch(t *testing.T) {
	var summary QuotaSummary
	if err := json.Unmarshal([]byte(`{"quota_remaining_amount":"592","member_info":{"hasActiveSubscription":true,"usr_type":1}}`), &summary); err != nil {
		t.Fatalf("unmarshal summary: %v", err)
	}
	if summary.QuotaRemainingAmount != 592 || !summary.MemberInfo.HasActiveSubscription {
		t.Fatalf("unexpected summary: %+v", summary)
	}

	var records QuotaRecords
	if err := json.Unmarshal([]byte(`{"records":[{"amount":400,"create_time_ms":1700000000000,"task_code":"daily_signin","task_name":"每日签到","record_id":1}],"has_more":false}`), &records); err != nil {
		t.Fatalf("unmarshal records: %v", err)
	}
	latest := records.LatestDailySigninRecord()
	if latest == nil || latest.Amount != "400" || latest.RecordID != "1" {
		t.Fatalf("unexpected record: %+v", latest)
	}

	var withWindow QuotaSummary
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.Local)
	end := time.Date(2027, 1, 2, 3, 4, 5, 0, time.Local).Unix()
	if err := json.Unmarshal([]byte(`{"incentive_quota_section":{"window_limit_groups":[{"feature_group_name":"活动奖励","window_limits":[{"window_type":3,"total_amount":"600","used_amount":"8","end_time":`+jsonInt64(end)+`},{"window_type":3,"end_time":`+jsonInt64(now.Add(-time.Hour).Unix())+`}]}]}}`), &withWindow); err != nil {
		t.Fatalf("unmarshal window summary: %v", err)
	}
	if got := withWindow.IncentiveExpiry(now); got != "2027-01-02 03:04:05" {
		t.Fatalf("unexpected incentive expiry: %q", got)
	}

	raw := map[string]any{
		"entitlements": []any{
			map[string]any{"name": "a", "valid_end_time": float64(1798732799)},
		},
	}
	if got := FindExpiryFromAny(raw); got == "" {
		t.Fatal("expected expiry found")
	}
	if got := FindExpiryFromAny(map[string]any{"x": "no expiry"}); got != "" {
		t.Fatalf("unexpected expiry: %q", got)
	}
}

func jsonInt64(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
