package doubao

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"doubao-autosignin/internal/config"
)

const (
	// The official web login page (www.doubao.com) uses aid=497858 with device_platform=web.
	// Mixing aid=582478 (desktop) with device_platform=web makes confirmation fail.
	loginWebAid  = "497858"
	loginNextURL = "https://www.doubao.com"
)

// LoginSigner signs passport request URLs (a_bogus) before they are sent.
type LoginSigner interface {
	SignRequest(method, rawURL, cookieString string) (string, error)
}

// ErrQRRateLimited means check_qrconnect is temporarily throttled (error_code=7).
var ErrQRRateLimited = errors.New("qr login temporarily rate limited")

// QRAPIError is a non-retryable business error from check_qrconnect.
type QRAPIError struct {
	Code        int
	Description string
}

func (e *QRAPIError) Error() string {
	return fmt.Sprintf("check_qrconnect failed: error_code=%d description=%s", e.Code, e.Description)
}

// LoginClient bundles the HTTP client, cookie jar and Set-Cookie recorder for QR login.
type LoginClient struct {
	HTTP     *http.Client
	Jar      http.CookieJar
	Recorder *cookieRecorder

	signer  LoginSigner
	msToken string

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
// An optional signer can be supplied to append a_bogus to passport polling requests.
func NewLoginClient(signers ...LoginSigner) (*LoginClient, error) {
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
	lc := &LoginClient{HTTP: hc, Jar: jar, Recorder: rec}
	if len(signers) > 0 {
		lc.signer = signers[0]
	}
	return lc, nil
}

func (lc *LoginClient) ensureMsToken() {
	if lc.msToken != "" || lc.Jar == nil {
		return
	}
	lc.msToken = newMsToken()
	for _, rawURL := range []string{lc.accountsBase() + "/", lc.base() + "/"} {
		u, err := url.Parse(rawURL)
		if err != nil {
			continue
		}
		lc.Jar.SetCookies(u, []*http.Cookie{{
			Name:  "msToken",
			Value: lc.msToken,
			Path:  "/",
		}})
	}
}

func (lc *LoginClient) cookieHeaderFor(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || lc.Jar == nil {
		return ""
	}
	cookies := lc.Jar.Cookies(u)
	sort.Slice(cookies, func(i, j int) bool { return cookies[i].Name < cookies[j].Name })
	parts := make([]string, 0, len(cookies))
	for _, ck := range cookies {
		if ck.Name != "" && ck.Value != "" {
			parts = append(parts, ck.Name+"="+ck.Value)
		}
	}
	return strings.Join(parts, "; ")
}

func loginHeaders(req *http.Request) {
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	req.Header.Set("Referer", BaseURL+"/")
	req.Header.Set("Origin", BaseURL)
}

func (lc *LoginClient) loginParams() url.Values {
	v := url.Values{}
	v.Set("aid", loginWebAid)
	v.Set("language", "zh")
	v.Set("next", loginNextURL)
	v.Set("is_from_ttaccountsdk", "1")
	v.Set("passport_jssdk_version", "4.4.6")
	v.Set("passport_jssdk_type", "normal")
	v.Set("account_app_language", "zh-CN")
	v.Set("multi_login", "1")
	v.Set("account_sdk_source", "web")
	v.Set("device_platform", "web")
	v.Set("os_type", "1")
	v.Set("terminal_type", "2")
	v.Set("ts", strconv.FormatInt(time.Now().Unix(), 10))
	if lc.msToken != "" {
		v.Set("msToken", lc.msToken)
	}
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
		Base64Image    string `json:"base64_image"`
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
	lc.ensureMsToken()
	// Warm up the main site like a real browser so ttwid/odin_tt and other
	// device cookies are bound to this session before requesting a QR code.
	if req, err := http.NewRequestWithContext(ctx, http.MethodGet, lc.base()+"/chat/", nil); err == nil {
		loginHeaders(req)
		if resp, err := lc.HTTP.Do(req); err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 512<<10))
			_ = resp.Body.Close()
		}
	}

	endpoint := lc.accountsBase() + "/passport/web/get_qrcode/?" + lc.loginParams().Encode()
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
	expireAt := time.Now().Add(60 * time.Second)
	if parsed.Data.ExpireTime > 0 {
		expireAt = time.Unix(parsed.Data.ExpireTime, 0)
	}
	qrData := parsed.Data.QRCode
	if qrData == "" {
		qrData = parsed.Data.Base64Image
	}
	csrf := getCookieFromJar(lc.Jar, lc.accountsBase()+"/", "passport_csrf_token")
	if csrf == "" {
		csrf = getCookieFromJar(lc.Jar, lc.base()+"/", "passport_csrf_token")
	}
	return &QRLoginStart{
		Token:          parsed.Data.Token,
		QRCodeIndexURL: parsed.Data.QRCodeIndexURL,
		QRCodeDataURI:  qrData,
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
	case "new", "waiting", "0", "1":
		return "waiting"
	case "scanned", "scanning", "2", "5":
		return "scanned"
	case "confirmed", "success", "3", "6":
		return "confirmed"
	case "expired", "expire", "timeout", "4", "7":
		return "expired"
	case "refused", "canceled", "cancelled", "rejected", "8":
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
	lc.ensureMsToken()
	csrf := getCookieFromJar(lc.Jar, lc.accountsBase()+"/", "passport_csrf_token")
	if csrf == "" {
		csrf = getCookieFromJar(lc.Jar, lc.base()+"/", "passport_csrf_token")
	}
	params := lc.loginParams()
	params.Set("token", token)
	endpoint := lc.accountsBase() + "/passport/web/check_qrconnect/?" + params.Encode()
	if lc.signer != nil {
		signed, err := lc.signer.SignRequest(http.MethodGet, endpoint, lc.cookieHeaderFor(lc.accountsBase()+"/"))
		if err != nil {
			return nil, fmt.Errorf("sign check_qrconnect request: %w", err)
		}
		endpoint = signed
	}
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
	errorCode := parsed.Data.ErrorCode
	description := parsed.Data.Description
	if errorCode != 0 || strings.Contains(description, "访问太频繁") || strings.Contains(description, "操作频繁") {
		switch {
		case errorCode == 7 || strings.Contains(description, "访问太频繁") || strings.Contains(description, "操作频繁"):
			return nil, fmt.Errorf("%w: error_code=%d description=%s", ErrQRRateLimited, errorCode, description)
		case errorCode == 2 || errorCode == 4 || isExpiredDescription(description):
			return &QRPollResult{
				Status:      "expired",
				ErrorCode:   errorCode,
				Description: description,
			}, nil
		case errorCode == 2156 || errorCode == 2157:
			// Transient "服务繁忙" after confirmation on some accounts; keep polling.
			return &QRPollResult{
				Status:      "busy",
				ErrorCode:   errorCode,
				Description: description,
			}, nil
		case errorCode == 2046:
			return nil, &QRAPIError{Code: errorCode, Description: "需要二次验证（滑块/短信/人脸等），当前 CLI 不支持"}
		default:
			return nil, &QRAPIError{Code: errorCode, Description: description}
		}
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
		ErrorCode:   errorCode,
		Description: description,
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
	if req, err := http.NewRequestWithContext(ctx, http.MethodGet, lc.base()+"/chat/", nil); err == nil {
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

	// Verify the login by requesting account info. Official web aid first,
	// then fall back to the desktop aid used by the campaign APIs.
	csrf := cookies["passport_csrf_token"]
	userID := ""
	for _, infoAid := range []string{loginWebAid, Aid} {
		infoURL := lc.accountsBase() + "/passport/account/info/v2/?aid=" + infoAid + "&real_aid=" + infoAid + "&device_platform=web&account_sdk_source=web&sdk_version=2.2.11-doubao.0&language=zh"
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, infoURL, nil)
		if err != nil {
			continue
		}
		loginHeaders(req)
		if csrf != "" {
			req.Header.Set("x-tt-passport-csrf-token", csrf)
		}
		resp, err := lc.HTTP.Do(req)
		if err != nil {
			continue
		}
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
		if json.Unmarshal(raw, &info) != nil {
			continue
		}
		if info.Data.UserIDStr != "" {
			userID = info.Data.UserIDStr
		} else {
			userID = strings.TrimSpace(string(info.Data.UserID))
		}
		if userID != "" {
			break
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
