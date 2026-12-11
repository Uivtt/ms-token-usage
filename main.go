package main

/*
#include <stdint.h>
#include <stdlib.h>

typedef struct {
	void* ptr;
	size_t len;
} cliproxy_buffer;

typedef int (*cliproxy_host_call_fn)(void*, const char*, const uint8_t*, size_t, cliproxy_buffer*);
typedef void (*cliproxy_host_free_fn)(void*, size_t);

typedef struct {
	uint32_t abi_version;
	void* host_ctx;
	cliproxy_host_call_fn call;
	cliproxy_host_free_fn free_buffer;
} cliproxy_host_api;

typedef int (*cliproxy_plugin_call_fn)(char*, uint8_t*, size_t, cliproxy_buffer*);
typedef void (*cliproxy_plugin_free_fn)(void*, size_t);
typedef void (*cliproxy_plugin_shutdown_fn)(void);

typedef struct {
	uint32_t abi_version;
	cliproxy_plugin_call_fn call;
	cliproxy_plugin_free_fn free_buffer;
	cliproxy_plugin_shutdown_fn shutdown;
} cliproxy_plugin_api;

extern int cliproxyPluginCall(char*, uint8_t*, size_t, cliproxy_buffer*);
extern void cliproxyPluginFree(void*, size_t);
extern void cliproxyPluginShutdown(void);

static const cliproxy_host_api* stored_host;

static void store_host_api(const cliproxy_host_api* host) {
	stored_host = host;
}

static int call_host_api(const char* method, const uint8_t* request, size_t request_len, cliproxy_buffer* response) {
	if (stored_host == NULL || stored_host->call == NULL) {
		return 1;
	}
	return stored_host->call(stored_host->host_ctx, method, request, request_len, response);
}

static void free_host_buffer(void* ptr, size_t len) {
	if (stored_host != NULL && stored_host->free_buffer != NULL && ptr != NULL) {
		stored_host->free_buffer(ptr, len);
	}
}
*/
import "C"

import (
	"strconv"
	"net/http/cookiejar"
	"net/url"
	"crypto/rand"
	"encoding/hex"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
	"unsafe"
)

const (
	abiVersion = 1
	pluginID   = "ms-token-usage"
	pluginVer  = "1.4.1"
	repoURL    = "https://github.com/Uivtt/ms-token-usage"
	httpTO     = 15 * time.Second
)

var (
	cfgMu    sync.RWMutex
	cfg      pluginCfg
	cacheTTL = 60 * time.Second
)

type pluginCfg struct {
	AccountsFile   string `json:"accounts_file"`
	RefreshSeconds int    `json:"refresh_seconds"`
	Concurrency    int    `json:"concurrency"`
	AutoRefresh    bool   `json:"auto_refresh"`
	OAuthClientID  string `json:"oauth_client_id"`
	OAuthSecret    string `json:"oauth_client_secret"`
	OAuthRedirect  string `json:"oauth_redirect_uri"`
	PreferPublic   bool   `json:"oauth_prefer_public"`
	OAuthSite      string `json:"oauth_site"`
	OAuthScope     string `json:"oauth_scope"`
	ClientIDCN     string `json:"oauth_client_id_cn"`
	SecretCN       string `json:"oauth_client_secret_cn"`
}

// ── 插件协议信封 ────────────────────────────────────────────────

type envelope struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *envelopeError  `json:"error,omitempty"`
}

type envelopeError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type managementRequest struct {
	Method  string              `json:"Method"`
	Path    string              `json:"Path"`
	Headers map[string][]string `json:"Headers"`
	Query   map[string][]string `json:"Query"`
	Body    []byte              `json:"Body"`
}

type managementResponse struct {
	StatusCode int                 `json:"StatusCode"`
	Headers    map[string][]string `json:"Headers"`
	Body       []byte              `json:"Body"`
}

// ── 账号与额度模型 ──────────────────────────────────────────────

// 兼容 mspool 导出格式，同时接受裸数组
type poolFile struct {
	App      string      `json:"app"`
	Format   int         `json:"format"`
	Accounts []poolEntry `json:"accounts"`
}

type poolEntry struct {
	Label    string `json:"label"`
	Username string `json:"username"`
	Email    string `json:"email"`
	Password string `json:"password"`
	Site     string `json:"site"`
	Token    string `json:"token"`
	Cookie   string `json:"cookie"`
}

type accountView struct {
	Username  string `json:"username"`
	Email     string `json:"email"`
	Site      string `json:"site"`
	Balance   int    `json:"balance"`
	TodayEarn int    `json:"todayEarned"`
	TodayCost int    `json:"todaySpent"`
	HasCookie bool   `json:"hasCookie"`
	HasToken  bool   `json:"hasToken"`
	State     string `json:"state"`
	CPA       bool   `json:"inCpa"`
	OAuth     bool   `json:"oauth"`
	Models    int    `json:"modelCount"`
	ModelHint string `json:"modelHint"`
	// 诊断
	HostFiles int `json:"hostFiles"`
	TokenOK   bool   `json:"tokenOk"`
	NeedFix   string `json:"needFix,omitempty"`
	Error     string `json:"error,omitempty"`
	FetchedAt int64  `json:"fetchedAt"`
}

type summaryView struct {
	BuildTag    string        `json:"buildTag"`
	GeneratedAt int64         `json:"generatedAt"`
	Count       int           `json:"count"`
	TotalBal    int           `json:"totalBalance"`
	TotalEarn   int           `json:"totalTodayEarned"`
	TotalCost   int           `json:"totalTodaySpent"`
	Source      string        `json:"source"`
	HostFiles   int           `json:"hostFiles"`
	HostErr     string        `json:"hostErr,omitempty"`
	Accounts    []accountView `json:"accounts"`
}

var (
	mu        sync.Mutex
	cache     *summaryView
	cacheAt   time.Time
	hostReady bool
)

// ── C ABI 导出 ─────────────────────────────────────────────────

func main() {}

//export cliproxy_plugin_init
func cliproxy_plugin_init(host *C.cliproxy_host_api, plugin *C.cliproxy_plugin_api) C.int {
	if plugin == nil {
		return 1
	}
	C.store_host_api(host)
	plugin.abi_version = C.uint32_t(abiVersion)
	plugin.call = C.cliproxy_plugin_call_fn(C.cliproxyPluginCall)
	plugin.free_buffer = C.cliproxy_plugin_free_fn(C.cliproxyPluginFree)
	plugin.shutdown = C.cliproxy_plugin_shutdown_fn(C.cliproxyPluginShutdown)
	hostReady = host != nil
	return 0
}

//export cliproxyPluginCall
func cliproxyPluginCall(method *C.char, request *C.uint8_t, requestLen C.size_t, response *C.cliproxy_buffer) C.int {
	if response != nil {
		response.ptr = nil
		response.len = 0
	}
	if method == nil {
		writeResponse(response, errorEnvelope("invalid_method", "method required"))
		return 1
	}
	var reqBody []byte
	if request != nil && requestLen > 0 {
		reqBody = C.GoBytes(unsafe.Pointer(request), C.int(requestLen))
	}
	raw, err := handleMethod(C.GoString(method), reqBody)
	if err != nil {
		writeResponse(response, errorEnvelope("plugin_error", err.Error()))
		return 1
	}
	writeResponse(response, raw)
	return 0
}

//export cliproxyPluginFree
func cliproxyPluginFree(ptr unsafe.Pointer, length C.size_t) {
	if ptr != nil {
		C.free(ptr)
	}
}

//export cliproxyPluginShutdown
func cliproxyPluginShutdown() {}

// ── 方法路由 ───────────────────────────────────────────────────

func metadataJSON() string {
	return `{"Name":"` + pluginID + `","Version":"` + pluginVer + `",` +
		`"Author":"Uivtt","GitHubRepository":"` + repoURL + `",` +
		`"QuotaProvider":"modelscope","OAuthProvider":"modelscope",` +
		`"ConfigFields":[` +
		`{"Name":"账号文件","Key":"accounts_file","Type":"string","Description":"mspool 导出 JSON 路径，留空用默认 ~/.cli-proxy-api/modelscope-accounts.json"},` +
		`{"Name":"刷新秒数","Key":"refresh_seconds","Type":"number","Description":"额度缓存秒数，默认 60"},` +
		`{"Name":"并发数","Key":"concurrency","Type":"number","Description":"并发采集账号数，默认 6"},` +
		`{"Name":"自动续期","Key":"auto_refresh","Type":"bool","Description":"采集时对 cookie 失效的号自动重登一次"},` +
		`{"Name":"OAuth Client ID","Key":"oauth_client_id","Type":"string","Description":"ModelScope 个人设置里创建的 OAuth 应用 client_id"},` +
		`{"Name":"OAuth Client Secret","Key":"oauth_client_secret","Type":"string","Description":"OAuth 应用密钥"},` +
		`{"Name":"OAuth 回调地址","Key":"oauth_redirect_uri","Type":"string","Description":"可填多条，用 ; 分隔（本地 + 公网）"},` +
		`{"Name":"优先公网回调","Key":"oauth_prefer_public","Type":"bool","Description":"true 时授权用 https://yizutt.xyz/… 那条，false 用本地 127.0.0.1"},` +
		`{"Name":"OAuth 站点","Key":"oauth_site","Type":"string","Description":"intl（modelscope.ai）或 cn（modelscope.cn），默认 intl"},` +
		`{"Name":"国内 Client ID","Key":"oauth_client_id_cn","Type":"string","Description":"modelscope.cn 的 OAuth 应用 client_id"},` +
		`{"Name":"国内 Client Secret","Key":"oauth_client_secret_cn","Type":"string","Description":"modelscope.cn 的 OAuth 应用 client_secret"},` +
		`{"Name":"OAuth 范围","Key":"oauth_scope","Type":"string","Description":"默认 openid profile api-inference（api-inference 才能调推理）"}` +
		`]}`
}

