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
	"encoding/json"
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
	pluginVer  = "0.1.0"
	repoURL    = "https://github.com/Uivtt/ms-token-usage"
	cacheTTL   = 60 * time.Second
	httpTO     = 15 * time.Second
)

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
	Error     string `json:"error,omitempty"`
	FetchedAt int64  `json:"fetchedAt"`
}

type summaryView struct {
	GeneratedAt int64         `json:"generatedAt"`
	Count       int           `json:"count"`
	TotalBal    int           `json:"totalBalance"`
	TotalEarn   int           `json:"totalTodayEarned"`
	TotalCost   int           `json:"totalTodaySpent"`
	Source      string        `json:"source"`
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
		`"ConfigFields":[` +
		`{"Name":"账号文件","Key":"accounts_file","Type":"string","Description":"mspool 导出 JSON 路径，留空用默认 ~/.cli-proxy-api/modelscope-accounts.json"},` +
		`{"Name":"刷新秒数","Key":"refresh_seconds","Type":"number","Description":"额度缓存秒数，默认 60"}` +
		`]}`
}

func handleMethod(method string, body []byte) ([]byte, error) {
	switch method {
	case "plugin.register", "plugin.reconfigure":
		return okEnvelope(`{"schema_version":1,"metadata":` + metadataJSON() +
			`,"capabilities":{"management_api":true}}`)
	case "management.register":
		return okEnvelope(`{"resources":[` +
			`{"Path":"/","Menu":"ModelScope 额度","Description":"账号额度面板：余额、今日收益、今日消耗"},` +
			`{"Path":"/summary","Menu":"ModelScope 额度 JSON","Description":"同一份数据的 JSON 版本"}` +
			`]}`)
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
	if path == "" || path == "/" {
		return jsonResource(200, "text/html; charset=utf-8", []byte(dashboardHTML()))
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

// ── 数据采集 ───────────────────────────────────────────────────

func accountsFile() string {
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
		return nil, path, err
	}
	var pf poolFile
	if err := json.Unmarshal(raw, &pf); err == nil && len(pf.Accounts) > 0 {
		return pf.Accounts, path, nil
	}
	var arr []poolEntry
	if err := json.Unmarshal(raw, &arr); err == nil && len(arr) > 0 {
		return arr, path, nil
	}
	return nil, path, fmt.Errorf("无法解析账号文件：%s", path)
}

func siteHost(site string) string {
	switch strings.ToLower(strings.TrimSpace(site)) {
	case "cn", "modelscope-cn", "modelscope.cn":
		return "modelscope.cn"
	default:
		return "modelscope.ai"
	}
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
	if !v.HasCookie {
		v.State = "no-cookie"
		return v
	}

	client := &http.Client{Timeout: httpTO}
	get := func(path string) (map[string]any, error) {
		req, _ := http.NewRequest("GET", "https://"+host+path, nil)
		req.Header.Set("Cookie", e.Cookie)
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
	return env.Result
}

// cpaCredentialNames 取 CPA 侧凭证名，用于标记"已同步 / 未同步"
func cpaCredentialNames() map[string]bool {
	out := map[string]bool{}
	res := callHost("host.auth.list", []byte("{}"))
	if res == nil {
		return out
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
		for _, k := range []string{"name", "Name", "id", "ID"} {
			if v, ok := m[k].(string); ok && v != "" {
				out[v] = true
			}
		}
	}
	return out
}

func buildSummary() summaryView {
	mu.Lock()
	defer mu.Unlock()

	if cache != nil && time.Since(cacheAt) < cacheTTL {
		return *cache
	}

	entries, path, err := loadAccounts()
	out := summaryView{GeneratedAt: time.Now().Unix(), Source: path}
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
	synced := cpaCredentialNames()
	for i := range views {
		key := "ms-" + strings.ToLower(strings.ReplaceAll(views[i].Username, " ", ""))
		for name := range synced {
			if strings.Contains(strings.ToLower(name), strings.ToLower(views[i].Username)) {
				views[i].CPA = true
				break
			}
		}
		_ = key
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
