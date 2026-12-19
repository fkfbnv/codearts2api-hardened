# Changelog

本文件记录本维护分支相对上游 [HITZY2002/codearts2api](https://github.com/HITZY2002/codearts2api) 的改动。

## v1.0.10 — 2026-12-19

### 安全加固

- 空 API key 时仅允许 loopback 访问并在启动时输出 WARNING，避免无鉴权
  暴露到局域网/公网。
- OAuth 错误页输出转义，防反射型 XSS。
- 面板响应加 CSP、X-Content-Type-Options: nosniff、X-Frame-Options: DENY
  安全头，状态文本写入改转义。
- 新增安全回归测试，存量测试改用 loopback helper；go vet 与全量测试通过。

## v1.0.9 — 2026-12-13

### 下载即用（无代码逻辑变更）

- README 首屏重写：定位句、卖点与三条启动路径（Windows 一键包 / Docker /
  Linux·macOS 二进制）置顶，兼容客户端说明前置，参考项目下移，
  修正「上游无新提交」过期表述（已移植上游 2026-12-08 修复）。
- 新增 GHCR 多架构镜像 CI（`.github/workflows/docker.yml`，tag 触发，
  linux/amd64 + linux/arm64，latest 仅稳定 tag）；镜像随 v1.0.9 tag 发布。
- Release CI 扩多平台：windows/linux/darwin × amd64/arm64 四件套打包，
  附 sha256sums.txt，保留 Windows 一键启动 zip。macOS 二进制未签名，
  Gatekeeper 提示见 README。
- docker-compose 改为优先 pull GHCR 镜像（保留 build 备选并注明遮蔽提醒），
  `CA2A_API_KEY` 改从 `.env` 读取，不再写死在 compose 里。

## v1.0.8 — 2026-12-13

### 面板积分余额（移植上游 credits.go，致谢 HITZY2002/codearts2api）

- 上游 12-02 新增 `snap-manager/v1/statistics/plugin` 积分统计端点
  （AK/SK 签名 + `Agent-Type: PromptCenter`），本分支此前走的 opengw
  福利余额端点已下线，故一直显示「未查询」。实测账号可查真实余额
  （总/已用/剩余、基础/赠送/按需拆分、即将过期、套餐到期日）。
- 面板账号行与运行状态 chip 显示剩余积分；5 分钟缓存快照（过期才打
  上游），「校验账号」强制刷新；查询失败保留上一份成功快照，从未查到
  显示「未查询」，不伪造 0。

## v1.0.7 — 2026-12-13

### 移植上游修复（致谢 HITZY2002/codearts2api #21/#23）

- **CloudWAF/APIG 网关故障不冷却整池**（上游 #21）：新增
  `errKindWAFBlocked`（`inferhub.maas.003002002.502` + CloudWAF/「访问被拦截」
  双条件，终点直接返回不轮转）与 `errKindGatewayTransient`（APIG.0101
  换号轮转、不再标记模型不可用 30 分钟）；typed 401 在分类入口优先守卫，
  正文带 WAF 文案也不误判。流式已开始后同类错误只记日志不罚。
- **参数错误不冷却账号**（上游 #23）：`001001014`（tool type invalid）、
  `001001017`（length over limit）、`001001028`（top_p cannot be zero）
  加入 ParamInvalid。max_tokens 保留全局封顶 65536，不采纳上游回 400；
  top_p=0 不拒，由错误码分类兜底。

## v1.0.6 — 2026-11-30

### 实弹验证（2026-11-30，云端 7866）

- `auto_trim_media` 首次实弹：3 张 1500×1500 随机噪点 PNG，请求体 27,014,963B
  （25.76 MiB，超上游 10MiB），网关重压缩 2 个分片 → 9,913,517B → 上游 200，
  模型正确描述图片内容，8.7s。日志：
  `inline media shrunk: recompressed 2 part(s), body 27014963 -> 9913517 bytes`。

### 面板数据落盘

- 最近请求环形记录（100 条）追加写 `data/recent-requests.jsonl`，重启后恢复最近
  100 条；文件超过 200 行时随下次启动压实。此前重启即清空，排障时看不到重启前
  的请求。
- 模型×账号可用性矩阵随写落盘 `data/availability-cache.json`（原子写），启动时
  恢复；TTL 逻辑不变，过期条目读出来仍是 unknown，只是重启后不用从全 unknown
  重新摸一遍。落盘目录跟随 `state_file`（与 `models-cache.json` 同目录），无新
  配置键。

### 部署文档

- `deploy/Dockerfile.hotfix` 入库（此前只存在于云机）：在现有镜像上直接替换二进
  制的热修流程，含 COPY 丢执行位必须 chmod 755 的坑。
- `deploy/CLOUD-DEPLOY.md`：云端布局、热修四步、验证清单（2026-11-27 实际跑过
  的那套），脱敏存档。

## v1.0.5 — 2026-11-30

### 修复

- 模型名大小写引发的 `TM.000010051`：agent-center 给的是显示名
  （DeepSeek-V4.1-Flash），上游 InferHub 注册 ID 以 builtin 为准。`betterModel`
  去掉大小写择优只比参数完整度；新增 `registerFirst` 让 builtin 条目优先注册；
  `FetchModels` 改为 builtin 在前；agent 模型 id 取 `ModelID`/`Params.ModelID`
  优先。此前大小写串错会导致探活自伤、整池 502（2026-11-24 云端事故，当日热修，
  本次补录）。
- 签到白名单补全：`benignClaimMessage` 把「尚未到达权益刷新时间 / 领取次数已达
  上限 / 不可重复领取 / 已领取」识别为正常业务提示，不再把签到状态整体标红。

## v1.0.4 — 2026-11-20

### 修复

- 会话超过上游 10MiB 请求体上限后整条废掉的问题：新增 `auto_trim_media`
  （默认开）。超限时**先压缩**内联图片（最长边 1280/q75 → 1024/q70 → 768/q60
  逐级降采样，实测降到原体积的 30–40%），仍超限才从最旧的消息开始丢弃并写占位文本；
  最新图片始终保留。丢光媒体仍超限才回 `413 request_too_large`。置 `false` 恢复
  旧的硬拦截行为。

## v1.0.3 — 2026-11-17

### 修复

- Windows 一键启动生成的 `config.json` 在 PowerShell 5.1 下会把 UTF-8 中文注释
  读成乱码，导致 JSON 解析失败（`invalid character '"' after object key:value pair`）。
  `make-config.ps1` 改为显式 UTF-8 读写；已用干净目录解压 v1.0.2 包复现并验证修复。

## v1.0.2 — 2026-11-17

### 上手体验

- Windows 一键启动 `start.cmd`：首次自动生成 `config.json` 与 `api_key.txt`
  （监听 `127.0.0.1:7866`），引导华为云登录，隐藏启动网关并打开面板。
- Release 增加 `codearts2api-windows.zip`：四个 exe + 一键启动脚本 + 示例配置 + 文档。
- README 增加「给 AI agent 的入口」，列出 clone/编译、配置、登录、验证与边界。

### 面板

- 最近请求 / 错误：内存环形记录最近 100 条（时间、模型、账号、来源、状态码、
  错误分类、耗时、请求体大小），新增 `GET /admin/api/recent`；面板每 5 秒刷新。
- 模型 × 账号健康矩阵：展示可用性缓存的 `usable/unusable/unknown` 与原因、时间；
  新增 `POST /admin/api/probe` 手动探活单个格子（会真实调用上游一次；不做批量、
  不新增自动探测）。
- 账号表补 token 剩余、到期时间、并发占用、冷却倒计时与 `cool_kind`。
- 运行状态卡：本地 32MB / 上游 10MiB 两个 413 计数、最大请求体积、CLI 后端
  开关/地址/模型数/多模态模型/健康状态（15 秒缓存）。
- 真实积分余额未实现：实测 `opengw` 余额端点返回 `4000 invalid channel`，
  snap 同名端点 `404 APIG.0101`，面板明确显示「未查询」，不展示假数据。

## v1.0.1 — 2026-11-17

### 直连路径

- 请求体预检：上游 `/api/v2/chat/completions` 的硬上限实测正好是 10MiB
  （10,484,871 字节 200 / 10,485,871 字节 400 `InferHub.001001005`），而该错误
  文案是误导性的「参数非法」。网关现在在 `json.Marshal` 之后、发上游之前按
  `upstream_max_body_mb`（默认 10）量一次实际字节数；超限直接回
  `413 request_too_large` 并写明上游限制与上游错误码，不轮换、不冷却账号。
  长会话 + 内联图片（每张 Read 截图约 150–200KB base64）很容易累积过线。

### CLI 后端

- 图片附件：CLI 通道把图片作为 opencode `file` 分片（`data:` URL）随消息发送，
  模型能真正看图；此前只能发一句「本通道无法传图」的占位文字。
- 图片与文本共用同一条增量边界（按所属消息在 prompt 中的偏移过滤），历史图片
  不再每轮重传；同一请求内重复图片去重。
- 单张 12MB（data URL 长度）/ 单次 8 张 / 合计 24MB 上限；超限、远程 http(s)
  图片、视频都会在 prompt 里明确写出「未发送」，不静默丢附件。
- `cli_backend.multimodal_models`：启动时把这些模型 PATCH 进 serve 的
  `/v1/config`（`multimodalModels`）。CLI 默认把图片换成 ImageId 交给
  `analyzeImage` 工具，该工具靠这个列表挑视觉模型；列表为空时实测报
  「未获取到可用的多模态模型」，图片等于白传。

## v1.0.0 — 2026-11-17

首个整理发布版。相对上游 `ee754d8`（2026-11-11）：

### 上游同步

- 合并上游 PR #11：模型 ID 大小写自愈，模型级无权错误先换账号再 404。

### 官方 CLI 后端

- 新增 `internal/cli`：把命中模型的请求转给本地 `codearts serve`（opencode API），
  覆盖直连因传输层加密返回 `TM.000010051` 的模型。
- CLI 模型支持文本协议 `tool_calls`；会话复用时按增量历史发送，避免工具提示词回显。
- 默认关闭；`cli_backend.codearts_exe` 或 `CA2A_CLI_EXE` 未配置时给出明确错误。

### 直连路径

- 会话心跳：按账号发送 busy/idle，使用稳定 `User-Session-Id`，上游不存在心跳端点时静默降级。
- 便宜模型（DeepSeek / GLM-5.3 / Kimi）走直连，不再默认套 CLI 的 agent prompt。

### 错误分类与账号池保护

- 九类错误分类（模型不可用 / 鉴权 / 参数非法 / 内容审查 / 并发 / 限流 / 服务端 / 网关超时 / 未知）。
- `504 APIG.0203 Backend timeout` 视为瞬时错误：不冷却账号、不下架模型，回 `504 upstream_timeout`。
- `ModelArts.81001`（始终思考的模型拒绝关闭思考）归为参数非法，不冷却账号。
- 401 改为软冷却，只有 refresh token 终态才禁用账号。
- 成功请求 `NoteSuccess` 清空 `errCount` / `lastErr` / `coolUntil` 并落盘。
- 非流式聚合路径的内容审查错误映射为 `400 content_filter`。

### 流式

- 预流业务错误返回真实 HTTP 状态码：缓存只带 `role` 的首帧，首段正文前出现错误时
  由 `PreStreamError` 交给 handler，不再退化成 `200 + SSE error`。
- SSE 首帧错误归一化；`[DONE]` 前补发被缓存的 role 帧。

### 请求与模型目录

- 请求体上限 8MB → 32MB（可配 `max_body_mb` / `CA2A_MAX_BODY_MB`）。
- 图片、视频分片原样透传给上游，不再拍平成纯文本。
- `max_tokens` / `max_completion_tokens` 归一，封顶 65536。
- `reasoning_effort` 归一：`none`/`off`/`disabled`/未知 → `low`，`medium` → `high`。
- `/v1/models` 过滤上游脏条目（`speed`、非 ASCII 乱码）。
- 模型目录缓存落盘（`models-cache.json`），启动即读，过期后台刷新。

### 签到与积分

- 签到覆盖 `PORTAL` 通道（此前写死 `IDE`，每日签到领不到）。
- 按活动 `type` 领取（`USER_LOGIN` / `NEW_USER_REGISTER`），不再依赖会轮换的 campaignId。
- 福利（opengw benefit）通道上游下线后退役自动领取，配置键保留兼容。

### 运维

- 未设置 `api_key` 时拒绝启动，不再回退到公开的 dummy key。
- CI：`go test` / `-race` / `vet` / `build`，覆盖 `fix/2026-11-hardening` 分支；
  tag 触发 Windows 四件套构建并附到 Release。