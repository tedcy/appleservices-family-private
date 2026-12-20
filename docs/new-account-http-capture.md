# 新号 HTTP 脱敏抓包

在「新号自动代理设置」勾选「启用新号脱敏抓包」并保存，再添加账号。开关独立于代理，默认关闭；修改设置只影响以后添加的账号，清除代理不清除此设置。已有账号不会补采。

采集覆盖新号登录、iCloud 激活、邮箱初始化，以及 iTunes 首次登录、检查和开通中的 HTTP 请求与响应，包含独立子进程。账号目录内的 `onboarding-http-trace.json` 标记使失败重试、重连和重启继续采集。首次核验 iTunes 已开通所选地区后移除标记并停止采集，文件保留。临时排查结束若需提前停止某账号，可删除该账号的标记文件。

文件在项目 `.cache/new-account-traces/<账号ID>/`，每个进程一个带时间和 PID 的 JSONL。按 `timestamp` 排序查看，使用 `(pid, request_id)` 关联请求、请求正文、响应和响应正文；`component`、`stage`、`process` 标识来源。`target_country` 是添加账号时的目标快照。`region_observed.response_country` 来自已有 iTunes 响应的正常解析，不额外发送地区探测请求。

HTTP 数据在加密发送前、解密接收后旁路复制；正文先在内存解析、脱敏，再写文件。保留 JSON/plist/表单的已知字段结构和经校验的 US/TR 地区、语言、时区、storefront 与错误码；其余字段值隐藏，未知字段名也不直接保留。认证、账号、硬件、邮箱、地址、Cookie 和 Token 的值不写入。HTML、未知格式、解析失败及不支持的压缩正文只记录省略原因；每份正文最多复制 1 MiB，单进程单文件上限 32 MiB。未读完、达到上限，或进程中断使请求缺少对应响应及正文结束事件时，应按不完整采集解释。写盘失败仅输出不含凭据的固定原因，不中断账号操作。

抓包只说明实际观察到的字段。`locale`、`X-MMe-Country` 和 storefront 需要各自解释，不能直接当作 Apple 账户资料中的国家；没有返回国家时应保留未知结论。这些文件仅用于本机诊断，不提交 Git。

## 构建 Store 登录组件

继续使用 `tools/storeauth/build.ps1`。脚本在 `.cache/storeauth-http-build/` 复制固定版本 ipatool 源码，为实际出站传输增加可选包装回调，并使用临时 modfile 测试、构建；原始 Go 模块缓存保持原样。版本或补丁匹配失败会中止构建。共用采集器通过本地根模块引用，根模块和 Store 模块的 `golang.org/x/net` 因此统一至已有的 v0.59.0。

单独运行 Store 模块测试时，先在该模块目录加载 `http-trace-build.ps1`，调用 `New-StoreHTTPTraceBuildModule -ProjectRoot <项目绝对目录>`，将返回路径传给 `go test -mod=readonly -modfile <返回路径> ./...`。
