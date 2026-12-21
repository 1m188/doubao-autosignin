package doubao

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestMapQRStatus(t *testing.T) {
	cases := map[string]string{
		"new":       "waiting",
		"waiting":   "waiting",
		"0":         "waiting",
		"1":         "waiting",
		"scanned":   "scanned",
		"scanning":  "scanned",
		"2":         "scanned",
		"5":         "scanned",
		"confirmed": "confirmed",
		"success":   "confirmed",
		"3":         "confirmed",
		"6":         "confirmed",
		"expired":   "expired",
		"4":         "expired",
		"7":         "expired",
		"refused":   "refused",
		"8":         "refused",
	}
	for raw, want := range cases {
		if got := mapQRStatus(raw); got != want {
			t.Errorf("mapQRStatus(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestIsExpiredDescription(t *testing.T) {
	for _, s := range []string{"qr code expired", "二维码已过期", "token expire", "已失效"} {
		if !isExpiredDescription(s) {
			t.Errorf("expected expired for %q", s)
		}
	}
	for _, s := range []string{"", "invalid csrf token", "非法请求"} {
		if isExpiredDescription(s) {
			t.Errorf("did not expect expired for %q", s)
		}
	}
}

func TestResolveLoginRedirect(t *testing.T) {
	lc := &LoginClient{}
	if got := lc.resolveLoginRedirect("https://www.doubao.com/chat/?a=1"); got != "https://www.doubao.com/chat/?a=1" {
		t.Fatalf("absolute URL changed: %q", got)
	}
	if got := lc.resolveLoginRedirect("/passport/web/callback/?ticket=1"); got != AccountsBaseURL+"/passport/web/callback/?ticket=1" {
		t.Fatalf("relative URL resolved wrong: %q", got)
	}
	if got := lc.resolveLoginRedirect(""); got != "" {
		t.Fatalf("empty URL should stay empty: %q", got)
	}
}

func TestQRLoginFlowWithMockServer(t *testing.T) {
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/chat/":
			http.SetCookie(w, &http.Cookie{Name: "ttwid", Value: "tw123", Path: "/"})
			http.SetCookie(w, &http.Cookie{Name: "odin_tt", Value: "odin123", Path: "/"})
			_, _ = w.Write([]byte("ok"))
		case "/passport/web/get_qrcode/":
			if r.URL.Query().Get("aid") != loginWebAid || r.URL.Query().Get("device_platform") != "web" {
				t.Errorf("unexpected get_qrcode query: %s", r.URL.RawQuery)
			}
			http.SetCookie(w, &http.Cookie{Name: "passport_csrf_token", Value: "csrf123", Path: "/"})
			_ = json.NewEncoder(w).Encode(map[string]any{
				"message": "success",
				"data": map[string]any{
					"error_code":       0,
					"token":            "tok123_lf",
					"qrcode":           "data:image/png;base64,AAAA",
					"qrcode_index_url": srvURL + "/flow-account/scan-login?token=tok123_lf",
					"expire_time":      time.Now().Add(time.Minute).Unix(),
				},
			})
		case "/passport/web/check_qrconnect/":
			if r.Header.Get("x-tt-passport-csrf-token") != "csrf123" {
				t.Errorf("missing/wrong csrf header: %q", r.Header.Get("x-tt-passport-csrf-token"))
			}
			if r.URL.Query().Get("token") != "tok123_lf" {
				t.Errorf("unexpected token query: %s", r.URL.RawQuery)
			}
			if ck, err := r.Cookie("passport_csrf_token"); err != nil || ck.Value != "csrf123" {
				t.Errorf("csrf cookie not sent: %v %v", ck, err)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"message": "success",
				"data": map[string]any{
					"error_code":   0,
					"status":       "confirmed",
					"redirect_url": "/login/callback?ticket=abc",
				},
			})
		case "/login/callback":
			http.SetCookie(w, &http.Cookie{Name: "sid_guard", Value: "sg_mock_value", Path: "/", MaxAge: 3600})
			http.SetCookie(w, &http.Cookie{Name: "sessionid", Value: "sess_mock", Path: "/"})
			http.Redirect(w, r, "/chat/", http.StatusFound)
		case "/passport/account/info/v2/":
			_, _ = w.Write([]byte(`{"message":"success","data":{"user_id":1234567890123456789}}`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.String())
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar: %v", err)
	}
	rec := &cookieRecorder{base: http.DefaultTransport, seen: map[string]*http.Cookie{}}
	hc := &http.Client{Timeout: 5 * time.Second, Jar: jar, Transport: rec}
	lc := &LoginClient{HTTP: hc, Jar: jar, Recorder: rec, baseURL: srv.URL, accountsBaseURL: srv.URL}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	start, err := lc.StartQRLogin(ctx)
	if err != nil {
		t.Fatalf("StartQRLogin failed: %v", err)
	}
	if start.Token != "tok123_lf" || start.CSRFToken != "csrf123" || start.QRCodeIndexURL == "" || start.ExpireAt.Before(time.Now()) {
		t.Fatalf("unexpected start result: %+v", start)
	}

	poll, err := lc.PollQRLogin(ctx, start.Token)
	if err != nil {
		t.Fatalf("PollQRLogin failed: %v", err)
	}
	if poll.Status != "confirmed" || poll.RawStatus != "confirmed" || poll.RedirectURL != "/login/callback?ticket=abc" {
		t.Fatalf("unexpected poll result: %+v", poll)
	}

	res, err := lc.CompleteQRLogin(ctx, poll)
	if err != nil {
		t.Fatalf("CompleteQRLogin failed: %v", err)
	}
	if res.Auth.SidGuard != "sg_mock_value" || res.Auth.Ttwid != "tw123" || res.Auth.OdinTT != "odin123" || res.Auth.PassportCSRFToken != "csrf123" {
		t.Fatalf("unexpected auth cookies: %+v", res.Auth)
	}
	if res.UserID != "1234567890123456789" {
		t.Fatalf("unexpected user id: %q", res.UserID)
	}
	if res.SessionID != "sess_mock" {
		t.Fatalf("unexpected session id: %q", res.SessionID)
	}
	if res.Auth.ExpiresAt == "" {
		t.Fatal("expected sid_guard expiry to be recorded")
	}
	exp, err := time.Parse(time.RFC3339, res.Auth.ExpiresAt)
	if err != nil {
		t.Fatalf("parse expires_at %q: %v", res.Auth.ExpiresAt, err)
	}
	if d := time.Until(exp); d < 30*time.Minute || d > 2*time.Hour {
		t.Fatalf("unexpected sid_guard expiry duration: %s (%s)", d, res.Auth.ExpiresAt)
	}
}

type fakeLoginSigner struct {
	lastMethod string
	lastCookie string
	calls      int
}

func (f *fakeLoginSigner) SignRequest(method, rawURL, cookieString string) (string, error) {
	f.calls++
	f.lastMethod = method
	f.lastCookie = cookieString
	return rawURL + "&a_bogus=FAKE", nil
}

func TestPollQRLoginErrorHandlingAndSigning(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := r.URL.Query().Get("token")
		if r.URL.Query().Get("ts") == "" || r.URL.Query().Get("aid") != loginWebAid {
			t.Errorf("missing official poll params: %s", r.URL.RawQuery)
		}
		switch token {
		case "rate":
			_, _ = w.Write([]byte(`{"data":{"error_code":7,"description":"访问太频繁，请稍后再试"}}`))
		case "busy":
			_, _ = w.Write([]byte(`{"data":{"error_code":2156,"description":"服务繁忙"},"message":"error"}`))
		case "mfa":
			_, _ = w.Write([]byte(`{"data":{"error_code":2046,"description":"需要二次验证"}}`))
		case "bad":
			_, _ = w.Write([]byte(`{"data":{"error_code":2035,"description":"非法请求"}}`))
		case "ok":
			if r.URL.Query().Get("a_bogus") != "FAKE" {
				t.Errorf("poll request is not signed: %s", r.URL.RawQuery)
			}
			if r.Header.Get("x-tt-passport-csrf-token") != "csrf123" {
				t.Errorf("missing csrf header: %q", r.Header.Get("x-tt-passport-csrf-token"))
			}
			_, _ = w.Write([]byte(`{"data":{"error_code":0,"status":"confirmed","redirect_url":"https://www.doubao.com/cb"}}`))
		default:
			t.Errorf("unexpected token %q", token)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	jar, _ := cookiejar.New(nil)
	u, _ := url.Parse(srv.URL + "/")
	jar.SetCookies(u, []*http.Cookie{{Name: "passport_csrf_token", Value: "csrf123", Path: "/"}})
	rec := &cookieRecorder{base: http.DefaultTransport, seen: map[string]*http.Cookie{}}
	fs := &fakeLoginSigner{}
	lc := &LoginClient{
		HTTP:            &http.Client{Timeout: 5 * time.Second, Jar: jar, Transport: rec},
		Jar:             jar,
		Recorder:        rec,
		signer:          fs,
		baseURL:         srv.URL,
		accountsBaseURL: srv.URL,
	}
	ctx := context.Background()

	if _, err := lc.PollQRLogin(ctx, "rate"); !errors.Is(err, ErrQRRateLimited) {
		t.Fatalf("expected ErrQRRateLimited, got %v", err)
	}
	busy, err := lc.PollQRLogin(ctx, "busy")
	if err != nil || busy.Status != "busy" || busy.ErrorCode != 2156 {
		t.Fatalf("unexpected busy result: %+v err=%v", busy, err)
	}
	var apiErr *QRAPIError
	if _, err := lc.PollQRLogin(ctx, "mfa"); !errors.As(err, &apiErr) || apiErr.Code != 2046 {
		t.Fatalf("expected QRAPIError 2046, got %v", err)
	}
	if _, err := lc.PollQRLogin(ctx, "bad"); !errors.As(err, &apiErr) || apiErr.Code != 2035 {
		t.Fatalf("expected QRAPIError 2035, got %v", err)
	}
	res, err := lc.PollQRLogin(ctx, "ok")
	if err != nil || res.Status != "confirmed" || res.RedirectURL != "https://www.doubao.com/cb" {
		t.Fatalf("unexpected confirmed result: %+v err=%v", res, err)
	}
	if fs.lastMethod != http.MethodGet || !strings.Contains(fs.lastCookie, "passport_csrf_token=csrf123") || !strings.Contains(fs.lastCookie, "msToken=") {
		t.Fatalf("unexpected signer input: method=%s cookie=%s", fs.lastMethod, fs.lastCookie)
	}
}