// applyConfig 兼容 {"config":{...}} 与扁平两种投递方式
func applyConfig(body []byte) {
	if len(body) == 0 {
		return
	}
	regMu.Lock()
	regLastRaw = string(body)
	regMu.Unlock()
	var wrap struct {
		Config pluginCfg `json:"config"`
	}
	var flat pluginCfg
	_ = json.Unmarshal(body, &wrap)
	_ = json.Unmarshal(body, &flat)
	next := wrap.Config
	if next.RefreshSeconds == 0 && next.AccountsFile == "" {
		next = flat
	}
	// CPA 实际投递的是 config_yaml（base64 的 YAML），优先用它
	var wrapYAML struct {
		ConfigYAML string `json:"config_yaml"`
	}
	_ = json.Unmarshal(body, &wrapYAML)
	if wrapYAML.ConfigYAML != "" {
		if raw, err := base64.StdEncoding.DecodeString(wrapYAML.ConfigYAML); err == nil {
			if parsed := parseFlatYAML(string(raw)); parsed != nil {
				next = *parsed
			}
		}
	}
	cfgMu.Lock()
	cfg = next
	if next.RefreshSeconds > 0 {
		cacheTTL = time.Duration(next.RefreshSeconds) * time.Second
	}
	cfgMu.Unlock()
	mu.Lock()
	cache = nil
	mu.Unlock()
}

// parseFlatYAML 解析插件配置的扁平 key: value（CPA 传过来的是 YAML 文本）
func parseFlatYAML(text string) *pluginCfg {
	c := pluginCfg{}
	found := false
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		i := strings.Index(line, ":")
		if i <= 0 {
			continue
		}
		k := strings.TrimSpace(line[:i])
		v := strings.TrimSpace(line[i+1:])
		v = strings.Trim(v, "\"'")
		switch k {
		case "accounts_file":
			c.AccountsFile = v
		case "refresh_seconds":
			if n, err := strconv.Atoi(v); err == nil {
				c.RefreshSeconds = n
			}
		case "concurrency":
			if n, err := strconv.Atoi(v); err == nil {
				c.Concurrency = n
			}
		case "auto_refresh":
			c.AutoRefresh = v == "true"
		case "oauth_client_id":
			c.OAuthClientID = v
		case "oauth_client_secret":
			c.OAuthSecret = v
		case "oauth_client_id_cn":
			c.ClientIDCN = v
		case "oauth_client_secret_cn":
			c.SecretCN = v
		case "oauth_site":
			c.OAuthSite = v
		case "oauth_redirect_uri":
			c.OAuthRedirect = v
		case "oauth_prefer_public":
			c.PreferPublic = v == "true"
		default:
			continue
		}
		found = true
	}
	if !found {
		return nil
	}
	return &c
}

func currentCfg() pluginCfg {
	cfgMu.RLock()
	defer cfgMu.RUnlock()
	return cfg
}

func handleMethod(method string, body []byte) ([]byte, error) {
	switch method {
	case "plugin.register", "plugin.reconfigure":
		applyConfig(body)
		return okEnvelope(`{"schema_version":1,"metadata":` + metadataJSON() +
			`,"capabilities":{"management_api":true,"auth_provider":true,"model_provider":true,"quota_provider":true}}`)
	case "management.register":
		return okEnvelope(`{"resources":[` +
			`{"Path":"/panel","Menu":"ModelScope 额度","Description":"账号额度面板：余额、今日收益、今日消耗"},` +
			`{"Path":"/summary","Menu":"ModelScope 额度 JSON","Description":"同一份数据的 JSON 版本"},` +
			`{"Path":"/callback","Menu":"OAuth 回调","Description":"官方授权回执落点"},` +
			`{"Path":"/save","Menu":"导入凭证","Description":"直接写入一条凭证（调试）"},` +
			`{"Path":"/login","Menu":"ModelScope 登录","Description":"OAuth 登录页：邮箱+密码换取凭证"},` +
			`{"Path":"/debug","Menu":"诊断","Description":"宿主 API 原始返回"}` +
			`]}`)
	case "auth.identifier":
		return okEnvelope(`{"identifier":"modelscope"}`)
	case "auth.login.start":
		st := newLoginState()
		return okEnvelope(fmt.Sprintf(`{"Provider":"modelscope","URL":"%s","State":"%s","ExpiresAt":"%s"}`,
			st.url(), st.state, st.expires.Format(time.RFC3339)))
	case "auth.login.poll":
		var preq struct{ State string `json:"State"` }
		_ = json.Unmarshal(body, &preq)
		return okEnvelope(pollLogin(preq.State))
	case "auth.refresh":
		var areq struct{ StorageJSON string `json:"StorageJSON"` }
		_ = json.Unmarshal(body, &areq)
		return okEnvelope(refreshAuth(areq.StorageJSON))
	case "auth.parse":
		var preq2 struct{ StorageJSON string `json:"StorageJSON"` }
		_ = json.Unmarshal(body, &preq2)
		return okEnvelope(parseAuth(preq2.StorageJSON))
	case "model.static":
		return okEnvelope(modelStaticJSON())
	case "model.for_auth":
		return okEnvelope(modelStaticJSON())
	case "quota.identifier":
		return okEnvelope(`{"identifier":"modelscope","id":"modelscope","name":"ModelScope","provider":"modelscope"}`)
	case "quota.describe":
		return okEnvelope(`{"display_name":"ModelScope 额度","buckets":[` +
			`{"id":"balance","display_name":"余额"},` +
			`{"id":"today_earned","display_name":"今日收益"},` +
			`{"id":"today_spent","display_name":"今日消耗"}]}`)
	case "quota.fetch":
		var qreq struct {
			AuthIndex string `json:"auth_index"`
			Name      string `json:"name"`
		}
		if len(body) > 0 {
			_ = json.Unmarshal(body, &qreq)
		}
		return okEnvelope(quotaFetchJSON(qreq.AuthIndex, qreq.Name))
	case "quota.reset":
		return okEnvelope(`{"reset":false,"reason":"ModelScope 额度由平台每日发放，无法重置"}`)
	case "management.handle":
		var req managementRequest
		if len(body) > 0 {
			_ = json.Unmarshal(body, &req)
		}
		return handleManagement(req)
	default:
		return errorEnvelope("unknown_method", "unknown method: "+method), nil
	}
}

