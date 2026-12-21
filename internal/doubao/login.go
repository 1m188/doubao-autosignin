package doubao

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"time"

	"doubao-autosignin/internal/config"
)

const loginNextURL = "https://www.doubao.com/chat/"

// LoginClient bundles the HTTP client, cookie jar and Set-Cookie recorder for QR login.
type LoginClient struct {
	HTTP     *http.Client
	Jar      http.CookieJar
	Recorder *cookieRecorder

	// Optional overrides for tests; empty means the production constants.
	baseURL         string
	accountsBaseURL string
}

func (lc *LoginClient) base() string {
	if lc.baseURL != "" {
		return lc.baseURL
	}
	return BaseURL
}

func (lc *LoginClient) accountsBase() string {
	if lc.accountsBaseURL != "" {
		return lc.accountsBaseURL
	}
	return AccountsBaseURL
}

type cookieRecorder struct {
	base http.RoundTripper
	mu   sync.Mutex
	seen map[string]*http.Cookie
}

func (r *cookieRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := r.base.RoundTrip(req)
	if err == nil && resp != nil {
		for _, ck := range resp.Cookies() {
			if ck.Name == "" {
				continue
			}
			r.mu.Lock()
			r.seen[ck.Name] = ck
			r.mu.Unlock()
		}
	}
	return resp, err
}

func (r *cookieRecorder) cookie(name string) *http.Cookie {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.seen[name]
}

// NewLoginClient creates an isolated cookie-jar HTTP client for one QR login attempt.
func NewLoginClient() (*LoginClient, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	rec := &cookieRecorder{base: http.DefaultTransport, seen: map[string]*http.Cookie{}}
	hc := &http.Client{
		Timeout:   20 * time.Second,
		Jar:       jar,
		Transport: rec,
	}
	return &LoginClient{HTTP: hc, Jar: jar, Recorder: rec}, nil
}

func loginHeaders(req *http.Request) {
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	req.Header.Set("Referer", BaseURL+"/")
	req.Header.Set("Origin", BaseURL)
}

func loginCommonParams(next string) url.Values {
	v := url.Values{}
	v.Set("aid", Aid)
	v.Set("app_name", "doubao")
	v.Set("device_platform", "web")
	v.Set("account_sdk_source", "web")
	v.Set("language", "zh")
	v.Set("sdk_version", "2.2.11-doubao.0")
	v.Set("passport_jssdk_version", "4.4.6")
	v.Set("passport_jssdk_type", "normal")
	v.Set("next", next)
	v.Set("need_logo", "false")
	v.Set("is_new_login", "1")
	v.Set("need_short_url", "false")
	return v
}

type QRLoginStart struct {
	Token          string
	QRCodeIndexURL string
	QRCodeDataURI  string
	ExpireAt       time.Time
	CSRFToken      string
}

type qrCodeResponse struct {
	Message string `json:"message"`
	Data    struct {
		ErrorCode      int    `json:"error_code"`
		Description    string `json:"description"`
		Token          string `json:"token"`
		QRCode         string `json:"qrcode"`
		QRCodeIndexURL string `json:"qrcode_index_url"`
		ExpireTime     int64  `json:"expire_time"`
	} `json:"data"`
}

func getCookieFromJar(jar http.CookieJar, rawURL, name string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	for _, ck := range jar.Cookies(u) {
		if ck.Name == name {
			return ck.Value
		}
	}
	return ""
}

// StartQRLogin initiates a passport QR login session and returns the URL/token.
func (lc *LoginClient) StartQRLogin(ctx context.Context) (*QRLoginStart, error) {
	// Warm up the main site so ttwid/other base cookies can be collected.
	if req, err := http.NewRequestWithContext(ctx, http.MethodGet, lc.base()+"/", nil); err == nil {
		loginHeaders(req)
		if resp, err := lc.HTTP.Do(req); err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 512<<10))
			_ = resp.Body.Close()
		}
	}

	endpoint := lc.accountsBase() + "/passport/web/get_qrcode/?" + loginCommonParams(loginNextURL).Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("build get_qrcode request: %w", err)
	}
	loginHeaders(req)
	resp, err := lc.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("get_qrcode request failed: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, fmt.Errorf("read get_qrcode response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("get_qrcode returned HTTP %d", resp.StatusCode)
	}
	var parsed qrCodeResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("get_qrcode returned invalid JSON: %w", err)
	}
	if parsed.Data.ErrorCode != 0 || parsed.Data.Token == "" {
		return nil, fmt.Errorf("get_qrcode failed: error_code=%d description=%s", parsed.Data.ErrorCode, parsed.Data.Description)
	}
	expireAt := time.Now().Add(4 * time.Minute)
	if parsed.Data.ExpireTime > 0 {
		expireAt = time.Unix(parsed.Data.ExpireTime, 0)
	}
	csrf := getCookieFromJar(lc.Jar, lc.accountsBase()+"/", "passport_csrf_token")
	if csrf == "" {
		csrf = getCookieFromJar(lc.Jar, lc.base()+"/", "passport_csrf_token")
	}
	return &QRLoginStart{
		Token:          parsed.Data.Token,
		QRCodeIndexURL: parsed.Data.QRCodeIndexURL,
		QRCodeDataURI:  parsed.Data.QRCode,
		ExpireAt:       expireAt,
		CSRFToken:      csrf,
	}, nil
}

