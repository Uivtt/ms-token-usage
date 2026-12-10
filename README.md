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

## 已验证

- `plugin.register` / `management.register` / `management.handle` 协议在本地用 C 宿主程序
  (`dlopen` + 直接调用导出符号) 跑通。
- 用真实账号文件（3 个号）实测返回：余额 490、今日收益 580、今日消耗 9224。
