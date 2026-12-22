package doubao

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"doubao-autosignin/internal/config"
)

type capturingBodySigner struct {
	urls    []string
	cookies []string
	bodies  []string
}

func (s *capturingBodySigner) SignURL(rawURL, cookieString string) (string, error) {
	s.urls = append(s.urls, rawURL)
	s.cookies = append(s.cookies, cookieString)
	s.bodies = append(s.bodies, "")
	return rawURL + "&a_bogus=TEST", nil
}

func (s *capturingBodySigner) SignRequestWithBody(method, rawURL, cookieString, body string) (string, error) {
	s.urls = append(s.urls, rawURL)
	s.cookies = append(s.cookies, cookieString)
	s.bodies = append(s.bodies, body)
	return rawURL + "&a_bogus=BODY", nil
}

func TestSignedRequestUsesBodyMsTokenAndWebIdentity(t *testing.T) {
	var reqs []*http.Request
	var reqBodies []string
	signer := &capturingBodySigner{}

	client := NewClient(&http.Client{
		Timeout: 5 * time.Second,
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			body := ""
			if req.Body != nil {
				buf := make([]byte, 4096)
				n, _ := req.Body.Read(buf)
				body = string(buf[:n])
			}
			reqs = append(reqs, req)
			reqBodies = append(reqBodies, body)
			switch req.URL.Path {
			case "/alice/ug/campaign/v3/detail/":
				return makeResponse(200, `{"code":0,"data":{"tasks":[]}}`, map[string]string{"x-ms-token": "tok-from-detail"}), nil
			case "/alice/user/launch":
				return makeResponse(200, `{"code":0,"data":{"config":{"web_id":7721612651164763682}}}`, map[string]string{"x-ms-token": "tok-from-launch"}), nil
			case "/alice/commerce/sale/subscription/quota/summary/":
				return makeResponse(200, `{"code":0,"data":{"quota_remaining_amount":590}}`, map[string]string{"x-ms-token": "tok-from-summary"}), nil
			default:
				t.Fatalf("unexpected path %s", req.URL.Path)
				return nil, nil
			}
		}),
	}, signer, config.AuthConfig{SidGuard: "sg_test"}, nil)

	ctx := context.Background()
	if _, err := client.GetCampaignDetail(ctx); err != nil {
		t.Fatalf("detail: %v", err)
	}
	if _, err := client.LoadWebIdentity(ctx); err != nil {
		t.Fatalf("launch: %v", err)
	}
	summary, err := client.GetQuotaSummary(ctx)
	if err != nil || summary.QuotaRemainingAmount != 590 {
		t.Fatalf("summary: %+v err=%v", summary, err)
	}

	if len(reqs) != 3 || len(signer.bodies) != 3 {
		t.Fatalf("unexpected request count: %d", len(reqs))
	}
	if signer.bodies[0] != `{"campaign_group_code":"pc_incentive_task_mvp_v3"}` || reqBodies[0] != signer.bodies[0] {
		t.Fatalf("detail signing body mismatch: signed=%q sent=%q", signer.bodies[0], reqBodies[0])
	}
	if signer.bodies[1] != `{}` || reqBodies[1] != `{}` {
		t.Fatalf("launch body mismatch: signed=%q sent=%q", signer.bodies[1], reqBodies[1])
	}
	if signer.bodies[2] != `{"product_line":"membership"}` || reqBodies[2] != signer.bodies[2] {
		t.Fatalf("quota signing body mismatch: signed=%q sent=%q", signer.bodies[2], reqBodies[2])
	}

	// msToken returned by detail must be used for launch's query and cookie.
	launchURL, _ := url.Parse(signer.urls[1])
	if launchURL.Query().Get("msToken") != "tok-from-detail" {
		t.Fatalf("launch did not use refreshed msToken: %s", signer.urls[1])
	}
	if !strings.Contains(reqs[1].Header.Get("Cookie"), "msToken=tok-from-detail") {
		t.Fatalf("launch cookie missing refreshed msToken: %s", reqs[1].Header.Get("Cookie"))
	}
	if !strings.Contains(signer.cookies[1], "msToken=tok-from-detail") {
		t.Fatalf("signer cookie missing refreshed msToken: %s", signer.cookies[1])
	}

	// After launch, web_id/tea_uuid come from the account's real launch data.
	quotaURL, _ := url.Parse(signer.urls[2])
	q := quotaURL.Query()
	if q.Get("web_id") != "7721612651164763682" || q.Get("tea_uuid") != "7721612651164763682" {
		t.Fatalf("web identity not applied: web_id=%q tea_uuid=%q", q.Get("web_id"), q.Get("tea_uuid"))
	}
	if q.Get("msToken") != "tok-from-launch" || q.Get("aid") != WebAid || q.Get("doubao_device_platform") != "web" {
		t.Fatalf("unexpected quota query: %s", signer.urls[2])
	}
}