type QRPollResult struct {
	RawStatus   string
	Status      string // waiting | scanned | confirmed | expired | refused
	RedirectURL string
	ErrorCode   int
	Description string
}

type qrPollResponse struct {
	Message string `json:"message"`
	Data    struct {
		ErrorCode   int             `json:"error_code"`
		Description string          `json:"description"`
		Status      json.RawMessage `json:"status"`
		RedirectURL string          `json:"redirect_url"`
		Extra       json.RawMessage `json:"extra"`
	} `json:"data"`
}

func rawStatusString(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return ""
	}
	if strings.HasPrefix(s, `"`) {
		var str string
		if err := json.Unmarshal(raw, &str); err == nil {
			return strings.TrimSpace(str)
		}
	}
	return strings.Trim(s, `"`)
}

func mapQRStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "new", "waiting":
		return "waiting"
	// Numeric values follow the older passport protocol: 1=scanned,
	// 2=expired, 3=confirmed. Current Doubao responses use the strings above.
	case "scanned", "scanning", "1":
		return "scanned"
	case "confirmed", "success", "3":
		return "confirmed"
	case "expired", "2", "4":
		return "expired"
	case "refused", "canceled", "cancelled", "rejected", "5":
		return "refused"
	default:
		return "waiting"
	}
}

func isExpiredDescription(desc string) bool {
	lower := strings.ToLower(desc)
	return strings.Contains(lower, "expired") || strings.Contains(lower, "expire") || strings.Contains(desc, "过期") || strings.Contains(desc, "失效")
}

// PollQRLogin polls check_qrconnect once.
func (lc *LoginClient) PollQRLogin(ctx context.Context, token string) (*QRPollResult, error) {
	csrf := getCookieFromJar(lc.Jar, lc.accountsBase()+"/", "passport_csrf_token")
	if csrf == "" {
		csrf = getCookieFromJar(lc.Jar, lc.base()+"/", "passport_csrf_token")
	}
	params := loginCommonParams(loginNextURL)
	params.Set("token", token)
	endpoint := lc.accountsBase() + "/passport/web/check_qrconnect/?" + params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("build check_qrconnect request: %w", err)
	}
	loginHeaders(req)
	if csrf != "" {
		req.Header.Set("x-tt-passport-csrf-token", csrf)
	}
	resp, err := lc.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("check_qrconnect request failed: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, fmt.Errorf("read check_qrconnect response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("check_qrconnect returned HTTP %d", resp.StatusCode)
	}
	var parsed qrPollResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("check_qrconnect returned invalid JSON: %w", err)
	}
	if parsed.Data.ErrorCode != 0 {
		if isExpiredDescription(parsed.Data.Description) {
			return &QRPollResult{
				Status:      "expired",
				ErrorCode:   parsed.Data.ErrorCode,
				Description: parsed.Data.Description,
			}, nil
		}
		return nil, fmt.Errorf("check_qrconnect failed: error_code=%d description=%s", parsed.Data.ErrorCode, parsed.Data.Description)
	}
	rawStatus := rawStatusString(parsed.Data.Status)
	status := mapQRStatus(rawStatus)
	if parsed.Data.RedirectURL != "" && status != "expired" && status != "refused" {
		status = "confirmed"
	}
	return &QRPollResult{
		RawStatus:   rawStatus,
		Status:      status,
		RedirectURL: parsed.Data.RedirectURL,
		ErrorCode:   parsed.Data.ErrorCode,
		Description: parsed.Data.Description,
	}, nil
}

// LoginResult is the persisted credential result of a successful QR login.
type LoginResult struct {
	Auth      config.AuthConfig
	UserID    string
	SessionID string
}