func handleManagement(req managementRequest) ([]byte, error) {
	path := req.Path
	if i := strings.Index(path, "/v0/resource/plugins/"); i >= 0 {
		path = strings.TrimPrefix(path[i:], "/v0/resource/plugins/"+pluginID)
	}
	if path == "" || path == "/" || strings.Contains(path, "/panel") {
		return jsonResource(200, "text/html; charset=utf-8", []byte(dashboardHTML()))
	}
	if strings.Contains(path, "/callback") {
		q := func(k string) string {
			if req.Query != nil {
				if v, ok := req.Query[k]; ok && len(v) > 0 {
					return v[0]
				}
			}
			return ""
		}
		code, state, errMsg := q("code"), q("state"), q("error")
		if errMsg != "" {
			page := fmt.Sprintf(`<!doctype html><meta charset="utf-8"><body style="font:14px system-ui;padding:24px"><h2>授权失败</h2><p>%s</p></body>`, errMsg)
			return jsonResource(200, "text/html; charset=utf-8", []byte(page))
		}
		if code == "" {
			return jsonResource(400, "text/html; charset=utf-8", []byte(`<h2>缺少 code</h2>`))
		}
		tok, err := exchangeCode(code, state)
		if err != nil {
			setCbLast(state, len(code), err.Error(), 0)
			page := fmt.Sprintf(`<!doctype html><meta charset="utf-8"><body style="font:14px system-ui;padding:24px"><h2>换取令牌失败</h2><p style="color:#dc2626">%s</p></body>`, err.Error())
			return jsonResource(200, "text/html; charset=utf-8", []byte(page))
		}
		setCbLast(state, len(code), "", len(tok))
		// 直接落盘：不依赖 CPA 的 oauth 轮询窗口（用户操作慢时轮询早就结束了）
		credDir := map[string]any{
			"type":     "openai-compatibility",
			"base_url": "https://api-inference.modelscope.ai/v1",
			"api_key":  tok,
			"meta":     map[string]any{"site": "intl", "token": tok, "username": "modelscope-oauth"},
		}
		if ids := fetchModelIDs("https://api-inference.modelscope.ai/v1", tok); len(ids) > 0 {
			ms := make([]map[string]any, 0, len(ids))
			for _, id := range ids {
				ms = append(ms, map[string]any{"name": id, "alias": id})
			}
			credDir["models"] = ms
		}
		fname := fmt.Sprintf("ms-modelscope-oauth-%s.json", time.Now().Format("0102-150405"))
		payload, _ := json.Marshal(map[string]any{"name": fname, "json": credDir})
		rc, raw := rawHostCall("host.auth.save", payload)
		setCbSave(rc, raw, fname)
		if err := syncProviderKey(tok); err != nil {
			setCfgSync(err.Error())
		} else {
			setCfgSync("ok")
		}
		st := getLoginState(state)
		if st == nil {
			// 状态丢了（CPA 重启/换实例）也要能落库：补一个
			st = &loginState{state: state, expires: time.Now().Add(30 * time.Minute)}
			loginMu.Lock()
			loginStates[state] = st
			loginMu.Unlock()
		}
		if st != nil {
			st.mu.Lock()
			st.cred = map[string]any{
				"type":     "openai-compatibility",
				"base_url": "https://api-inference.modelscope.ai/v1",
				"api_key":  tok,
				"meta":     map[string]any{"site": "intl", "token": tok, "username": "modelscope-oauth"},
			}
			if ids := fetchModelIDs("https://api-inference.modelscope.ai/v1", tok); len(ids) > 0 {
				ms := make([]map[string]any, 0, len(ids))
				for _, id := range ids {
					ms = append(ms, map[string]any{"name": id, "alias": id})
				}
				st.cred["models"] = ms
			}
			st.done = true
			st.mu.Unlock()
		}
		back := "http://127.0.0.1:2222/management.html#/auth-files"
		page := `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><title>授权成功</title>
<style>body{font:14px/1.7 system-ui;margin:0;padding:32px 24px;background:#f5f7fa;color:#0f172a;text-align:center}
.card{max-width:420px;margin:0 auto;background:#fff;border:1px solid #e2e8f0;border-radius:14px;padding:28px 20px}
h2{margin:0 0 8px;font-size:18px;color:#16a34a}p{color:#64748b;margin:0 0 20px}
a.btn{display:inline-block;padding:10px 18px;border-radius:9px;background:#2563eb;color:#fff;text-decoration:none}
small{display:block;margin-top:14px;color:#94a3b8}</style></head><body>
<div class="card"><h2>授权成功</h2><p>凭证已写入 CLI Proxy API，2 秒后自动返回。</p>
<a class="btn" href="` + back + `">立即返回 CLI Proxy API</a>
<small>如果没有自动跳转，点上面的按钮</small></div>
<script>setTimeout(function(){location.href="` + back + `"},2000)</script>
</body></html>`
		return jsonResource(200, "text/html; charset=utf-8", []byte(page))
	}
	if strings.Contains(path, "/login") {
		qEmail, qPwd, qSite, qState := "", "", "", ""
		if req.Query != nil {
			get := func(k string) string {
				if v, ok := req.Query[k]; ok && len(v) > 0 {
					return v[0]
				}
				return ""
			}
			qEmail, qPwd, qSite, qState = get("email"), get("password"), get("site"), get("state")
		}
		qToken := ""
		if req.Query != nil {
			if v, ok := req.Query["token"]; ok && len(v) > 0 {
				qToken = v[0]
			}
		}
		if qEmail != "" && (qPwd != "" || qToken != "") {
			if qSite == "" {
				qSite = "intl"
			}
			if err := loginSubmitToken(qState, qEmail, qPwd, qToken, qSite); err != nil {
				page := fmt.Sprintf(`<!doctype html><meta charset="utf-8"><body style="font:14px system-ui;padding:24px"><h2>登录失败</h2><p style="color:#dc2626">%s</p></body>`, err.Error())
				return jsonResource(200, "text/html; charset=utf-8", []byte(page))
			}
			page := `<!doctype html><meta charset="utf-8"><body style="font:14px system-ui;padding:24px"><h2>登录成功</h2><p>可以关闭本页，CLI Proxy API 会自动完成导入。</p></body>`
			return jsonResource(200, "text/html; charset=utf-8", []byte(page))
		}
		if strings.EqualFold(req.Method, "POST") {
			form, _ := url.ParseQuery(string(req.Body))
			for k, v := range req.Query {
				if len(v) > 0 && form.Get(k) == "" {
					form.Set(k, v[0])
				}
			}
			state := form.Get("state")
			email := form.Get("email")
			pwd := form.Get("password")
			site := form.Get("site")
			if site == "" {
				site = "intl"
			}
			if err := loginSubmitToken(state, email, pwd, form.Get("token"), site); err != nil {
				page := fmt.Sprintf(`<!doctype html><meta charset="utf-8"><body style="font:14px system-ui;padding:24px">
<h2>登录失败</h2><p style="color:#dc2626">%s</p><a href="javascript:history.back()">返回</a></body>`, err.Error())
				return jsonResource(200, "text/html; charset=utf-8", []byte(page))
			}
			page := `<!doctype html><meta charset="utf-8"><body style="font:14px system-ui;padding:24px">
<h2>登录成功</h2><p>可以关闭本页，回到 CLI Proxy API 等待自动完成。</p></body>`
			return jsonResource(200, "text/html; charset=utf-8", []byte(page))
		}
		state := ""
		if req.Query != nil {
			if v, ok := req.Query["state"]; ok && len(v) > 0 {
				state = v[0]
			}
		}
		page := fmt.Sprintf(`<!doctype html><html lang="zh-CN"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><title>ModelScope 登录</title>
<style>body{font:14px/1.6 system-ui;margin:0;padding:24px;background:#f5f7fa;color:#0f172a}
.card{max-width:420px;margin:0 auto;background:#fff;border:1px solid #e2e8f0;border-radius:12px;padding:20px}
h2{margin:0 0 16px;font-size:18px}label{display:block;margin:10px 0 4px;color:#64748b;font-size:12px}
input,select{width:100%%;padding:9px 10px;border:1px solid #cbd5e1;border-radius:8px;font-size:14px}
button{margin-top:16px;width:100%%;padding:10px;border:0;border-radius:8px;background:#2563eb;color:#fff;font-size:14px}
.tip{color:#64748b;font-size:12px;margin-top:12px}</style></head><body>
<div class="card"><h2>ModelScope 登录</h2>
<form method="get"><input type="hidden" name="state" value="%s">
<label>站点</label><select name="site"><option value="intl">modelscope.ai（国际）</option><option value="cn">modelscope.cn（国内）</option></select>
<label>邮箱</label><input name="email" type="email" required placeholder="you@example.com">
<label>密码（登录用，可留空）</label><input name="password" type="password" placeholder="留空则只导入 token">
<label>API Token（ms-xxx，额度查询必需）</label><input name="token" placeholder="在 modelscope.ai/my/settings/tokens 创建">
<button type="submit">登录并导入</button></form>
<div class="tip">插件用同一套登录接口换取 cookie，成功后自动把凭证写进 CLI Proxy API。</div>
</div></body></html>`, state)
		return jsonResource(200, "text/html; charset=utf-8", []byte(page))
	}
	if strings.Contains(path, "/save") {
		q := func(k string) string {
			if req.Query != nil {
				if v, ok := req.Query[k]; ok && len(v) > 0 {
					return v[0]
				}
			}
			return ""
		}
		name := q("name")
		token := q("token")
		site := q("site")
		if site == "" {
			site = "intl"
		}
		base := "https://api-inference.modelscope.ai/v1"
		if site == "cn" {
			base = "https://api-inference.modelscope.cn/v1"
		}
		cred := map[string]any{
			"type": "openai-compatibility", "base_url": base, "api_key": token,
			"headers": map[string]any{"X-ModelScope-User": name},
			"meta":    map[string]any{"site": site, "username": name, "token": token},
		}
		if ids := fetchModelIDs(base, token); len(ids) > 0 {
			ms := make([]map[string]any, 0, len(ids))
			for _, id := range ids {
				ms = append(ms, map[string]any{"name": id, "alias": id})
			}
			cred["models"] = ms
		}
		fileName := name
		if !strings.HasSuffix(fileName, ".json") {
			fileName += ".json"
		}
		payload, _ := json.Marshal(map[string]any{"name": fileName, "json": cred})
		rc, raw := rawHostCall("host.auth.save", payload)
		cfgMsg := "skip"
		if token != "" {
			if err := syncProviderKey(token); err != nil {
				cfgMsg = err.Error()
			} else {
				cfgMsg = "ok"
			}
		}
		out, _ := json.Marshal(map[string]any{"rc": rc, "raw": raw, "name": name, "configKey": cfgMsg})
		return jsonResource(200, "application/json", out)
	}
	if strings.Contains(path, "/debug") {
		files := cpaFiles()
		sample, sampleIdx := "", ""
		if len(files) > 0 {
			sample, _ = files[0]["name"].(string)
			sampleIdx, _ = files[0]["auth_index"].(string)
		}
		rc1, raw1 := rawHostCall("host.auth.list", []byte("{}"))
		rc2, raw2 := rawHostCall("host.auth.get", []byte(`{"auth_index":"`+sampleIdx+`"}`))
		clip := func(s string) string {
			if len(s) > 700 {
				return s[:700] + "…"
			}
			return s
		}
		c := currentCfg()
		mask := func(v string) string {
			if len(v) <= 6 {
				return v
			}
			return v[:4] + "…" + v[len(v)-4:]
		}
		out, _ := json.Marshal(map[string]any{
			"cfg": map[string]any{
				"clientId": mask(c.OAuthClientID), "secret": mask(c.OAuthSecret),
				"clientIdCN": mask(c.ClientIDCN), "site": c.OAuthSite,
				"redirect": c.OAuthRedirect, "preferPublic": c.PreferPublic,
				"accountsFile": c.AccountsFile,
			},
			"rawRegister": lastRegisterBody(200),
			"lastCallback": getCbLast(),
			"lastSave":     cbSave,
			"configSync":   cfgSync,
			"hostReady": hostReady, "files": len(files), "sample": sample,
			"listRc": rc1, "listRaw": clip(raw1),
			"getRc": rc2, "getRaw": clip(raw2),
		})
		return jsonResource(200, "application/json", out)
	}
	if strings.Contains(path, "/refreshall") {
		entries, _, err := loadAccounts()
		if err != nil {
			return jsonResource(500, "application/json", []byte(`{"ok":false,"error":"账号文件读不到"}`))
		}
		type one struct {
			Name string `json:"name"`
			OK   bool   `json:"ok"`
			Err  string `json:"err,omitempty"`
		}
		out := make([]one, 0, len(entries))
		for _, e := range entries {
			host := siteHost(e.Site)
			ck, e2 := loginModelScope(host, e.Email, e.Password)
			if e2 != nil {
				out = append(out, one{e.Username, false, e2.Error()})
				continue
			}
			e.Cookie = ck
			if err := saveAccountCookie(e); err != nil {
				fmt.Printf("[refresh] %s cookie 未写回：%v\n", e.Username, err)
			}
			out = append(out, one{e.Username, true, ""})
		}
		raw, _ := json.Marshal(map[string]any{"ok": true, "results": out})
		return jsonResource(200, "application/json", raw)
	}
	if strings.Contains(path, "/refresh") {
		name := ""
		if req.Query != nil {
			if v, ok := req.Query["name"]; ok && len(v) > 0 {
				name = v[0]
			}
		}
		entries, _, err := loadAccounts()
		if err != nil {
			return jsonResource(500, "application/json", []byte(`{"ok":false,"error":"账号文件读不到"}`))
		}
		for _, e := range entries {
			if e.Username != name && e.Label != name && e.Email != name {
				continue
			}
			host := siteHost(e.Site)
			ck, err := loginModelScope(host, e.Email, e.Password)
			if err != nil {
				out, _ := json.Marshal(map[string]any{"ok": false, "error": err.Error()})
				return jsonResource(200, "application/json", out)
			}
			// 回写账号文件（cookie 续期）
			e.Cookie = ck
			if err := saveAccountCookie(e); err != nil {
				fmt.Printf("[refresh] %s cookie 未写回：%v\n", e.Username, err)
			}
			out, _ := json.Marshal(map[string]any{"ok": true, "name": name, "cookieLen": len(ck)})
			return jsonResource(200, "application/json", out)
		}
		return jsonResource(404, "application/json", []byte(`{"ok":false,"error":"账号不在文件里"}`))
	}
	if strings.HasSuffix(path, "/summary") {
		s := buildSummary()
		raw, _ := json.MarshalIndent(s, "", "  ")
		return jsonResource(200, "application/json; charset=utf-8", raw)
	}
	return jsonResource(404, "application/json; charset=utf-8",
		[]byte(`{"ok":false,"error":"not found"}`))
}

