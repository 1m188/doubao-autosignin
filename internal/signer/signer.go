package signer

import (
	"crypto/rand"
	_ "embed"
	"encoding/base64"
	"fmt"
	"strings"
	"sync"

	"github.com/dop251/goja"
)

// The embedded SDK is the official bdms-sdk (1.0.0.44, chunk 7746) loaded by
// the Doubao desktop activity page. It is executed locally inside goja; no
// Node.js, browser, or network access is required for signing.
//
//go:embed assets/bdms-sdk.cd9c0a0d.js
var bdmsSDK string

// Signer generates a_bogus signatures using the official bdms SDK inside goja.
type Signer struct {
	mu sync.Mutex
	vm *goja.Runtime
}

const wrapperJS = `
var window = globalThis;
var self = globalThis;
var __logs = [];
function __record(kind, v) { __logs.push([kind, String(v)]); }
function FakeXHR() {
  this.headers = {}; this.readyState = 0; this.status = 0; this.responseText = '';
  this.onreadystatechange = null; this.onabort = null; this.onerror = null; this.onload = null;
  this.onloadend = null; this.ontimeout = null; this.onprogress = null; this.upload = {};
  this._listeners = {};
}
FakeXHR.prototype.open = function (m, u) { this._m = m; this._u = String(u); __record('open', this._u); };
FakeXHR.prototype.setRequestHeader = function (k, v) { this.headers[k] = v; };
FakeXHR.prototype.send = function (b) { __record('send', String(b)); };
FakeXHR.prototype.addEventListener = function (t, f) { (this._listeners[t] = this._listeners[t] || []).push(f); };
FakeXHR.prototype.removeEventListener = function () {};
FakeXHR.prototype.getResponseHeader = function () { return null; };
FakeXHR.prototype.getAllResponseHeaders = function () { return ''; };
FakeXHR.prototype.abort = function () {};
var XMLHttpRequest = FakeXHR;
var console = { log: function () {}, warn: function () {}, error: function () {} };
function setTimeout(fn, ms) { return 1; }
function clearTimeout() {}
function setInterval(fn, ms) { return 1; }
function clearInterval() {}
function queueMicrotask(fn) {}
var navigator = {
  userAgent: 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/147.0.0.0 Safari/537.36 SamanthaDoubao/2.41.12 SamanExplorer',
  appVersion: '5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/147.0.7727.149 Safari/537.36',
  platform: 'Win32', language: 'zh-CN', languages: ['zh-CN', 'zh'],
  plugins: { length: 5 }, mimeTypes: { length: 4 }, hardwareConcurrency: 8, deviceMemory: 8,
  webdriver: false, cookieEnabled: true, onLine: true, vendor: 'Google Inc.', maxTouchPoints: 0,
  sendBeacon: function () { return true; }
};
var location = {
  href: 'https://www.doubao.com/pc/agent-explore', protocol: 'https:', host: 'www.doubao.com',
  hostname: 'www.doubao.com', pathname: '/pc/agent-explore', search: '', hash: '',
  origin: 'https://www.doubao.com', port: ''
};
var screen = { width: 1920, height: 1080, availWidth: 1920, availHeight: 1040, colorDepth: 24, pixelDepth: 24, orientation: { type: 'landscape-primary', angle: 0 } };
var innerWidth = 1280, innerHeight = 800, outerWidth = 1280, outerHeight = 900, devicePixelRatio = 1;
var screenX = 0, screenY = 0, pageXOffset = 0, pageYOffset = 0;
var __cookie = '';
var document = {
  get cookie() { return __cookie; },
  set cookie(v) { __cookie = String(v); },
  referrer: '', title: '', readyState: 'complete', hidden: false, visibilityState: 'visible',
  characterSet: 'UTF-8', compatMode: 'CSS1Compat',
  createElement: function (t) {
    return { tagName: String(t).toUpperCase(), style: {}, getContext: function () { return null; },
      getBoundingClientRect: function () { return { width: 0, height: 0 }; },
      width: 300, height: 150, appendChild: function () {}, addEventListener: function () {} };
  },
  getElementsByTagName: function () { return []; },
  querySelectorAll: function () { return []; },
  addEventListener: function () {}, removeEventListener: function () {},
  head: { appendChild: function () {} }, body: { appendChild: function () {} },
  documentElement: { style: {} }
};
var __store = {};
var localStorage = {
  getItem: function (k) { return Object.prototype.hasOwnProperty.call(__store, k) ? __store[k] : null; },
  setItem: function (k, v) { __store[k] = String(v); },
  removeItem: function (k) { delete __store[k]; }
};
var sessionStorage = localStorage;
function addEventListener() {}
function removeEventListener() {}
function dispatchEvent() {}
var performance = { now: function () { return Date.now(); }, timing: { navigationStart: Date.now() - 2000, loadEventEnd: Date.now() - 500 }, getEntriesByType: function () { return []; }, getEntriesByName: function () { return []; }, memory: {} };
var atob = __atob;
var btoa = __btoa;
var crypto = { getRandomValues: function (a) { __randomFill(a); return a; }, subtle: {} };
var fetch = function () { return Promise.resolve({ ok: true, status: 200, text: function () { return Promise.resolve('{}'); } }); };
var Request = function () {}, Response = function () {}, Headers = function () { this.append = function () {}; };
var webpackChunkapp_flow_desktop_ug = {
  push: function (arr) {
    var mods = arr[1];
    if (mods && mods[91283]) mods[91283]({ exports: {} });
  }
};
`

