# ModelScope Token Usage · CPA 插件

CLIProxyAPI 插件（C ABI 动态库），在 CPA 管理后台里展示每个 ModelScope 账号的
**余额 / 今日收益 / 今日消耗 / 可用状态**。

参考项目：[zhumengling/codex-token-usage](https://github.com/zhumengling/codex-token-usage)

## 数据来源

| 指标 | 接口 |
|---|---|
| 余额 | `GET /openapi/v1/magicubes/balance` |
| 今日收益 | `GET /openapi/v1/magicubes/earn/rules`（累加 `today_earned_amount`） |
| 今日消耗 | `GET /openapi/v1/magicubes/transactions?type=SPEND_CONFIRM` |
| 站点 | `.cn` / `.ai` 按账号 `site` 字段自动切换 |

鉴权用账号自带的 `cookie`；没有 cookie 的号标 `no-cookie`，cookie 过期标 `cookie-invalid`。

## 安装

```bash
./build.sh                 # 本机架构
# 或交叉编译（需对应 gcc）：
CC=aarch64-linux-gnu-gcc CGO_ENABLED=1 GOOS=linux GOARCH=arm64 \
  go build -buildmode=c-shared -o dist/linux-arm64/ms-token-usage.so .
```

放到 CPA 插件目录：

```
plugins/linux/amd64/ms-token-usage.so
plugins/linux/arm64/ms-token-usage.so
plugins/darwin/arm64/ms-token-usage.dylib
plugins/windows/amd64/ms-token-usage.dll
```

## 配置

```yaml
plugins:
  enabled: true
  configs:
    ms-token-usage:
      enabled: true
      priority: 120
```

账号文件默认路径（可用环境变量 `MS_ACCOUNTS_FILE` 覆盖）：

```
~/.cli-proxy-api/modelscope-accounts.json
```

格式即 mspool 导出格式：

```json
{"app":"mspool","format":1,"accounts":[
  {"username":"xxx","email":"a@b.c","password":"…","site":"intl",
   "token":"ms-…","cookie":"acw_tc=…; m_session_id=…"}
]}
```

## 资源路由

| 路径 | 内容 |
|---|---|
| `/v0/resource/plugins/ms-token-usage/` | HTML 面板（跟随系统深浅色） |
| `/v0/resource/plugins/ms-token-usage/summary` | JSON |

JSON 结构：

```json
{"generatedAt":1796841451,"count":3,"totalBalance":490,
 "totalTodayEarned":580,"totalTodaySpent":9224,
 "accounts":[{"username":"for.msn","site":"modelscope.ai",
   "balance":290,"todayEarned":290,"todaySpent":4446,
   "hasCookie":true,"hasToken":true,"state":"active"}]}
```

## 缓存

60 秒内存缓存；页面「刷新」会重新拉取。

## v1.4.1 账号池统一聚合

面板/额度任一请求会触发一次聚合：

```
所有账号（CPA 凭证 + 账号 JSON）
  → 去重 token
  → 整体写入 config.yaml 里 provider 的 keys[]（最多 50 条，多 key 轮换）
  → CPA 文件监听自动重载
```

实测：Manager 同步 31 个号 → 面板 `/summary` 触发聚合 → provider keys 变成 31 条 →
`/v1/models` 38 个、`/v1/chat/completions` 200（Qwen3.8-27B 回「你好。」，Qwen4-35B-A3B 回「2」）。

幂等：内容没变化不重写文件；写入前留 `config.yaml.bak`。

## v1.3.0 OAuth 全链路自动（登录 → 令牌 → 凭证 → 配置 → 下游可用）

```
用户点 OAuth 登录
  → 官方授权页（scope: openid profile api-inference）
  → 回调 /callback?code=…&state=…
  → POST /oauth/token 换 access_token（JWT，含 api-inference 权限）
  → host.auth.save 落凭证（api_key + 38 个模型）
  → 自动改写 config.yaml 里 provider 的 keys[0].api-key
     （CPA 有文件监听，改完即时生效）
  → 下游 /v1/models + /v1/chat/completions 直接可用
```

关键点：

| 项 | 说明 |
|---|---|
| scope | 必须含 **`api-inference`**，否则推理 401（额度接口仍可用） |
| 凭证 token | OAuth access_token 是 JWT，`ms_oauth_…` 前缀 |
| 路由 | CPA 对 openai-compatibility 用 **config 里的 keys**，不是凭证的 api_key → 所以必须同步写回 config |
| 配置写入 | 插件与 CPA 同进程同 cwd，直接改 `./config.yaml`，备份 `.bak` |

## v0.8.0 配额管理（三档额度）已打通

能力声明 `quota_provider: true`（这才是 CPA 认的标志，不是 `supports_quota`），
`/v8/management/plugins/ms-token-usage/quota` 返回：

```
每日额度  132 /250       ← category_key=daily 的规则合计（登录 200 + 绑定阿里云 50）
签到额度   40 /40（先扣） ← 互动类规则 amount×daily_cap（收藏/喜欢 2×20）
额外额度   （有则显示）    ← 总额度超出以上两者的部分
总额度    172
今日收益  290
今日消耗  4846
```

数据来源：

| 数据 | 接口 |
|---|---|
| 余额 | `GET {site}/openapi/v1/magicubes/balance` + `Authorization: Bearer ms-xxx` |
| 额度规则 | `GET {site}/openapi/v1/magicubes/earn/rules` |
| 消费/收益 | `GET {site}/openapi/v1/magicubes/transactions` |

**关键发现**：magicubes 接口支持 **Bearer token 鉴权**（不需要 cookie），
所以凭证里只要 `api_key` 就能查额度。

### 登录页支持三种导入

```
邮箱+密码        → RSA 登录换 cookie（ModelScope 最近对直连登录返回 system error）
邮箱+token       → 只写 token（额度查询用这个）
直接 /save?name=&token=&site= → 走 host.auth.save 落盘
```

## v0.6.0 做成"原版插件"：auth + model + panel

能力声明：

```json
{"management_api":true,"auth_provider":true,"model_provider":true,"supports_quota":true}
```

### 参考原版（Kimi）的做法

Kimi 在 `internal/auth/kimi` 里用 **OAuth2 device flow**：
`/api/oauth/device_authorization` 取 device_code → 用户浏览器授权 → `/api/oauth/token` 换 token。

ModelScope 没有 OAuth，改用等价结构：**插件托管的登录页 + 轮询**

```
auth.identifier   → {"identifier":"modelscope"}
auth.login.start  → {"Provider":"modelscope","URL":"/v0/resource/plugins/ms-token-usage/login?state=…",
                     "State":"…","ExpiresAt":"…"}
auth.login.poll   → pending / success + Auth{Provider,ID,FileName,Label,StorageJSON,Metadata}
auth.refresh      → 用 meta.email + meta.password 重新登录，换新 cookie
auth.parse        → 解析 StorageJSON，回填 Auth
model.static      → 站点 /v1/models 的 38 个模型
```

登录页 `GET /v0/resource/plugins/ms-token-usage/login?state=…&email=…&password=…&site=intl`
→ RSA 登录 ModelScope → 取 cookie → 拉模型目录 → 组凭证 JSON（含 models + meta）。

### 真机实测（CPA 8.1.20）

| 项 | 结果 |
|---|---|
| `supports_oauth` | **true**，`oauth_provider=modelscope` |
| `GET /v8/management/oauth/auth-url?provider=modelscope` | 200，返回插件登录页 URL |
| 登录页提交 | 200「登录成功」，CPA 自动落盘 `ms-modelscope-tmpzq641026-yizutt.xyz.json` |
| 凭证内容 | `base_url` + `api_key` + `meta{cookie,email,password,site}` + **38 个 models** |
| `model_provider` | 关掉 config 的 provider 后 `/v1/models` 仍是 **38**（来自插件） |
| 路由 | 仍需 config 里 provider 的 `base-url`（否则 chat 报 `missing provider baseURL`） |
| `supports_quota` | 仍为 false，`/plugins/{id}/quota` 404 |

### 资源路由只能 GET

CPA 的 `management.handle` 只接受 GET，POST 直接 404 → 面板按钮与登录表单全部改成 GET。

## v0.5.0 尝试接入额度管理（quota.*）

插件实现了 `quota.identifier` / `quota.describe` / `quota.fetch` / `quota.reset`，
并在 `plugin.register` 里声明 `supports_quota`。

**实测结论（CPA 8.1.20）：这条路走不通。**

```
POST /v8/management/plugins/ms-token-usage/quota
→ 404 {"error":"quota provider not found for plugin"}
```

原因：CPA 的插件能力表里没有 quota（官方 examples 只有 usage / management-api / executor / auth 等），
`/plugins/{id}/quota` 只对**内置的 OAuth 额度提供方**（Copilot / Devin / Muse / Kimi）开放。
第三方插件无法注册成 quota provider。

额度数据仍通过插件面板提供：

```
/v0/resource/plugins/ms-token-usage/panel     余额 / 今日收益 / 今日消耗 / 模型数
/v0/resource/plugins/ms-token-usage/summary   同上 JSON
```

## v0.4.1 修 host.auth.get 调用

CPA 的 `host.auth.get` **要 `auth_index` 不是 `name`**，且返回体是 `result.json`（不是 `result.file`）。
之前两处都写错，导致：`hostFiles` 有值但账号名/站点/cookie 全是空 → 全部 `no-cookie`、余额 0、模型能读但没有额度。

修正后真机实测（29 个号）：

```
count=29  hostFiles=29
总余额=6993  今日收益=8370  今日消耗=108597
tmpy01        modelscope.ai  bal=382 +290 models=38 active
Yizutt       modelscope.cn   bal=…   active
active: 29/29
```

## v0.4.0 账源改用 CPA 凭证（账号管理同步过来的那批）

不放大文件也能用：**账号管理 APK 同步到 CPA 的凭证就是账源**。

```
读取顺序：
  ① accounts_file 配置的 JSON（或默认 ~/.cli-proxy-api/modelscope-accounts.json）
  ② 没有 → host.auth.list + host.auth.get 读 CPA 凭证
       api_key  → token
       meta.username / meta.site → 账号与站点
       meta.cookie → 额度查询用（账号管理同步时带入）
```

JSON 里 `source` 字段会显示 `cpa:auth-files` 表示命中第二路。

注意：账源是 CPA 凭证时，`/refresh` 拿到的 cookie 写不回 CPA（宿主无写凭证接口），
需要在账号管理 APK 里重新「同步 CPA」。

## v0.3.1 修正面板路由

CPA 不接受 `Path: "/"` 作为资源路径（注册后菜单列表里没有它，访问 404）。
面板改注册在 **`/panel`**：

```
/v0/resource/plugins/ms-token-usage/panel     ← 面板（HTML）
/v0/resource/plugins/ms-token-usage/summary   ← JSON
```

配置项 schema 补齐 `concurrency` 与 `auto_refresh`。

## v0.3.0 配置与批量续期

```yaml
plugins:
  enabled: true
  configs:
    ms-token-usage:
      enabled: true
      priority: 120
      accounts_file: "~/.cli-proxy-api/modelscope-accounts.json"
      refresh_seconds: 60      # 额度缓存秒数
      concurrency: 6           # 并发采集数
      auto_refresh: false      # 预留：采集时自动续期失效 cookie
```

新增接口：

| 路径 | 作用 |
|---|---|
| `POST .../refresh?name=<账号>` | 单号续期（邮箱+密码重登，写回 cookie） |
| `POST .../refreshall` | 全部账号续期，返回 `{ok,results:[{name,ok,err}]}` |

面板右上角新增「全部续期」按钮。

`accounts_file` 支持 `~/` 展开；配置变更会立即清缓存。

## v0.2.0 三项增强

| 问题 | 处理 |
|---|---|
| **读不到模型** | 每个账号用其 `token` 调 `{base}/v1/models`，面板显示 **模型数 + 前 3 个模型名**；`tokenOk=false` 时提示"token 读不到模型" |
| **不能续费凭证** | 每行有「续期」按钮 → `POST .../refresh?name=<账号>`，用 JSON 里的邮箱+密码走 RSA 登录，拿新 cookie 并**写回账号文件**（`0o600`），同时清缓存 |
| **不支持 OAuth 凭证** | 通过 `host.auth.list` 读取 `account_type`，OAuth 凭证标 `OAuth` 徽标；OAuth 且无 cookie 时提示"需在 CPA 侧重新授权" |

新增 JSON 字段：`modelCount / modelHint / tokenOk / oauth / needFix`。

## 已验证

- `plugin.register` / `management.register` / `management.handle` 协议在本地用 C 宿主程序
  (`dlopen` + 直接调用导出符号) 跑通。
- 用真实账号文件实测：余额 326、今日收益 580、今日消耗 9220，**每个号 `modelCount=38`、`tokenOk=true`**。
- `/refresh?name=Yuzutt` 实测返回 `{"ok":true,"cookieLen":128}`，账号文件里的 cookie 被就地更新。