func jsonResource(code int, ctype string, payload []byte) ([]byte, error) {
	resp := managementResponse{
		StatusCode: code,
		Headers:    map[string][]string{"Content-Type": {ctype}},
		Body:       payload,
	}
	raw, err := json.Marshal(struct {
		OK     bool               `json:"ok"`
		Result managementResponse `json:"result"`
	}{OK: true, Result: resp})
	if err != nil {
		return nil, err
	}
	return raw, nil
}

func expandHome(p string) string {
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return home + p[1:]
		}
	}
	return p
}

// ── 数据采集 ───────────────────────────────────────────────────

func accountsFile() string {
	if p := currentCfg().AccountsFile; p != "" {
		return expandHome(p)
	}
	if p := os.Getenv("MS_ACCOUNTS_FILE"); p != "" {
		return p
	}
	home, _ := os.UserHomeDir()
	for _, p := range []string{
		home + "/.cli-proxy-api/modelscope-accounts.json",
		home + "/.cli-proxy-api/ms-accounts.json",
		"/etc/cliproxyapi/modelscope-accounts.json",
	} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return home + "/.cli-proxy-api/modelscope-accounts.json"
}

func loadAccounts() ([]poolEntry, string, error) {
	path := accountsFile()
	raw, err := os.ReadFile(path)
	if err != nil {
		// 文件不存在时改用 CPA 已同步的凭证（账号管理推送过来的那批）
		if list := accountsFromCPA(); len(list) > 0 {
			return list, "cpa:auth-files", nil
		}
		return nil, path, err
	}
	var pf poolFile
	if err := json.Unmarshal(raw, &pf); err == nil && len(pf.Accounts) > 0 {
		return pf.Accounts, path, nil
	}
	if list := accountsFromCPA(); len(list) > 0 {
		return list, "cpa:auth-files", nil
	}
	var arr []poolEntry
	if err := json.Unmarshal(raw, &arr); err == nil && len(arr) > 0 {
		return arr, path, nil
	}
	return nil, path, fmt.Errorf("无法解析账号文件：%s", path)
}

// saveAccountCookie 把刷新后的 cookie 写回账号 JSON（保留其它字段）
func saveAccountCookie(target poolEntry) error {
	path := accountsFile()
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var pf poolFile
	if err := json.Unmarshal(raw, &pf); err != nil || len(pf.Accounts) == 0 {
		return errNoAccounts
	}
	for i := range pf.Accounts {
		a := &pf.Accounts[i]
		if a.Username == target.Username || a.Label == target.Username || a.Email == target.Email {
			a.Cookie = target.Cookie
		}
	}
	out, _ := json.MarshalIndent(pf, "", "  ")
	_ = os.WriteFile(path, out, 0o600)
	mu.Lock()
	cache = nil        // 让下次请求重新采集
	mu.Unlock()
	return nil
}

var errNoAccounts = fmt.Errorf("账号文件里没有账号")

func siteHost(site string) string {
	switch strings.ToLower(strings.TrimSpace(site)) {
	case "cn", "modelscope-cn", "modelscope.cn":
		return "modelscope.cn"
	default:
		return "modelscope.ai"
	}
}

// rsaEncrypt —— ModelScope 登录要求 RSA-2048/PKCS#1v1.5 后 base64
func rsaEncrypt(pwd string) string {
	const pemKey = `-----BEGIN PUBLIC KEY-----
MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAn8Ue/SM/Jsn9HqDXuj2l
ILgccwtZDnEM47oKi/Vo5cU/UHmJNj+ypRtBlHy2qgUnW2xFYFJ9wvODe0wsCSq3F
s7JGJGAUQixKTvdhOa8PvtnG8qmtmCx9Ib0Tei4i7Aa7h2xyLKkG07ylKGyQhIze
5efUXdAy1jCGgyHC/5LIwIkiF1/LjrOCPe1OEAMuPNunZ96nm1thahiqp6oHD4OZ
3gmRNE+GSwWNpsbCbbRw0dSS6Crhrr229h3myDs5wzKvXMaFtelFVY8bQJKZhipi
FFvz4AiBL4vWrETEe9Gcgit7MCpYswzBpTtympuseEZMBNxlIyFNteEggEt4Wyup
PwIDAQAB
-----END PUBLIC KEY-----`
	block, _ := pem.Decode([]byte(pemKey))
	if block == nil {
		return ""
	}
	pub, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return ""
	}
	rsaPub, ok := pub.(*rsa.PublicKey)
	if !ok {
		return ""
	}
	enc, err := rsa.EncryptPKCS1v15(rand.Reader, rsaPub, []byte(pwd))
	if err != nil {
		return ""
	}
	return base64.StdEncoding.EncodeToString(enc)
}

// fetchModels 拉该账号侧可见模型（带 token 走鉴权，无 token 走公共目录）
func fetchModels(baseURL, token string) (int, string) {
	client := &http.Client{Timeout: httpTO}
	req, _ := http.NewRequest("GET", baseURL+"/models", nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return 0, "网络错误"
	}
	defer resp.Body.Close()
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return 0, fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
	if len(out.Data) == 0 {
		return 0, "目录为空"
	}
	names := make([]string, 0, 3)
	for i, m := range out.Data {
		if i >= 3 {
			break
		}
		names = append(names, m.ID)
	}
	return len(out.Data), strings.Join(names, " / ")
}

// loginModelScope 用邮箱+密码重新登录，返回新 cookie
func loginModelScope(host, email, pwd string) (string, error) {
	if email == "" || pwd == "" {
		return "", fmt.Errorf("缺邮箱或密码")
	}
	// 关键：先访问 /login 拿 acw_tc/csrf_session，再登录，否则拿不到 m_session_id/h_uid，
	// 后续 openapi（额度查询）会 401。
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Timeout: httpTO, Jar: jar}
	ua := "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	if req, err := http.NewRequest("GET", "https://"+host+"/login", nil); err == nil {
		req.Header.Set("User-Agent", ua)
		if resp, err := client.Do(req); err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
	}
	body, _ := json.Marshal(map[string]any{
		"email":        email,
		"password":     rsaEncrypt(pwd),
		"from_site":    "MaaS",
		"callback_url": "https://" + host + "/login",
	})
	req, _ := http.NewRequest("POST", "https://"+host+"/api/v1/auth/loginRegister", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Referer", "https://"+host+"/login")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(string(raw), "success") {
		return "", fmt.Errorf("登录失败 HTTP %d: %s", resp.StatusCode, trim(string(raw), 80))
	}
	u, _ := url.Parse("https://" + host + "/")
	var parts []string
	for _, c := range jar.Cookies(u) {
		parts = append(parts, c.Name+"="+c.Value)
	}
	if len(parts) == 0 {
		return "", fmt.Errorf("登录成功但没拿到 cookie")
	}
	return strings.Join(parts, "; "), nil
}