func (lc *LoginClient) resolveLoginRedirect(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.Contains(raw, "://") {
		return raw
	}
	base, err := url.Parse(lc.accountsBase())
	if err != nil {
		return raw
	}
	ref, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	return base.ResolveReference(ref).String()
}

// CompleteQRLogin follows the confirmation redirect and harvests login cookies from the jar.
func (lc *LoginClient) CompleteQRLogin(ctx context.Context, poll *QRPollResult) (*LoginResult, error) {
	if poll != nil && strings.TrimSpace(poll.RedirectURL) != "" {
		target := lc.resolveLoginRedirect(poll.RedirectURL)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, fmt.Errorf("build login redirect request: %w", err)
		}
		loginHeaders(req)
		resp, err := lc.HTTP.Do(req)
		if err != nil {
			return nil, fmt.Errorf("follow login redirect failed: %w", err)
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
	}
	// Visit the main site to let the session settle and collect any final cookies.
	if req, err := http.NewRequestWithContext(ctx, http.MethodGet, lc.base()+"/", nil); err == nil {
		loginHeaders(req)
		if resp, err := lc.HTTP.Do(req); err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
			_ = resp.Body.Close()
		}
	}

	cookies := map[string]string{}
	for _, rawURL := range []string{lc.base() + "/", lc.accountsBase() + "/"} {
		u, _ := url.Parse(rawURL)
		for _, ck := range lc.Jar.Cookies(u) {
			if ck.Name != "" && ck.Value != "" {
				cookies[ck.Name] = ck.Value
			}
		}
	}
	sidGuard := cookies["sid_guard"]
	if sidGuard == "" {
		return nil, fmt.Errorf("login completed but sid_guard cookie was not issued")
	}

	// Verify the login by requesting account info.
	userID := ""
	infoURL := lc.accountsBase() + "/passport/account/info/v2/?aid=" + Aid + "&device_platform=web&account_sdk_source=web&sdk_version=2.2.11-doubao.0&language=zh"
	if req, err := http.NewRequestWithContext(ctx, http.MethodGet, infoURL, nil); err == nil {
		loginHeaders(req)
		if resp, err := lc.HTTP.Do(req); err == nil {
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			_ = resp.Body.Close()
			var info struct {
				Message string `json:"message"`
				Data    struct {
					UserID     FlexString `json:"user_id"`
					UserIDStr  string     `json:"user_id_str"`
					ScreenName string     `json:"screen_name"`
				} `json:"data"`
			}
			if json.Unmarshal(raw, &info) == nil {
				if info.Data.UserIDStr != "" {
					userID = info.Data.UserIDStr
				} else {
					userID = strings.TrimSpace(string(info.Data.UserID))
				}
			}
		}
	}

	auth := config.AuthConfig{
		SidGuard:          sidGuard,
		Ttwid:             cookies["ttwid"],
		OdinTT:            cookies["odin_tt"],
		PassportCSRFToken: cookies["passport_csrf_token"],
	}
	if ck := lc.Recorder.cookie("sid_guard"); ck != nil {
		exp := ck.Expires
		if exp.IsZero() && ck.MaxAge > 0 {
			exp = time.Now().Add(time.Duration(ck.MaxAge) * time.Second)
		}
		if !exp.IsZero() {
			auth.ExpiresAt = exp.Local().Format(time.RFC3339)
		}
	}
	// Keep the short-lived sessionid only in memory for verification/error messages; not persisted.
	return &LoginResult{Auth: auth, UserID: userID, SessionID: cookies["sessionid"]}, nil
}

// VerifyAccountInfo checks the login state using a temporary client that sends all provided cookies.
func VerifyAccountInfo(ctx context.Context, cookieHeader string) (string, error) {
	endpoint := AccountsBaseURL + "/passport/account/info/v2/?aid=" + Aid + "&device_platform=web&account_sdk_source=web&sdk_version=2.2.11-doubao.0&language=zh"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	loginHeaders(req)
	req.Header.Set("Cookie", cookieHeader)
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	var info struct {
		Message string `json:"message"`
		Data    struct {
			UserID    FlexString `json:"user_id"`
			UserIDStr string     `json:"user_id_str"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &info); err != nil {
		return "", fmt.Errorf("invalid account info JSON: %w", err)
	}
	if info.Data.UserIDStr != "" {
		return info.Data.UserIDStr, nil
	}
	if uid := strings.TrimSpace(string(info.Data.UserID)); uid != "" {
		return uid, nil
	}
	return "", fmt.Errorf("account info did not contain user id: %s", bytes.TrimSpace(raw))
}