func initSignerVM() (*goja.Runtime, error) {
	vm := goja.New()
	vm.Set("__atob", func(s string) string {
		s = strings.TrimSpace(s)
		b, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			b, _ = base64.RawStdEncoding.DecodeString(strings.TrimRight(s, "="))
		}
		var sb strings.Builder
		for _, ch := range b {
			sb.WriteRune(rune(ch))
		}
		return sb.String()
	})
	vm.Set("__btoa", func(call goja.FunctionCall) goja.Value {
		raw := call.Argument(0).String()
		buf := make([]byte, 0, len(raw))
		for _, r := range raw {
			buf = append(buf, byte(r))
		}
		return vm.ToValue(base64.StdEncoding.EncodeToString(buf))
	})
	vm.Set("__randomFill", func(b []byte) int {
		_, _ = rand.Read(b)
		return len(b)
	})
	if _, err := vm.RunString(wrapperJS); err != nil {
		return nil, fmt.Errorf("init signer wrapper: %w", err)
	}
	if _, err := vm.RunString(bdmsSDK); err != nil {
		return nil, fmt.Errorf("load bdms sdk: %w", err)
	}
	if _, err := vm.RunString(`window.bdms.init({aid:497858,pageId:26930,paths:{include:['/alice','/passport'],exclude:[]},ic:13,ddrt:13});`); err != nil {
		return nil, fmt.Errorf("init bdms sdk: %w", err)
	}
	if _, err := vm.RunString(`
function __signURL(rawURL, cookieString, method, body) {
  __cookie = String(cookieString || '');
  __logs = [];
  var x = new XMLHttpRequest();
  x.open(String(method || 'POST'), String(rawURL), true);
  x.setRequestHeader('Content-Type', 'application/json');
  x.setRequestHeader('Agw-Js-Conv', 'str');
  x.send(body === undefined || body === null ? '' : String(body));
  var fallback = '';
  for (var i = 0; i < __logs.length; i++) {
    if (__logs[i][0] === 'open') {
      if (fallback === '') fallback = __logs[i][1];
      if (__logs[i][1].indexOf('a_bogus=') >= 0) return __logs[i][1];
    }
  }
  return fallback;
}
`); err != nil {
		return nil, fmt.Errorf("init sign helper: %w", err)
	}
	return vm, nil
}

// New creates a new pure-Go signer.
func New() (*Signer, error) {
	vm, err := initSignerVM()
	if err != nil {
		return nil, err
	}
	return &Signer{vm: vm}, nil
}

// SignURL returns rawURL with an a_bogus query parameter appended by bdms.
// rawURL must already contain all business/common query parameters, including msToken.
func (s *Signer) SignURL(rawURL, cookieString string) (string, error) {
	return s.SignRequest("POST", rawURL, cookieString)
}

// SignRequest is like SignURL but signs the request using the given HTTP method.
func (s *Signer) SignRequest(method, rawURL, cookieString string) (string, error) {
	return s.SignRequestWithBody(method, rawURL, cookieString, "")
}

// SignRequestWithBody signs a request using the exact method, URL and POST body
// that will be sent. bdms includes the query string, request body and User-Agent
// in a_bogus, so POST bodies must be passed verbatim.
func (s *Signer) SignRequestWithBody(method, rawURL, cookieString, body string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn, ok := goja.AssertFunction(s.vm.Get("__signURL"))
	if !ok {
		return "", fmt.Errorf("sign helper missing")
	}
	val, err := fn(goja.Undefined(), s.vm.ToValue(rawURL), s.vm.ToValue(cookieString), s.vm.ToValue(method), s.vm.ToValue(body))
	if err != nil {
		return "", fmt.Errorf("sign URL: %w", err)
	}
	signed := val.String()
	if !strings.Contains(signed, "a_bogus=") {
		return "", fmt.Errorf("signer did not append a_bogus")
	}
	return signed, nil
}