func trim(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func fetchAccount(e poolEntry) accountView {
	host := siteHost(e.Site)
	v := accountView{
		Username:  e.Username,
		Email:     e.Email,
		Site:      host,
		HasCookie: strings.TrimSpace(e.Cookie) != "",
		HasToken:  strings.TrimSpace(e.Token) != "",
		State:     "unknown",
		FetchedAt: time.Now().Unix(),
	}
	if v.Username == "" {
		v.Username = e.Label
	}
	if v.Username == "" {
		v.Username = strings.SplitN(e.Email, "@", 2)[0]
	}
	// 模型可见性只依赖 token，先探测，避免 cookie 失效时把模型信息也丢了
	base := "https://api-inference.modelscope.ai/v1"
	if host == "modelscope.cn" {
		base = "https://api-inference.modelscope.cn/v1"
	}
	v.Models, v.ModelHint = fetchModels(base, e.Token)
	v.TokenOK = v.Models > 0
	if !v.HasToken {
		v.NeedFix = "缺少 token"
	} else if !v.TokenOK {
		v.NeedFix = "token 读不到模型"
	}

	if !v.HasCookie && !v.HasToken {
		if v.State == "" || v.State == "unknown" {
			v.State = "no-cookie"
		}
		return v
	}

	client := &http.Client{Timeout: httpTO}
	get := func(path string) (map[string]any, error) {
		req, _ := http.NewRequest("GET", "https://"+host+path, nil)
		// magicubes 接口支持 Bearer token 鉴权（实测），比 cookie 稳
		if e.Token != "" {
			req.Header.Set("Authorization", "Bearer "+e.Token)
		}
		if e.Cookie != "" {
			req.Header.Set("Cookie", e.Cookie)
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/131.0.0.0 Safari/537.36")
		req.Header.Set("Accept", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		var m map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
			return nil, err
		}
		if resp.StatusCode != 200 {
			return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		return m, nil
	}

	bal, err := get("/openapi/v1/magicubes/balance")
	if err != nil {
		v.State = "cookie-invalid"
		v.Error = err.Error()
		return v
	}
	if d, ok := bal["data"].(map[string]any); ok {
		if n, ok := d["available_balance"].(float64); ok {
			v.Balance = int(n)
		}
	}

	if rules, err := get("/openapi/v1/magicubes/earn/rules"); err == nil {
		if arr, ok := rules["data"].([]any); ok {
			for _, it := range arr {
				if m, ok := it.(map[string]any); ok {
					if n, ok := m["today_earned_amount"].(float64); ok {
						v.TodayEarn += int(n)
					}
				}
			}
		}
	}

	if tx, err := get("/openapi/v1/magicubes/transactions?type=SPEND_CONFIRM&page=1&page_size=20"); err == nil {
		if d, ok := tx["data"].(map[string]any); ok {
			if recs, ok := d["records"].([]any); ok {
				for _, it := range recs {
					if m, ok := it.(map[string]any); ok {
						if n, ok := m["total_amount"].(float64); ok {
							v.TodayCost += int(n)
						}
					}
				}
			}
		}
	}

	v.State = "active"

	return v
}

var (
	regMu      sync.Mutex
	regLastRaw string
	cbMu       sync.Mutex
	cbLast     = map[string]any{"state": "", "codeLen": 0, "err": "none yet", "tokenLen": 0}
)

var (
	lastPoolSync time.Time
	poolMu       sync.Mutex
	cbSave       = map[string]any{"rc": -1, "raw": "none", "file": ""}
	cfgSync  = "none"
	cfgSyncM sync.Mutex
)

func setCfgSync(v string) {
	cfgSyncM.Lock()
	cfgSync = v
	cfgSyncM.Unlock()
}

func setCbSave(rc int, raw, file string) {
	cbMu.Lock()
	cbSave = map[string]any{"rc": rc, "raw": trim(raw, 200), "file": file}
	cbMu.Unlock()
}

func setCbLast(state string, codeLen int, errMsg string, tokenLen int) {
	cbMu.Lock()
	cbLast = map[string]any{"state": state, "codeLen": codeLen, "err": errMsg, "tokenLen": tokenLen}
	cbMu.Unlock()
}

func getCbLast() map[string]any {
	cbMu.Lock()
	defer cbMu.Unlock()
	out := map[string]any{}
	for k, v := range cbLast {
		out[k] = v
	}
	return out
}

func lastRegisterBody(n int) string {
	regMu.Lock()
	defer regMu.Unlock()
	if len(regLastRaw) > n {
		return regLastRaw[:n] + "…"
	}
	return regLastRaw
}

// rawHostCall 原始调用，返回 rc 与响应字节，供 /debug 用
func rawHostCall(method string, payload []byte) (int, string) {
	if !hostReady {
		return -1, "host not ready"
	}
	cMethod := C.CString(method)
	defer C.free(unsafe.Pointer(cMethod))
	var response C.cliproxy_buffer
	var req *C.uint8_t
	if len(payload) > 0 {
		req = (*C.uint8_t)(C.CBytes(payload))
		defer C.free(unsafe.Pointer(req))
	}
	rc := C.call_host_api(cMethod, req, C.size_t(len(payload)), &response)
	if response.ptr == nil {
		return int(rc), ""
	}
	defer C.free_host_buffer(response.ptr, response.len)
	return int(rc), string(C.GoBytes(unsafe.Pointer(response.ptr), C.int(response.len)))
}

// callHost 调宿主 API（如 host.auth.list）；未接宿主时返回 nil
func callHost(method string, payload []byte) map[string]any {
	if !hostReady {
		return nil
	}
	cMethod := C.CString(method)
	defer C.free(unsafe.Pointer(cMethod))
	var response C.cliproxy_buffer
	var req *C.uint8_t
	if len(payload) > 0 {
		req = (*C.uint8_t)(C.CBytes(payload))
		defer C.free(unsafe.Pointer(req))
	}
	rc := C.call_host_api(cMethod, req, C.size_t(len(payload)), &response)
	if rc != 0 || response.ptr == nil {
		return nil
	}
	defer C.free_host_buffer(response.ptr, response.len)
	raw := C.GoBytes(unsafe.Pointer(response.ptr), C.int(response.len))
	var env struct {
		OK     bool           `json:"ok"`
		Result map[string]any `json:"result"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil
	}
	if env.Result != nil {
		return env.Result
	}
	// 宿主也可能直接返回裸对象
	var plain map[string]any
	if err := json.Unmarshal(raw, &plain); err == nil {
		return plain
	}
	return nil
}

// authGet 取单个凭证文件内容；CPA 要求 auth_index，name 只是兜底
func authGet(name, authIndex string) map[string]any {
	var res map[string]any
	if authIndex != "" {
		raw, _ := json.Marshal(map[string]string{"auth_index": authIndex})
		res = callHost("host.auth.get", raw)
	}
	if res == nil && name != "" {
		raw, _ := json.Marshal(map[string]string{"name": name})
		res = callHost("host.auth.get", raw)
	}
	if res == nil {
		return nil
	}
	for _, key := range []string{"json", "file", "auth", "data"} {
		if m, ok := res[key].(map[string]any); ok {
			return m
		}
		if sv, ok := res[key].(string); ok && strings.HasPrefix(strings.TrimSpace(sv), "{") {
			var m map[string]any
			if json.Unmarshal([]byte(sv), &m) == nil {
				return m
			}
		}
	}
	return res
}

func firstStr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

func cpaFiles() []map[string]any {
	res := callHost("host.auth.list", []byte("{}"))
	if res == nil {
		return nil
	}
	arr, _ := res["files"].([]any)
	if arr == nil {
		arr, _ = res["Files"].([]any)
	}
	out := make([]map[string]any, 0, len(arr))
	for _, it := range arr {
		if m, ok := it.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// accountsFromCPA 把 CPA 已同步的 ModelScope 凭证转成账号条目（账号管理推送的那批）
func accountsFromCPA() []poolEntry {
	files := cpaFiles()
	out := make([]poolEntry, 0, len(files))
	for _, f := range files {
		name, _ := f["name"].(string)
		if name == "" {
			continue
		}
		provider, _ := f["provider"].(string)
		label, _ := f["label"].(string)
		low := strings.ToLower(name + " " + provider + " " + label)
		if !strings.Contains(low, "modelscope") && !strings.HasPrefix(name, "ms-") {
			continue
		}
		idx, _ := f["auth_index"].(string)
		detail := authGet(name, idx)
		if detail == nil {
			continue
		}
		token := firstStr(detail, "api_key", "apiKey", "api-key", "key")
		meta := map[string]any{}
		switch mv := detail["meta"].(type) {
		case map[string]any:
			meta = mv
		case string:
			_ = json.Unmarshal([]byte(mv), &meta)
		}
		user, site, cookie := "", "", ""
		if meta != nil {
			user, _ = meta["username"].(string)
			site, _ = meta["site"].(string)
			cookie, _ = meta["cookie"].(string)
		}
		base, _ := detail["base_url"].(string)
		if site == "" {
			if strings.Contains(base, "modelscope.cn") {
				site = "cn"
			} else {
				site = "intl"
			}
		}
		if user == "" {
			user = strings.TrimSuffix(name, ".json")
		}
		out = append(out, poolEntry{Label: name, Username: user, Site: site, Token: token, Cookie: cookie})
	}
	return out
}

// cpaCredentialNames 取 CPA 侧凭证名，用于标记"已同步 / 未同步"
func cpaCredentialIndex() (map[string]bool, map[string]bool) {
	out := map[string]bool{}
	oauth := map[string]bool{}
	res := callHost("host.auth.list", []byte("{}"))
	if res == nil {
		return out, oauth
	}
	arr, _ := res["files"].([]any)
	if arr == nil {
		arr, _ = res["Files"].([]any)
	}
	for _, it := range arr {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		isOAuth := false
		for _, k := range []string{"account_type", "AccountType"} {
			if v, ok := m[k].(string); ok && strings.EqualFold(v, "oauth") {
				isOAuth = true
			}
		}
		for _, k := range []string{"name", "Name", "id", "ID"} {
			if v, ok := m[k].(string); ok && v != "" {
				out[v] = true
				if isOAuth {
					oauth[v] = true
				}
			}
		}
	}
	return out, oauth
}

var (
	ckCacheMu sync.Mutex
	ckCache   = map[string]string{}
)

// needRelogin 判断 cookie 是否够用：openapi 需要 m_session_id/h_uid
func needRelogin(cookie string) bool {
	if cookie == "" {
		return true
	}
	return !strings.Contains(cookie, "m_session_id")
}

// ensureCookie 返回可用 cookie；必要时用邮箱+密码重登并缓存
func ensureCookie(user, site, cookie, email, pwd string) string {
	if !needRelogin(cookie) {
		return cookie
	}
	if email == "" || pwd == "" {
		return cookie
	}
	ckCacheMu.Lock()
	if v, ok := ckCache[user]; ok && !needRelogin(v) {
		ckCacheMu.Unlock()
		return v
	}
	ckCacheMu.Unlock()
	host := siteHost(site)
	if ck, err := loginModelScope(host, email, pwd); err == nil && !needRelogin(ck) {
		ckCacheMu.Lock()
		ckCache[user] = ck
		ckCacheMu.Unlock()
		return ck
	}
	return cookie
}

// quotaFetchJSON 给 CPA 额度管理页：按站点 earn/rules 拆三档
//   每日额度 = category_key=daily 的 amount 合计（200 登录 + 50 阿里云 = 250）
//   签到额度 = 有 daily_cap 的互动类规则（2 × 20 = 40），消费先扣
//   额外额度 = 总额度超出前两者之和的部分（有则显示）
func quotaFetchJSON(authIndex, name string) string {
	detail := authGet(name, authIndex)
	if detail == nil {
		return `{"groups":[],"summary":[],"error":"credential not found"}`
	}
	meta := map[string]any{}
	switch mv := detail["meta"].(type) {
	case map[string]any:
		meta = mv
	case string:
		_ = json.Unmarshal([]byte(mv), &meta)
	}
	user, _ := meta["username"].(string)
	site, _ := meta["site"].(string)
	cookie, _ := meta["cookie"].(string)
	email, pwd := "", ""
	if meta != nil {
		email, _ = meta["email"].(string)
		pwd, _ = meta["password"].(string)
	}
	token := firstStr(detail, "api_key", "apiKey", "api-key", "key")
	if user == "" {
		user = strings.TrimSuffix(name, ".json")
	}
	e := poolEntry{Username: user, Site: site, Token: token, Cookie: cookie}
	if token == "" {
		e.Cookie = ensureCookie(user, site, cookie, email, pwd)
	}
	v := fetchAccount(e)

	host := siteHost(site)
	dailyCap, checkinCap := 250, 40
	if caps, ok := ruleCaps(host, e.Token); ok {
		if caps[0] > 0 {
			dailyCap = caps[0]
		}
		if caps[1] > 0 {
			checkinCap = caps[1]
		}
	}

	total := v.Balance
	checkin := total
	if checkin > checkinCap {
		checkin = checkinCap
	}
	rest := total - checkin
	daily := rest
	if daily > dailyCap {
		daily = dailyCap
	}
	extra := rest - daily

	frac := func(remain, cap int) float64 {
		if cap <= 0 {
			return 0
		}
		f := float64(remain) / float64(cap)
		if f > 1 {
			f = 1
		}
		if f < 0 {
			f = 0
		}
		return f
	}

	groups := []map[string]any{
		{"displayName": "每日额度", "buckets": []map[string]any{{
			"bucketId": "daily", "window": "daily",
			"displayName":       fmt.Sprintf("%d/%d", daily, dailyCap),
			"remainingFraction": frac(daily, dailyCap),
		}}},
		{"displayName": "签到额度", "buckets": []map[string]any{{
			"bucketId": "checkin", "window": "daily",
			"displayName":       fmt.Sprintf("%d/%d（先扣）", checkin, checkinCap),
			"remainingFraction": frac(checkin, checkinCap),
		}}},
	}
	if extra > 0 {
		groups = append(groups, map[string]any{
			"displayName": "额外额度",
			"buckets": []map[string]any{{
				"bucketId": "extra", "window": "total",
				"displayName":       fmt.Sprintf("%d", extra),
				"remainingFraction": 1,
			}},
		})
	}

	summary := []map[string]any{
		{"key": "daily", "label": "每日额度", "value": daily, "format": "number", "unit": fmt.Sprintf("/%d", dailyCap)},
		{"key": "checkin", "label": "签到额度", "value": checkin, "format": "number", "unit": fmt.Sprintf("/%d", checkinCap)},
	}
	if extra > 0 {
		summary = append(summary, map[string]any{"key": "extra", "label": "额外额度", "value": extra, "format": "number"})
	}
	summary = append(summary,
		map[string]any{"key": "total", "label": "总额度", "value": total, "format": "number"},
		map[string]any{"key": "today_earned", "label": "今日收益", "value": v.TodayEarn, "format": "number"},
		map[string]any{"key": "today_spent", "label": "今日消耗", "value": v.TodayCost, "format": "number"},
	)

	out := map[string]any{
		"debug": map[string]any{
			"state": v.State, "err": v.Error, "site": site, "user": user,
			"dailyCap": dailyCap, "checkinCap": checkinCap, "balance": total,
		},
		"subscription": map[string]any{"plan": "Free", "tierName": "ModelScope"},
		"groups":       groups,
		"summary":      summary,
	}
	raw, _ := json.Marshal(out)
	return string(raw)
}

// autoToken 用登录后的 cookie 自动获取（或创建）ModelScope 访问令牌
func autoToken(host, cookie, email string) string {
	if ts := listTokens(host, cookie); len(ts) > 0 {
		return ts[0]
	}
	return createToken(host, cookie, email)
}

func listTokens(host, cookie string) []string {
	client := &http.Client{Timeout: httpTO}
	req, _ := http.NewRequest("GET", "https://"+host+"/api/v1/users/tokens", nil)
	req.Header.Set("Cookie", cookie)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Referer", "https://"+host+"/my/settings/tokens")
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	// 响应里令牌字段名不固定，逐个候选抓
	var out []string
	var probe any
	if json.Unmarshal(raw, &probe) != nil {
		return nil
	}
	var walk func(v any)
	walk = func(v any) {
		switch t := v.(type) {
		case map[string]any:
			for _, k := range []string{"token", "access_token", "accessToken", "value", "api_key"} {
				if sv, ok := t[k].(string); ok && strings.HasPrefix(sv, "ms-") {
					out = append(out, sv)
					return
				}
			}
			for _, vv := range t {
				walk(vv)
			}
		case []any:
			for _, vv := range t {
				walk(vv)
			}
		}
	}
	walk(probe)
	return out
}

func createToken(host, cookie, email string) string {
	client := &http.Client{Timeout: httpTO}
	name := "cli-proxy-api"
	if email != "" {
		name = "cpa-" + strings.SplitN(email, "@", 2)[0]
	}
	body, _ := json.Marshal(map[string]any{"name": name, "description": "created by CLIProxyAPI plugin"})
	req, _ := http.NewRequest("POST", "https://"+host+"/api/v1/users/tokens", strings.NewReader(string(body)))
	req.Header.Set("Cookie", cookie)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Referer", "https://"+host+"/my/settings/tokens")
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if ts := extractMsToken(string(raw)); ts != "" {
		return ts
	}
	// 创建失败就再列一次（可能站点要求页面创建）
	if ts := listTokens(host, cookie); len(ts) > 0 {
		return ts[0]
	}
	return ""
}

func extractMsToken(s string) string {
	i := strings.Index(s, "ms-")
	for i >= 0 {
		j := i + 3
		for j < len(s) {
			c := s[j]
			if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || c == '-' {
				j++
				continue
			}
			break
		}
		if j-i >= 20 {
			return s[i:j]
		}
		i = strings.Index(s[i+3:], "ms-")
		if i >= 0 {
			i += 3
		}
	}
	return ""
}

// ruleCaps 从 earn/rules 读出每日额度与签到额度的上限
func ruleCaps(host, token string) ([2]int, bool) {
	var caps [2]int
	client := &http.Client{Timeout: httpTO}
	req, _ := http.NewRequest("GET", "https://"+host+"/openapi/v1/magicubes/earn/rules", nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return caps, false
	}
	defer resp.Body.Close()
	var out struct {
		Data []struct {
			RuleKey   string `json:"rule_key"`
			Category  string `json:"category_key"`
			Amount    int    `json:"amount"`
			DailyCap  int    `json:"daily_cap"`
			ExpireDay int    `json:"expire_days"`
		} `json:"data"`
	}
	if json.NewDecoder(resp.Body).Decode(&out) != nil || len(out.Data) == 0 {
		return caps, false
	}
	for _, r := range out.Data {
		switch {
		case r.Category == "daily":
			// 每日额度：注册登录 200 + 绑定阿里云 50 = 250
			caps[0] += r.Amount
		case r.Category == "interaction" || r.RuleKey == "checkin" || r.RuleKey == "signin":
			// 签到额度：互动类每日任务（收藏/喜欢 2×20 = 40），消费先扣
			if r.DailyCap > 0 {
				caps[1] += r.Amount * r.DailyCap
			} else {
				caps[1] += r.Amount
			}
		}
	}
	return caps, true
}

func boolFrac(ok bool) float64 {
	if ok {
		return 1
	}
	return 0
}

func maybeSyncPool() {
	poolMu.Lock()
	lastPoolSync = time.Now()
	poolMu.Unlock()
	if toks := gatherTokens(); len(toks) > 0 {
		if err := syncProviderKeys(toks); err != nil {
			setCfgSync("pool: " + err.Error())
		} else {
			setCfgSync(fmt.Sprintf("pool: %d keys", len(toks)))
		}
	}
}

func buildSummary() summaryView {
	maybeSyncPool()
	mu.Lock()
	defer mu.Unlock()

	if cache != nil && time.Since(cacheAt) < cacheTTL {
		cp := *cache
		rc, raw := rawHostCall("host.auth.list", []byte("{}"))
		if len(raw) > 160 {
			raw = raw[:160] + "…"
		}
		cp.HostErr = fmt.Sprintf("cached hostReady=%v rc=%d raw=%s", hostReady, rc, raw)
		return cp
	}

	entries, path, err := loadAccounts()
	out := summaryView{BuildTag: "0.4.1", GeneratedAt: time.Now().Unix(), Source: path}
	if err != nil {
		out.Accounts = []accountView{{Username: "-", State: "error", Error: err.Error()}}
		cache, cacheAt = &out, time.Now()
		return out
	}

	views := make([]accountView, 0, len(entries))
	var wg sync.WaitGroup
	var mux sync.Mutex
	sem := make(chan struct{}, 6)
	for _, e := range entries {
		e.Cookie = ensureCookie(e.Username, e.Site, e.Cookie, e.Email, e.Password)
		wg.Add(1)
		go func(e poolEntry) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			v := fetchAccount(e)
			mux.Lock()
			views = append(views, v)
			mux.Unlock()
		}(e)
	}
	wg.Wait()

	sort.Slice(views, func(i, j int) bool {
		if views[i].Balance != views[j].Balance {
			return views[i].Balance > views[j].Balance
		}
		return views[i].Username < views[j].Username
	})
	synced, oauthNames := cpaCredentialIndex()
	out.HostFiles = len(cpaFiles())
	if !hostReady {
		out.HostErr = "host not ready"
	} else if len(out.Accounts) > 0 && len(cpaFiles()) == 0 {
		out.HostErr = "host.auth.list 返回 0 条"
	}
	for i := range views {
		key := "ms-" + strings.ToLower(strings.ReplaceAll(views[i].Username, " ", ""))
		for name := range synced {
			if strings.Contains(strings.ToLower(name), strings.ToLower(views[i].Username)) {
				views[i].CPA = true
				break
			}
		}
		_ = key
		for name := range oauthNames {
			if strings.Contains(strings.ToLower(name), strings.ToLower(views[i].Username)) {
				views[i].OAuth = true
				break
			}
		}
		if views[i].OAuth && !views[i].HasCookie {
			views[i].NeedFix = "OAuth 凭证缺 cookie，需在 CPA 侧重新授权"
		}
	}
	for _, v := range views {
		out.TotalBal += v.Balance
		out.TotalEarn += v.TodayEarn
		out.TotalCost += v.TodayCost
	}
	out.Count = len(views)
	out.Accounts = views
	cache, cacheAt = &out, time.Now()
	return out
}

// ── 工具 ───────────────────────────────────────────────────────

func okEnvelope(result string) ([]byte, error) {
	return json.Marshal(envelope{OK: true, Result: json.RawMessage(result)})
}

func errorEnvelope(code, message string) []byte {
	raw, _ := json.Marshal(envelope{OK: false, Error: &envelopeError{Code: code, Message: message}})
	return raw
}

func writeResponse(response *C.cliproxy_buffer, raw []byte) {
	if response == nil || len(raw) == 0 {
		return
	}
	ptr := C.CBytes(raw)
	if ptr == nil {
		return
	}
	response.ptr = ptr
	response.len = C.size_t(len(raw))
}

// 供 dashboard 内联使用（不放外部资源）

// ── OAuth 风格登录（ModelScope 无 OAuth，用插件托管的登录页 + 轮询）──────

type loginState struct {
	state   string
	expires time.Time
	mu      sync.Mutex
	done    bool
	email   string
	cred    map[string]any
	errMsg  string
}

var (
	loginMu     sync.Mutex
	loginStates = map[string]*loginState{}
)

func newLoginState() *loginState {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	st := &loginState{state: hex.EncodeToString(b), expires: time.Now().Add(10 * time.Minute)}
	loginMu.Lock()
	loginStates[st.state] = st
	loginMu.Unlock()
	return st
}

func (s *loginState) url() string {
	c := currentCfg()
	redirect := c.OAuthRedirect
	if redirect == "" {
		redirect = "http://127.0.0.1:2222/v0/resource/plugins/" + pluginID + "/callback"
	}
	if strings.TrimSpace(c.OAuthClientID) == "" {
		// 未配置 OAuth 应用时退回插件自带登录页
		return "/v0/resource/plugins/" + pluginID + "/login?state=" + s.state
	}
	cid, _ := oauthPair(c)
	host := oauthHost(c)
	q := url.Values{}
	q.Set("client_id", cid)
	q.Set("redirect_uri", pickRedirect(c))
	q.Set("response_type", "code")
	// 官方 scope：openid profile api-inference（api-inference 才能调推理）
	sc := strings.TrimSpace(c.OAuthScope)
	if sc == "" {
		sc = "openid profile api-inference"
	}
	q.Set("scope", sc)
	q.Set("state", s.state)
	return "https://" + host + "/oauth/authorize?" + q.Encode()
}

// exchangeCode 用官方 /oauth/token 换取访问令牌（OAuth 授权码模式）
// gatherTokens 汇总所有账号的 token（CPA 凭证 + 账号 JSON），用于 provider key 池
func gatherTokens() []string {
	seen := map[string]bool{}
	out := []string{}
	add := func(t string) {
		t = strings.TrimSpace(t)
		if t == "" || seen[t] {
			return
		}
		seen[t] = true
		out = append(out, t)
	}
	if list := accountsFromCPA(); len(list) > 0 {
		for _, e := range list {
			add(e.Token)
		}
	}
	if list, _, err := loadAccounts(); err == nil {
		for _, e := range list {
			add(e.Token)
		}
	}
	return out
}

// syncProviderKeys 把整池 token 写进 provider 的 keys（多 key 轮换，内容不变则跳过）
func syncProviderKeys(tokens []string) error {
	if len(tokens) == 0 {
		return fmt.Errorf("没有可用 token")
	}
	if len(tokens) > 50 {
		tokens = tokens[:50]
	}
	path := os.Getenv("CLIPROXY_CONFIG")
	if path == "" {
		path = "config.yaml"
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	src := string(raw)
	idx := strings.Index(src, `name: "modelscope"`)
	if idx < 0 {
		return fmt.Errorf("配置里没有 name: \"modelscope\" 的 provider")
	}
	k := strings.Index(src[idx:], "keys:")
	if k < 0 {
		return fmt.Errorf("provider 下没有 keys")
	}
	abs := idx + k // 指向 "keys:" 的 k
	after := abs + len("keys:")
	m := strings.Index(src[after:], "\n      models:")
	if m < 0 {
		return fmt.Errorf("keys 段没有终点")
	}
	blkEnd := after + m
	old := src[abs:blkEnd]

	var b strings.Builder
	b.WriteString("keys:\n")
	for _, t := range tokens {
		b.WriteString("        - api-key: \"" + t + "\"\n")
	}
	b.WriteString("     ")
	fresh := b.String()
	if strings.TrimSpace(old) == strings.TrimSpace(fresh) {
		return nil // 已经是这池子，不用改写
	}
	_ = os.WriteFile(path+".bak", raw, 0o600)
	out := src[:abs] + fresh + src[blkEnd:]
	return os.WriteFile(path, []byte(out), 0o600)
}

// syncProviderKey 把新 token 写进 CPA 配置里的 provider keys，并让文件监听重载
// 插件与 CPA 同进程、同工作目录（/opt/cliproxyapi），直接改 ./config.yaml
func syncProviderKey(token string) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return fmt.Errorf("token 为空")
	}
	path := os.Getenv("CLIPROXY_CONFIG")
	if path == "" {
		path = "config.yaml"
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	src := string(raw)
	idx := strings.Index(src, `name: "modelscope"`)
	if idx < 0 {
		return fmt.Errorf("配置里没有 name: \"modelscope\" 的 provider")
	}
	rest := src[idx:]
	k := strings.Index(rest, "- api-key:")
	if k < 0 {
		return fmt.Errorf("provider 下没有 keys")
	}
	abs := idx + k
	lineEnd := strings.Index(src[abs:], "\n")
	if lineEnd < 0 {
		return fmt.Errorf("格式异常")
	}
	lineEnd += abs
	newLine := "- api-key: \"" + token + "\""
	out := src[:abs] + newLine + src[lineEnd:]
	_ = os.WriteFile(path+".bak", raw, 0o600)
	return os.WriteFile(path, []byte(out), 0o600)
}

// pickRedirect 从配置里选回调地址（支持 "本地;公网" 两条）
func pickRedirect(c pluginCfg) string {
	local := "http://127.0.0.1:2222/v0/resource/plugins/" + pluginID + "/callback"
	public := "https://yizutt.xyz/v0/resource/plugins/" + pluginID + "/callback"
	raw := strings.TrimSpace(c.OAuthRedirect)
	if raw == "" {
		if c.PreferPublic {
			return public
		}
		return local
	}
	parts := []string{}
	for _, p := range strings.Split(raw, ";") {
		if v := strings.TrimSpace(p); v != "" {
			parts = append(parts, v)
		}
	}
	if len(parts) == 0 {
		return local
	}
	if c.PreferPublic {
		for _, p := range parts {
			if strings.HasPrefix(p, "https://") {
				return p
			}
		}
	}
	for _, p := range parts {
		if strings.Contains(p, "127.0.0.1") || strings.Contains(p, "localhost") {
			return p
		}
	}
	return parts[0]
}

// oauthPair 按 oauth_site 取对应站点的 client_id/secret
func oauthPair(c pluginCfg) (string, string) {
	if strings.EqualFold(strings.TrimSpace(c.OAuthSite), "cn") {
		if c.ClientIDCN != "" {
			return c.ClientIDCN, c.SecretCN
		}
	}
	return c.OAuthClientID, c.OAuthSecret
}

func oauthHost(c pluginCfg) string {
	if strings.EqualFold(strings.TrimSpace(c.OAuthSite), "cn") && c.ClientIDCN != "" {
		return "modelscope.cn"
	}
	return "modelscope.ai"
}

func exchangeCode(code, state string) (string, error) {
	c := currentCfg()
	redirect := pickRedirect(c)
	form := url.Values{}
	cid, sec := oauthPair(c)
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("client_id", cid)
	if sec != "" {
		form.Set("client_secret", sec)
	}
	form.Set("redirect_uri", redirect)
	client := &http.Client{Timeout: httpTO}
	req, _ := http.NewRequest("POST", "https://"+oauthHost(c)+"/oauth/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", fmt.Errorf("token 响应无法解析: %s", trim(string(raw), 120))
	}
	if e, ok := out["error"].(string); ok && e != "" {
		return "", fmt.Errorf("%s: %v", e, out["error_description"])
	}
	for _, k := range []string{"access_token", "token", "api_key"} {
		if v, ok := out[k].(string); ok && v != "" {
			return v, nil
		}
	}
	if t := extractMsToken(string(raw)); t != "" {
		return t, nil
	}
	return "", fmt.Errorf("响应里没有 access_token: %s", trim(string(raw), 120))
}

func getLoginState(state string) *loginState {
	loginMu.Lock()
	defer loginMu.Unlock()
	return loginStates[state]
}

// loginSubmit 处理登录页表单：邮箱 + 密码 → RSA 登录 → 换取 cookie/token
func loginSubmit(state, email, password, site string) error {
	return loginSubmitToken(state, email, password, "", site)
}

// loginSubmitToken 允许只给 token（ModelScope 的 ms-xxx），跳过账号密码登录
func loginSubmitToken(state, email, password, token, site string) error {
	st := getLoginState(state)
	if st == nil {
		return fmt.Errorf("state 无效")
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	host := siteHost(site)
	ck := ""
	if password != "" {
		var err error
		ck, err = loginModelScope(host, email, password)
		if err != nil && token == "" {
			st.errMsg = err.Error()
			return err
		}
	}
	base := "https://api-inference.modelscope.ai/v1"
	if host == "modelscope.cn" {
		base = "https://api-inference.modelscope.cn/v1"
	}
	// 取站点模型目录（写进凭证，插件同时通过 model.static 提供）
	ids := fetchModelIDs(base, "")
	// 自动获取 token：登录拿到的 cookie 可以直接列/建访问令牌，无需用户手动粘
	if token == "" && ck != "" {
		if t := autoToken(host, ck, email); t != "" {
			token = t
		}
	}
	cred := map[string]any{
		"type":     "openai-compatibility",
		"base_url": base,
		"api_key":  token,
		"headers":  map[string]any{"X-ModelScope-User": email},
		"meta":     map[string]any{"site": site, "username": email, "cookie": ck, "password": password, "email": email, "token": token},
	}
	if len(ids) > 0 {
		ms := make([]map[string]any, 0, len(ids))
		for _, id := range ids {
			ms = append(ms, map[string]any{"name": id, "alias": id})
		}
		cred["models"] = ms
	}
	st.email = email
	st.cred = cred
	st.done = true
	return nil
}

func pollLogin(state string) string {
	st := getLoginState(state)
	if st == nil {
		return `{"Status":"error","Message":"state 无效或已过期"}`
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.errMsg != "" {
		return fmt.Sprintf(`{"Status":"error","Message":%q}`, st.errMsg)
	}
	if !st.done {
		return `{"Status":"pending","Message":"请在插件登录页完成账号登录"}`
	}
	return `{"Status":"success","Message":"登录成功","Auth":` + authJSON(st.email, st.cred) + `}`
}

func authJSON(email string, cred map[string]any) string {
	raw, _ := json.Marshal(cred)
	id := strings.ReplaceAll(email, "@", "-")
	if strings.TrimSpace(id) == "" {
		if u, ok := cred["meta"].(map[string]any); ok {
			if s2, ok2 := u["username"].(string); ok2 && s2 != "" {
				id = s2
			}
		}
	}
	if strings.TrimSpace(id) == "" {
		id = "oauth-" + strconv.FormatInt(time.Now().Unix(), 36)
	}
	return fmt.Sprintf(`{"Provider":"modelscope","ID":%q,"FileName":%q,"Label":"ModelScope %s","StorageJSON":%q,"Metadata":{"type":"openai-compatibility","site":"%s"}}`,
		id, "ms-modelscope-"+id+".json", email, base64.StdEncoding.EncodeToString(raw), cred["base_url"])
}

func parseAuth(storageB64 string) string {
	raw, err := base64.StdEncoding.DecodeString(storageB64)
	if err != nil {
		return `{"Handled":false}`
	}
	var cred map[string]any
	if json.Unmarshal(raw, &cred) != nil {
		return `{"Handled":false}`
	}
	meta, _ := cred["meta"].(map[string]any)
	email := ""
	if meta != nil {
		email, _ = meta["email"].(string)
		if email == "" {
			email, _ = meta["username"].(string)
		}
	}
	return `{"Handled":true,"Auth":` + authJSON(email, cred) + `}`
}

func refreshAuth(storageB64 string) string {
	raw, err := base64.StdEncoding.DecodeString(storageB64)
	if err != nil {
		return `{"Auth":null}`
	}
	var cred map[string]any
	if json.Unmarshal(raw, &cred) != nil {
		return `{"Auth":null}`
	}
	meta, _ := cred["meta"].(map[string]any)
	email, pwd, site := "", "", "intl"
	if meta != nil {
		email, _ = meta["email"].(string)
		pwd, _ = meta["password"].(string)
		if sv, ok := meta["site"].(string); ok && sv != "" {
			site = sv
		}
	}
	if email == "" || pwd == "" {
		return `{"Auth":null}`
	}
	ck, err := loginModelScope(siteHost(site), email, pwd)
	if err != nil {
		return fmt.Sprintf(`{"Auth":null,"Error":%q}`, err.Error())
	}
	if meta == nil {
		meta = map[string]any{}
	}
	meta["cookie"] = ck
	cred["meta"] = meta
	return `{"Auth":` + authJSON(email, cred) + `,"NextRefreshAfter":"` + time.Now().Add(6*time.Hour).Format(time.RFC3339) + `"}`
}

// fetchModelIDs 取站点模型目录
func fetchModelIDs(base, token string) []string {
	client := &http.Client{Timeout: httpTO}
	req, _ := http.NewRequest("GET", base+"/models", nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if json.NewDecoder(resp.Body).Decode(&out) != nil {
		return nil
	}
	ids := make([]string, 0, len(out.Data))
	for _, m := range out.Data {
		if m.ID != "" {
			ids = append(ids, m.ID)
		}
	}
	return ids
}

func modelStaticJSON() string {
	ids := fetchModelIDs("https://api-inference.modelscope.ai/v1", "")
	if len(ids) == 0 {
		return `{"Provider":"modelscope","Models":[]}`
	}
	var b strings.Builder
	b.WriteString(`{"Provider":"modelscope","Models":[`)
	for i, id := range ids {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(fmt.Sprintf(`{"ID":%q,"Object":"model","OwnedBy":"modelscope","DisplayName":%q,"SupportedGenerationMethods":["chat"],"UserDefined":true}`, id, id))
	}
	b.WriteString(`]}`)
	return b.String()
}
