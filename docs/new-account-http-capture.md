# 全部账号 HTTP 脱敏抓包

在「新号自动代理设置」勾选「启用全部账号脱敏抓包」并保存。开关独立于代理，默认关闭，对全部已有及以后添加的账号生效，包含已激活、已开通 iTunes 和登录失败的账号。关闭开关时全部停止；清除代理不改变此设置。配置及 `/api/proxy` 沿用 `trace_new_accounts` 字段，字段名仅用于兼容，含义已改为全部账号。

采集继续覆盖已接入的登录、iCloud 激活、邮箱初始化，以及 iTunes 登录、检查和开通中的 HTTP 请求与响应，包含独立子进程。保存设置和 dashboard 启动时，会为全部账号同步现有 `onboarding-http-trace.json` 标记，新账号按当前设置创建标记。账号重连、失败重试和重启沿用全局开关，iTunes 开通后继续采集。标记同步失败时，设置响应返回 `ok:false`，`message` 及 `proxy.trace_sync_error` 显示账号 ID 和原因；读取设置也返回 `trace_sync_error`，界面保留错误提示，可在修复目录写权限后再次保存重试。设置已保存不代表全部账号都同步成功。

新版 HTTP 客户端每次请求检查标记，已运行的新版进程无需重连即可响应开关。升级前的旧版账号进程需要手动停止并重新连接一次；仅重启 dashboard 不会替换独立账号进程。开关不主动发起登录、激活或其他 Apple 请求，也不能补回之前未采集的数据。

文件保留在项目 `.cache/new-account-traces/<账号ID>/`。同一进程在一轮开启期间写入同一份带时间和 PID 的 JSONL；关闭后重新开启会生成新的 `capture_id`，创建新文件并恢复上一轮因文件上限或写盘错误停止的采集，历史文件保留。重复保存已开启设置、清除代理及 dashboard 重启不会重置当前轮次。按 `timestamp` 排序查看，使用 `(capture_id, pid, request_id)` 关联请求、请求正文、响应和响应正文；旧版文件没有 `capture_id` 时同时按文件区分。`component`、`stage`、`process` 标识来源。`target_country` 是开始采集时已有账号目标地区的快照，读不到有效地区时留空，不使用全局新号默认地区代替。`region_observed.response_country` 来自已有 iTunes 响应的正常解析，不额外发送地区探测请求。

HTTP 数据在加密发送前、解密接收后旁路复制；正文先在内存解析、脱敏，再写文件。保留 JSON/plist/表单的已知字段结构和经校验的 US/TR 地区、语言、时区、storefront 与错误码；其余字段值隐藏，未知字段名也不直接保留。认证、账号、硬件、邮箱、地址、Cookie 和 Token 的值不写入。HTML、未知格式、解析失败及不支持的压缩正文只记录省略原因；每份正文最多复制 1 MiB，每轮单进程单文件上限 32 MiB。关闭期间不写入采集数据，重新开启后也不会补写上一轮仍在进行的响应。未读完、达到上限，或进程中断使请求缺少对应响应及正文结束事件时，应按不完整采集解释。写盘失败仅输出不含凭据的固定原因，不中断账号操作。

抓包只说明实际观察到的字段。`locale`、`X-MMe-Country` 和 storefront 需要各自解释，不能直接当作 Apple 账户资料中的国家；没有返回国家时应保留未知结论。这些文件仅用于本机诊断，不提交 Git。

## 构建 Store 登录组件

继续使用 `tools/storeauth/build.ps1`。脚本在 `.cache/storeauth-http-build/` 复制固定版本 ipatool 源码，为实际出站传输增加可选包装回调，并使用临时 modfile 测试、构建；原始 Go 模块缓存保持原样。版本或补丁匹配失败会中止构建。共用采集器通过本地根模块引用，根模块和 Store 模块的 `golang.org/x/net` 因此统一至已有的 v0.59.0。

单独运行 Store 模块测试时，先在该模块目录加载 `http-trace-build.ps1`，调用 `New-StoreHTTPTraceBuildModule -ProjectRoot <项目绝对目录>`，将返回路径传给 `go test -mod=readonly -modfile <返回路径> ./...`。

同一构建补丁也补齐 Store 登录地区：请求使用所选 `country` 的 `cc`、storefront 和框架地区环境；直接读取的配置在校验后进入实际认证框架。构建脚本先运行固定依赖的地区回归测试。若通过现有 `APPLESERVICES_CACHE_DIR` 配置了已准备好的运行时缓存，还会执行不联网的原生框架请求测试，检查美国／土耳其请求头及签名前后正文一致性。该测试不会登录 Apple 账号。
