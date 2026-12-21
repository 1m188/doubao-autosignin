package notify

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDingTalkNotifierSendSigned(t *testing.T) {
	var gotQuery string
	var gotPayload dingTalkPayload

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		if err := json.NewDecoder(r.Body).Decode(&gotPayload); err != nil {
			t.Errorf("decode body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
	}))
	defer srv.Close()

	n := NewDingTalkNotifier(srv.URL+"/robot/send?access_token=tok", "SECtestsecret", srv.Client())
	n.now = func() time.Time { return time.UnixMilli(1765156800000) }

	ts := time.Date(2026, 1, 2, 3, 4, 5, 0, time.Local)
	err := n.Send(context.Background(), Message{
		AccountName:        "主账号",
		Event:              EventSigninSuccess,
		Date:               "2026-01-02",
		RewardAmount:       400,
		RewardType:         "quota",
		RewardStatus:       3,
		ContinuousDays:     1,
		TotalDays:          2,
		TotalAmount:        600,
		RemainingAmount:    592,
		HasRemaining:       true,
		LatestRecord:       "+400 每日签到 2026-01-02 03:04:05",
		RewardExpireAt:     "2026-12-31 23:59:59",
		CredentialExpireAt: time.Date(2027, 1, 2, 3, 4, 5, 0, time.Local),
		Detail:             "签到领取成功",
		LogID:              "20260102030405TEST",
		Timestamp:          ts,
	})
	if err != nil {
		t.Fatalf("Send failed: %v", err)
	}

	if !strings.Contains(gotQuery, "timestamp=1765156800000") || !strings.Contains(gotQuery, "sign=") {
		t.Fatalf("expected signed query params, got: %s", gotQuery)
	}
	if gotPayload.MsgType != "markdown" {
		t.Fatalf("unexpected msgtype: %q", gotPayload.MsgType)
	}
	text := gotPayload.Markdown.Text
	for _, want := range []string{
		"签到成功",
		"主账号",
		"+400",
		"当前额度余额",
		"592",
		"累计签到",
		"600",
		"2026-12-31 23:59:59",
		"2027-01-02 03:04:05",
		"20260102030405TEST",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("notification missing %q:\n%s", want, text)
		}
	}
}

func TestDingTalkNotifierReportsErrCode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"errcode":310000,"errmsg":"sign not match"}`))
	}))
	defer srv.Close()

	n := NewDingTalkNotifier(srv.URL, "", srv.Client())
	err := n.Send(context.Background(), Message{AccountName: "a", Event: EventError, Detail: "boom"})
	if err == nil || !strings.Contains(err.Error(), "310000") {
		t.Fatalf("expected errcode error, got %v", err)
	}
}

func TestDingTalkNotifierEmptyWebhookIsNil(t *testing.T) {
	if n := NewDingTalkNotifier("   ", "", nil); n != nil {
		t.Fatalf("expected nil notifier, got %#v", n)
	}
}
