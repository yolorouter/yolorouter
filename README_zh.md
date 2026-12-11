<div align="center">

# Yolorouter

**让 Claude Code（或任何 AI CLI）跑在任意供应商上——免费、自托管的单二进制 LLM 网关：四种对话协议任意进出，外加 OpenAI 图片、视频与语音 API、多供应商自动 failover、上游 Key 容量池、多用户管理后台内嵌。**

[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)
[![CI](https://github.com/yolorouter/yolorouter/actions/workflows/ci.yml/badge.svg)](https://github.com/yolorouter/yolorouter/actions/workflows/ci.yml)
[![Go Report Card](https://goreportcard.com/badge/github.com/yolorouter/yolorouter)](https://goreportcard.com/report/github.com/yolorouter/yolorouter)
[![Release](https://img.shields.io/github/v/release/yolorouter/yolorouter?sort=semver)](https://github.com/yolorouter/yolorouter/releases)
[![Go](https://img.shields.io/badge/go-1.25.7+-00ADD8.svg)](go.mod)

[English](README.md) · 简体中文 · [日本語](README_ja.md)

[快速开始](#快速开始) · [协议](#协议) · [成本优化](#成本优化) · [文档](#文档) · [贡献](#贡献)

⚡ **低开销流式代理** · 🔀 **任意协议进、任意协议出** · 🆓 **免费开源** · 📦 **单二进制 · 零外部依赖** · 🔁 **自动 failover + Key 容量池** · 👥 **多用户与 SSO** · 💰 **成本分析与优化**

</div>

---

把你的应用指向**一个**端点、**一个** API Key。Yolorouter 站在你的应用和上游供应商之间，
把那些麻烦事——管理多个供应商账号、轮换被限流的 Key、账号出问题时自动切换、按 Key
控制预算、搞清楚每一笔花了多少钱——都收在一个地方，而不是散落在每个代码库里。

它接受**四种协议**入口：OpenAI Chat Completions、OpenAI Responses、Anthropic Messages
和 Gemini `generateContent`，转发时可以把其中任意一种翻译成另一种。只会 OpenAI
的供应商也能跑 Claude Code；只会 Anthropic 的供应商也能服务 OpenAI SDK。流式、
工具调用、推理/思考块都能完整穿过这层翻译；图片内容除 Responses 入口外也都支持
（见[协议](#协议)）。

所有东西都在**一个二进制**里，管理后台已内嵌。不需要 Node 运行时，不需要单独部署前端，
不依赖任何外部服务——SQLite 开箱即用，需要时可换 PostgreSQL。

## 为什么用 Yolorouter

**路由**

- **多供应商 failover** —— 把一个对外模型名（如 `smart`）映射到有序的供应商候选列表。某个不可用时自动切到下一个，调用方全程只看到同一个对外模型名。
- **每模型调度模式：故障转移 / 均衡调度** —— 默认故障转移（主备优先，排最前者承接全部流量）；也可把模型切到均衡调度：不同调用方 API Key 均匀分摊到各供应商，同一 Key 粘住同一家，保住上游 prompt 缓存。详见[调度模式](#调度模式)。
- **上游 Key 容量池** —— 每个供应商配一个 Key 池，负载按轮询分摊到全部 Key。被限流的 Key 会按其 `Retry-After` 窗口自动冷却避让（后续请求优先走健康 Key）；认证失败、额度不可用的 Key 直接摘除，待重测通过后回池。
- **一键批量导入模型** —— 添加供应商后，网关自动拉取其真实上游模型目录，勾选想要的模型即可一次导入。每个导入的映射会在后台对真实上游探测验证，通过的自动启用（未定价、或模型产出图片 / 视频的映射，需先有价格再手动启用）；失败的保留诊断信息，可一键重测。建议价来自社区维护、每日刷新的价格目录，多数模型导入即带价。
- **模型价格一目了然** —— 模型管理页承载全部定价能力：价格列给出同一模型在各供应商映射中的最低已定价输入价，映射还没定价时旁附未定价计数，「仅看未定价」开关把列表收窄到存在未定价候选的模型；展开行即比价面，候选按价格排序、最便宜一行带标签。单行改价与映射表同一编辑器；批量调价支持勾选模型后按倍数缩放或整体重置为建议价，先预览每一行前后变化，确认后由服务端一个带审计的事务统一落库。
- **模型别名** —— 调用方用稳定的对外名；每个供应商候选把它映射到该供应商实际接受的模型 id。保存候选映射时会真实探测一次上游，配错的模型名在配置阶段就暴露，而不是等到半夜出故障。探测单是一次真实出片、真实计费的渲染——网关把它压到该型号允许的最便宜合法规格，费用像视频任务一样照实入账，且不占用任何 Key 的预算。
- **图片与视频生成** —— 对话之外同时服务 OpenAI Images 与 Videos API。图片按实际交付张数走质量×尺寸价格表计费（或按 token）；视频是任务方言——`POST /v1/videos` 返回可轮询的任务，完成首次被观测到时按秒或按每百万 token、以分辨率档价表一次性结算，Key 预算把每个在途任务的定价上界计入预留。原生 API 非 OpenAI 形状的供应商按其方言直连：DashScope（wan 视频、qwen-image）、火山方舟（Seedance 视频）、可灵（`kling-3.0` 系与 `kling-4.0` 系视频、`kling-v3` 图片、多参考图的 Omni 家族——调用方的 `image_list` 等可灵原生字段原样透传）、MiniMax（`MiniMax-H3`、`MiniMax-H3-Max`、`MiniMax-H3-Highspeed`、`MiniMax-H3-Lite` 视频经 V2 任务 API——文生视频与首帧图生视频；注意 H3-Max 生成 5~15 秒短片，4 秒请求对该模型被拒；该域名同域服务 chat 方言，chat 探测无法服务该模型时 key 验证自动回退视频探测）。媒体单模型账号的 Key，在 chat 探测无法服务该模型时改经真实媒体探测验证。
- **视觉回退** —— 让纯文本模型也能"看图"。在后台把模型标记为不支持图片并指定一个视觉模型后，请求里的图片会先由视觉模型转成文字描述再转发，调用方无感知，四种接入协议都支持；没配视觉模型时，图片会被替换成明确的占位说明，而不是让上游直接报错。
- **流式做对了** —— Key 切换与 failover 都发生在首字节抵达客户端**之前**；一旦开始流式，供应商即被锁定，绝不把两个供应商的内容拼进同一个响应。
- **为推理模型调过的超时** —— 七个互相独立、可配置的阶段，而不是一刀切的总超时，所以"想了八分钟才吐第一个 token"的模型不会被中途掐断。

**管控与成本**

- **按 Key 访问控制** —— 模型白名单、速率与并发限制、累计预算上限、可选过期时间，支持即时吊销。
- **多用户与 SSO** —— 团队成员通过任意 OAuth2/OIDC 身份源（Zitadel、GitHub、Keycloak、钉钉、飞书等，钉钉/飞书接入见[接入指南](docs/dingtalk-feishu-login_zh.md)）登录、首次登录自动建号，也可以由管理员在后台直接创建本地用户名密码账号——两种方式都无需邀请。成员自助管理自己的 API Key，只能看到自己的用量与费用；管理员拥有全局视图，可按账号筛选所有统计，并可对账号做创建、升降角色与禁用。禁用即刻生效：会话立即登出、名下所有 Key 立即失效。
- **成本优化** —— 可全局或按 Key 注入自定义系统提示词；把体积大的工具输出在发往上游前压缩。后台会显示压缩的实测节省，以及系统提示词按公开基准估算的所选时段「预计节省费用 / Token」。
- **内置可观测性** —— token / 成本 KPI 仪表盘，按模型 / 供应商 / 时间 / 账号 / 令牌的用量与成本分析，以及含完整逐次尝试路由链的请求日志。任意视图可导出 CSV。
- **双语后台** —— 简体中文与 English，登录前后随处可切；时区跟随浏览器。
- **自更新** —— 二进制可检查并应用新版本。

## 截图

<div align="center">
  <img src="docs/screenshots/dashboard.png" alt="仪表盘" width="49%" />
  <img src="docs/screenshots/analytics.png" alt="分析" width="49%" />
</div>

## 快速开始

### Docker

```bash
docker run -d --name yolorouter --restart unless-stopped \
  -p 8080:8080 -v "$PWD/yolorouter:/yolorouter" \
  ghcr.io/yolorouter/yolorouter:latest
```

或者下载 [docker-compose.yml](docker-compose.yml) 后执行 `docker compose up -d`。
每次发版都会发布 amd64 和 arm64 双架构镜像。

容器写的所有东西都在挂载的这一个目录里：自动生成的 `configs/config.yaml`
（含加密上游 Key 的主密钥）和 SQLite 数据库。备份这个目录就是备份整个部署。

**docker compose 方式升级：**

```bash
docker compose pull   # 下载最新镜像；正在运行的容器不受影响
docker compose up -d  # 用新镜像重建容器（已是最新则什么也不做）
```

**直接 `docker run` 方式升级**分三步。这样做是安全的，因为容器的文件系统本来
就是一次性的：你的状态都不在容器里——配置和数据库存在宿主机的挂载目录中，
删掉容器它们原地不动。

```bash
# 1. 下载最新镜像。正在运行的容器照常服务——这一步只是把新镜像下载到本机。
docker pull ghcr.io/yolorouter/yolorouter:latest

# 2. 停止并删除旧容器。你的数据不在容器里：全部在宿主机挂载目录中，不会丢。
docker rm -f yolorouter

# 3. 启动新容器——和第一次部署时完全相同的命令、挂载同一个目录，
#    它会自动使用第 1 步拉下来的新镜像。
docker run -d --name yolorouter --restart unless-stopped \
  -p 8080:8080 -v "$PWD/yolorouter:/yolorouter" \
  ghcr.io/yolorouter/yolorouter:latest
```

两个值得知道的细节：

- 第 3 步要**在当初启动容器的同一个目录下执行**——`-v "$PWD/yolorouter:/yolorouter"`
  这个挂载是相对当前目录解析的，换个目录跑就等于挂了一个空数据目录，会看到
  全新的初始化界面。`-v` 里直接写绝对路径可以彻底避开这个坑。
- 新版本第一次启动时会自动执行待应用的数据库迁移，然后照常服务。如果在迁移
  已经执行之后想退回旧版本，请用升级前的备份恢复数据目录，而不是直接换回旧
  镜像启动——旧二进制可能不认识新 schema。想固定在某个版本不自动跟进，用带
  版本号的 tag（如 `...:v0.1.6`）代替 `:latest` 即可。

> **🇨🇳 国内拉取镜像**：`ghcr.io` 在大陆直连不畅时，可用 GHCR 镜像加速站拉取后改名，
> 例如南京大学镜像站：
>
> ```bash
> docker pull ghcr.nju.edu.cn/yolorouter/yolorouter:latest
> docker tag ghcr.nju.edu.cn/yolorouter/yolorouter:latest ghcr.io/yolorouter/yolorouter:latest
> ```
>
> 也可以直接把 compose 里的 `image` 换成加速站地址。第三方镜像站的可用性以其自身公告为准。

### 安装成系统服务

不用 Docker、或想要内置的在线自更新能力，就装成开机自启的后台服务——Linux 用
systemd，macOS 用 launchd，Windows 用计划任务：

```bash
# Linux / macOS
curl -fsSL https://get.yolorouter.com/install.sh | bash
```

```powershell
# Windows，PowerShell 5.1+
irm https://get.yolorouter.com/install.ps1 | iex
```

Windows 上，用管理员身份运行 PowerShell 会装成开机自启的系统级服务；用普通权限运行则装
在当前用户下，登录时自启。

> **🇨🇳 国内加速安装**：如果你在国内、直连 GitHub 慢或不通，把 `get.yolorouter.com`
> 换成 `gh.yolorouter.com` —— 同一个安装器，经 Cloudflare 代理下载，装完后的自动升级
> 也会一直走加速通道，无需额外配置。

重跑同一条命令即可升级，配置和数据库原样保留，升级前会先自动备份数据库。想直接跑二进制？
从[发布页](https://github.com/yolorouter/yolorouter/releases)下载后执行 `./yolorouter serve`
（Windows 上是 `.\yolorouter.exe serve`）。

#### 给存量安装补上重启限流

新装的系统服务自带一道刹车：如果二进制在启动阶段反复退出——比如磁盘空间不够写
升级前备份——systemd 会在 5 分钟内最多重启 5 次后停止自动重启，而不是无限循环下去。
安装器加上这两行之前装好的机器，可以手动补一份同样的保护。先检查有没有：

```bash
grep StartLimit /etc/systemd/system/yolorouter.service
```

若没有任何输出，打开 unit 文件——系统级装在
`/etc/systemd/system/yolorouter.service`，用户级装在
`~/.config/systemd/user/yolorouter.service`——在 `[Unit]` 段里加两行：

```ini
StartLimitIntervalSec=300
StartLimitBurst=5
```

然后重载配置（`sudo systemctl daemon-reload`；用户级是
`systemctl --user daemon-reload`）。限流触发后，服务会停在 failed 状态等你处理：
先解决根因——`journalctl -u yolorouter -e` 能看到它为什么反复退出——再用
`sudo systemctl reset-failed yolorouter && sudo systemctl restart yolorouter`
恢复服务（用户级是 `systemctl --user reset-failed yolorouter && systemctl --user restart yolorouter`）。

### 首次运行

无论用哪种方式启动，首次运行都会生成 `configs/config.yaml`、执行数据库迁移，并在 8080
端口启动后台。创建首个管理员账号后按引导操作：添加供应商并填入上游 Key——保存后后台会
自动拉取该供应商的上游模型目录，勾选需要的模型即可一键导入；每个导入的模型会在后台对
真实上游探测验证，通过的自动启用（未定价、或模型产出图片 / 视频的除外）。最后签发 API Key 即可开始调用。

→ **完整安装说明（全平台，含从源码构建）：**
[yolorouter.com/docs/self-hosted/installation](https://yolorouter.com/docs/self-hosted/installation?utm_source=oss-readme&utm_medium=repo)

### 上游代理

在国内等供应商只有经代理才能访问的网络里自托管，不需要 sidecar 或包装进程：Yolorouter
可以把上游流量走你自己的代理，支持全局配置与按供应商覆盖两级，均在管理后台设置，约
30 秒内对新请求生效，无需重启。

- **全局默认**（设置 → 通用 → 出站代理）三种模式：`off`（默认，全部直连）；`system`
  （读取进程的 `HTTP_PROXY` / `HTTPS_PROXY` / `NO_PROXY` 环境变量）；`custom`（显式
  的 `http://`、`https://`、`socks5://` 或 `socks5h://` 地址）。`system` 模式读的是进程
  环境变量，Docker 部署下改动环境变量后需要重启容器。
- **按供应商覆盖**（供应商编辑弹窗）：可以单独为该供应商强制 `off` 或 `custom`，也可以
  留空继承全局——常见形态是只有一两个供应商需要代理，其余保持直连。

连接测试与真实流量走同一个代理，测试绿了即链路可用。覆盖范围：转发请求、供应商连接
测试、对上游回答中所引 URL 的二次抓取；更新检查与 OAuth 身份源不在此列（各有自己的
配置）。

需要知晓的安全取舍：代理生效时，平时用于防 SSRF 的目标逐 IP 校验对该部分流量跳过——
在代理通道内，DNS 与连接都发生在代理侧，本地校验既不可能也无意义。代理地址本身仍会
校验（保留段拒绝；私网与回环地址放行，LAN 代理是合法拓扑），走代理的供应商在后台
列表中带警示图标。

## 协议

下面每个入口都用**同一个** Yolorouter API Key 认证、都支持流式，并且都可以由**任意**
已配置的供应商来承接——不管那个供应商原生说哪种协议。

| 入口路由 | 协议 | 可用的认证头 |
| --- | --- | --- |
| `POST /v1/chat/completions` | OpenAI Chat Completions | `Authorization: Bearer`、`X-Api-Key` |
| `POST /v1/responses` | OpenAI Responses | `Authorization: Bearer`、`X-Api-Key` |
| `POST /v1/messages` | Anthropic Messages | `Authorization: Bearer`、`X-Api-Key` |
| `POST /v1/images/generations` | OpenAI Images（图片生成） | `Authorization: Bearer`、`X-Api-Key` |
| `POST /v1/images/edits` | OpenAI Images（图片编辑） | `Authorization: Bearer`、`X-Api-Key` |
| `POST /v1/videos`、`GET /v1/videos/{id}`、`GET /v1/videos/{id}/content`、`POST /v1/videos/{id}/cancel`、`POST /v1/videos/{id}/extensions` | OpenAI Videos（任务方言） | `Authorization: Bearer`、`X-Api-Key` |
| `POST /v1/audio/speech` | OpenAI Speech | `Authorization: Bearer`、`X-Api-Key` |
| `POST /v1beta/models/{model}:generateContent`<br>`POST /v1beta/models/{model}:streamGenerateContent` | Gemini | `x-goog-api-key`、`?key=`、`Authorization: Bearer`、`X-Api-Key` |
| `GET /v1/models`、`GET /v1/models/{model}` | 模型发现 | `Authorization: Bearer`、`X-Api-Key` |

图片入口只服务于在后台声明了**图片**输出模态的模型。OpenAI 兼容供应商原样透传；
DashScope 与可灵域名的供应商经由其原生任务方言服务，同步应答为 OpenAI 形状（只返回
图片 URL——请求 `b64_json` 的候选会被逐一拒绝）。图片模型按候选声明的口径计费：按
实际交付张数走质量×尺寸价格表，或按 token 用量；请求没有交付图片则不计费。图片编辑
接收 OpenAI multipart 上传；DashScope 上参考图重编码进原生方言（该方言无 mask 字段，
携带 mask 的请求对其候选拒绝），`gpt-image-*` 系模型以命名 SSE 事件流式吐出渐进分图。

视频入口是任务方言：`POST /v1/videos` 提交生成并返回任务资源，调用方经
`GET /v1/videos/{id}` 轮询、从 `GET /v1/videos/{id}/content` 下载成片；OpenAI 官方 SDK
无改动可用（`create_and_poll` 自带轮询）。请求词表很宽：`seconds` 收 1–30 的任意整数
或其十进制字符串——应答侧的 seconds 本就拼成字符串，照 OpenAI 示例抄请求的调用方
也能落进词表（省略或 0 表示默认 4 秒）——`-1` 则是智能时长，片长交给模型决定，仅在文档写明
支持的型号行（wan 3.0 视频与 Seedance 全系）受理；`size` 收任意 `宽x高`——小写
字母 `x` 两边各是从 1 到 99999 的整数、不带前导零（省略或空表示默认
`720x1280`）。尺寸按总像素面积归到最近的分辨率档（两端封顶）：低于 665,760
像素归 480P，低于 1,497,600 归 720P，低于 5,184,000 归 1080P，5,184,000 及以上
归 4K。`seconds` 填了非 0 值且越出 1–30、或 `size` 不符合上面写法的请求，在本地
即被 400（`invalid_request_error`）拒绝；不带智能时长的型号收到 `-1`，与其他
逐型号边界一样按候选拒绝。

媒体走命名槽位，JSON 里给 URL、multipart 里给同名文件部均可：`first_frame` 与
`last_frame` 各收一张图，`middle_frames` 收有序图片列表（按调用方列出的顺序播放），
`reference_images`、`reference_videos`、`reference_audios` 各收自己类型的列表；沿用已久
的 `input_reference` 是 `first_frame` 的兼容别名，两者同时出现会被拒绝。生成参数都
是显式的：`watermark` 打开厂商水印，`generate_audio` 关闭生成音频，`seed` 收
0–2147483647 的整数或其十进制字符串——wan 3.0 另收 -1（由上游挑），`negative_prompt` 收负向
提示词，`hdr` 请求 HDR 输出。参数不传——或传的值等于默认值——报文与省略
字段时完全一致；只有非默认值才算提出了要求。`callback_url`（http/https、
至多 2048 字符）请求任务落到终态时发一条签名通知（见下文）。每个型号收什么
由它自己的文档说了算，下表逐行列出。

计费按路由到的映射声明的方式走，是两种方式之一。两种方式都按分辨率档、从一张
以四个档名为键的价格表里取价（另有兜底的通配档），但表的单位随方式而定——一种
按秒，一种按每百万 token（后者在控制台里叫「按 token（视频）」）。按秒方式
在完成首次被观测到时、或无人轮询的任务由后台收尾在完成后的几分钟内接手时，
一次性结算：按观测到的时长精确到毫秒、以所在档的每秒价计价，单价读任务提交
时记录的价格快照，上游明示实际出片的是别的模型时改读那个模型的价格——交付
5.5 秒就按 5.5 秒计；失败、取消、过期任务零计费。按每百万 token 方式服务
会在完成时报 token 用量的上游
（方舟 Seedance 家族）：价格表按档给每百万 token 单价，扣费 = token 数 ×
所在档的单价，同样只落在成功生成的视频上。每个档位还可以选填「输入含视频」
价——带参考视频、或延长此前成片的请求按它计价（厂商自己的价目表对这类请求
单列一栏）；未填的档位照旧按基础价计。Key 的预算把每个在途任务的定价上界
计入预留——按秒是秒数 × 每秒价；按 token 是一个上界：取该档像素最多的
一种画幅，用它的像素数 × 请求秒数 × 每秒 24 帧，按火山引擎官方的估算式除以
1024 得到 token 数，再乘该档单价、上浮一成——会把 Key 推过
上限的任务会被 429 拒掉。智能时长任务（`seconds` 为 `-1`）按其型号行写明的最大
秒数预留；延长任务按源的观测时长旁加其渲染的成片上界（源+新段、封顶该型号
行写明的最长片长——延长页面对输入片与输出片合并计费）预留——两者的结算都
落在实际观测到的时长上。预留是上界而不是账单：实际扣费通常更低，实际超出
预留的部分照实扣、不截断，所以一个 Key 可能在单个任务上略微超出预算。

每个候选在提交之前逐门判断——上游说的是不是网关认识的视频任务方言、模型是不是
网关支持的那几个；计费方式能否结视频的账；请求携带的参考图与模型的生成方式是否
匹配；请求携带的命名槽位与显式参数是否都在该型号的文档清单里；请求的档与时长
是否落在模型的官方区间内——没过门的候选跳过换下一个。除了方言与模型这一关，
网关没有官方区间可查的模型在参考图、档、时长上不做判断，原样发往上游、由上游
裁决——新槽位与新参数除外：没有登记能力范围的型号对它们直接拒绝、绝不盲转，
而不带任何新词表的请求行为与从前完全一致。路由走到的每个候选都被这几道门拒、
且没有任何一次提交发往
上游时，应答 400，错误码为 `no_route_supports_request`、原因取最后一个拒因——
而不是提交过、随后失败的候选链答的那种 502。视频上游均为任务制方言（DashScope
wan、方舟 Seedance、可灵新版端点、MiniMax V2）；已受理的任务绝不重投其他候选——
上游受理即渲染、即产生成本，无论调用方最终是否被计费。可灵几点说明：
`kling-4.0` 收 3~30 秒、覆盖 720P / 1080P / 4K 三档，`kling-4.0-flash` 收
3~20 秒、只有 720P 档；两者文生视频都可选六种画幅（21:9、16:9、9:16、4:3、
3:4、1:1），首帧图可带可不带——图生视频请求不带画幅参数；`kling-3.0` 与
`kling-3.0-turbo` 两个型号收 3~15 秒、只有 16:9、9:16、1:1 三种画幅。4.0 系
任务完成时，结算按应答里官方写明的计费时长（`usage.output_duration`）走，
读不出时按成片实际时长，再不行按请求秒数；3.0 系应答没有这个字段，计费不变。
MiniMax 几点说明：`MiniMax-H3` 覆盖
720P 与 1080P 两档（分别按 768P、2K 出片）、收 4~15 秒；本地拒绝的是 480P 档
（官方型号表里 H3 没有 480P 这一档）与 4K 档，没有别的路由能服务时原因写在
应答里。`MiniMax-H3-Max`、`MiniMax-H3-Highspeed`、`MiniMax-H3-Lite` 覆盖
480P 与 720P 两档（720P 档按 768P 出片）——H3-Max 收 5~15 秒，
Highspeed 与 Lite 收 4~15 秒——这三者的 1080P 与 4K 档在本地被拒。携带参考视频的
任务按 MiniMax 自己上报的总量结算——输入加输出的秒数（`usage.total_seconds`）；
输入图超过免费额度（`MiniMax-H3`、`MiniMax-H3-Highspeed`、`MiniMax-H3-Lite` 每单免费
5 张，`MiniMax-H3-Max` 2 张）的部分按官方价目页的单价逐张加收（分别为 ¥0.20、
¥0.20、¥0.13、¥0.50）；不带参考媒体的任务只按输出秒数结算，与从前完全一致。
任务上游仅可查 7 天——过了窗口的任务仍会再查一次：查到完成照常入账，
查证仍未完成才过期零计费；成片链接限时（官方未载明时长），请及时下载
或转存。MiniMax 的视频生成走**按量余额**计费
（Token Plan 订阅、积分包与海螺视频资源包均不覆盖 H3 系模型）。

上面两轴之外，每个型号还收什么由它自己的文档说了算。表内每个型号都收首帧
（含 `input_reference` 别名），只有 `wan2.7-t2v` 例外——它只从文本生成；水印开关
则是每个型号行都写明的。其余逐型号如下（数字为该型号文档写明的单次上限；
延长列括号里的「源」指该行可延长的成片时长）：

| 型号 | 尾帧 | 中间帧 | 参考图 | 参考视频 | 参考音频 | 延长 | 智能时长 | 种子 | 负向提示词 | HDR | 关闭音频 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `wan3.0-video`（含 `-prime`） | ✓ | — | 10 | 5 | 5 | ✓（源 ≤ 15 秒） | ✓ | ✓ | — | — | ✓ |
| `wan2.7-t2v` | — | — | — | — | 1 | — | — | ✓ | ✓ | — | — |
| `wan2.7-i2v` | ✓ | — | — | — | 1（驱动音频） | ✓（源 2–10 秒） | — | ✓ | ✓ | — | — |
| `doubao-seedance-2-5` | ✓ | — | 30 | 10 | 10 | ✓ | ✓ | — | — | — | ✓ |
| `doubao-seedance-2-5-flash` | ✓ | — | 10 | 5 | 5 | ✓ | ✓ | — | — | — | ✓ |
| `doubao-seedance-2-0` 系（含 `-fast`、`-mini`） | ✓ | — | 9 | 3 | 3 | ✓ | ✓ | — | — | — | ✓ |
| `kling-4.0` | ✓ | ✓ | — | — | — | — | — | — | — | ✓（1080P / 4K） | — |
| `kling-4.0-flash` | — | — | — | — | — | — | — | — | — | — | — |
| `kling-3.0` | ✓ | — | — | — | — | — | — | — | — | — | — |
| `kling-3.0-turbo` | — | — | — | — | — | — | — | — | — | — | — |
| `MiniMax-H3`（全部四个兄弟型号） | ✓ | — | 9 | 3 | 3 | — | — | — | — | — | ✓ |

三条家族规则压在表上。wan 3.0、Seedance 各行与 MiniMax 各行：帧与参考媒体拒绝
同单——一边是首帧或尾帧、另一边是参考媒体，不能同时带。`kling-4.0` 把关键帧
当一个总额度数：首、中、尾帧合计至多 10 张。Seedance 2.0 系的参考音频必须与
参考图或参考视频同带。还有：携带任何视觉媒体槽位（首帧也算）的请求不下发画幅
——画幅由媒体决定，与首帧请求的一贯行为一致。

**取消任务。** `POST /v1/videos/{id}/cancel` 请求上游停下排队中的任务——百炼取消
PENDING 任务、方舟与 MiniMax 取消 queued 任务，可灵没有公开取消接口，可灵任务
直接应答 400 说明这一点。任何取消动词发出之前，网关先查一次上游的新鲜状态：
方舟与 MiniMax 家自己的动词对已完成任务是「删记录」而不是「取消」，所以上游
已完成的任务绝不会被删——新鲜应答照常落行、完成照常结算，调用方收到 409、
原因写明是哪个状态抢先落定。已在渲染中的任务同样应答 409，任务照常跑完、照常
结算；上游问不到、或接了动词却不肯确认取消时，应答同样是 409——什么都没取消、
什么都没加速，任务照常走到它寻常的结算。排队中的任务在上游被取消，应答 200
与取消后的任务资源——不计费。本网关已终态的任务应答 400；别人的或不存在的
id 应答 404，与所有任务路由的空答一致——落空没有动到任何东西，存储故障同样
什么都没裁定，两者都不写审计行；每笔有裁定的取消留一行。这个端点不是控制台
Playground 的「停止等待」：
那一个只停页面自己的轮询桥，任务照跑、全额计费；取消端点是真去上游。

**延长成片。** `POST /v1/videos/{id}/extensions` 以一个已完成的任务为源提交新任务，
请求体 `{prompt, seconds}`——prompt 必填，段长为 1–30 的整数；这里没有 `size`，
延长任务沿用源的画幅。提交之前源要过五道检查：是你自己的、状态是 completed、
成片链接还在 `expires_at` 报告的 24 小时窗内、所在型号行写明了延长通道、观测
时长落在该通道的源上限内（wan 3.0 延长至多 15 秒的源，wan 2.7 i2v 延长 2–10 秒
的源；Seedance 各行未写明源上限）——且源任务的映射还在，因为延长提交走源的
那个候选。新任务的时长是源观测时长加段长、封顶该型号行写明的最长片长；
`remixed_from_video_id` 填源任务 id，按独立任务计费。没有写明延长通道的行——
可灵、MiniMax、wan 2.7 t2v——应答 400。

**回调通知。** 提交时带 `callback_url` 的任务会收到一次通知，时机是任务首次落到
终态——completed、failed、cancelled、expired 四种都通知。载荷与
`GET /v1/videos/{id}` 的应答同一形状。通知 POST 带三个头：`webhook-id`、
`webhook-timestamp` 与 `webhook-signature: v1,<HMAC-SHA256 的 base64>`，签名串为
`{id}.{timestamp}.{raw body}`——签名密钥就是提交时那把 API key 本身：不存在
另行签发的 webhook 密钥，你调用用的 key 就是验签的 key。投递是一次尽力而为
（10 秒超时、不跟随重定向），失败不重试；无论 POST 命运如何，GET 端点始终是
读取任务的兜底。网关不拦私网/回环目标——回调 URL 能指向哪里，是部署者自己
要守的边界。投递走进程的标准 HTTP 传输，继承 `HTTP_PROXY` / `HTTPS_PROXY` /
`NO_PROXY` 环境变量语义；控制台里给供应商流量配的出站代理对它不生效。

语音入口服务声明了 **audio** 输出模态的模型：一个 OpenAI 形状的 JSON 请求——
`model`、`input`、`voice` 必填，`response_format`（`mp3`、`opus`、`aac`、`flac`、
`wav`、`pcm`）与 `speed` 可选——返回二进制音频，边到达边转发。多数基座按 OpenAI
Speech 原形对话；三个域名有自己的方言——SiliconFlow（`mp3/opus/wav/pcm`，默认
`mp3`，按输入的 UTF-8 字节计费）、智谱（仅 `wav/pcm`，未指定格式的调用方默认
`wav`）、MiniMax（`t2a_v2` 端点：`mp3/pcm/wav/flac/opus` 默认 `mp3`，voice 与
speed 落在 `voice_setting`，音频以 hex 编码藏在 JSON 信封里、网关解码后转发）。
候选按每百万计费字符计价，计费量按中标供应商自身的计数口径计量——MiniMax 在
信封携带 `usage_characters` 时以它为准——因此同一模型挂不同厂商候选时，同一段
文本可能计出不同的量；请求日志的用量明细会标明每笔账用的口径。语音请求绝不
跨供应商降级：音色是调用方点名的，而音色不跨厂商通用——失败就是调用方可以
据以行动的错误，而不是换了一个声音。输入长度上限归上游（MiniMax 同步 1 万
字符、智谱 1024），超限收到上游自己的报错；`instructions` 与 `stream_format`
在门口即被拒绝——已接方言均不支持，而静默丢弃调用方设置的字段会让他们误以为
它生效了。

请求里的 `model` 是你在后台配置的**对外名**。Yolorouter 会挑选供应商候选、替换成真实的
上游模型 id，并在返回时保持你的对外名不变。

> **已知限制**：Responses 入口的 `input_image` 条目，在请求需要翻译成另一种出口协议时
> 会被丢弃，只有文本被传递。同协议透传不受影响，另外三个入口的图片内容翻译正常。
>
> **媒体说明**：图片 `stream` 是 `gpt-image-*` 家族的能力——其他家族的流式请求收到
> 400。返回的图片与视频 URL 均来自上游、时效由上游决定（Yolorouter 只代理、不转存）。

### 让现有 SDK 和工具直接指过来

因为入口就是真正的原生协议，官方 SDK 和 agent 工具只要改两个设置就能接进来，不需要
适配层。

```python
# OpenAI Python SDK
from openai import OpenAI

client = OpenAI(base_url="http://localhost:8080/v1", api_key="sk-yr-your-key")
print(client.chat.completions.create(
    model="smart",
    messages=[{"role": "user", "content": "你好！"}],
).choices[0].message.content)
```

```bash
# Claude Code——经 Yolorouter 转发到你配置的任意供应商
export ANTHROPIC_BASE_URL=http://localhost:8080
export ANTHROPIC_AUTH_TOKEN=sk-yr-your-key
claude
```

→ **各协议的完整请求示例，以及 19 个 agent 工具的接入指南**
（Claude Code、Cursor、Codex CLI、Cherry Studio、Gemini CLI、opencode……）：
[yolorouter.com/docs](https://yolorouter.com/docs?utm_source=oss-readme&utm_medium=repo)

## 调度模式

每个模型都路由到一条按序排列的供应商候选链，调度模式决定一次请求从哪家候选进入：

- **故障转移**（默认）：主备优先——排最前的候选承接全部流量，链上其余候选只在它失败时顶上。所有模型默认如此。
- **均衡调度**：把不同调用方 API Key 均匀分摊到各供应商。每个 Key 被分给当前绑定数最少的一家并从此粘住它：同一 Key 的多轮对话始终打到同一家供应商，尽量保持上游 prompt 缓存命中——中途换供应商等于每轮把已缓存的 token 重新全价计费。（网关保证的是供应商亲和；缓存是否命中还取决于该供应商的上游 Key 池——不同上游账号的 Key 不共享缓存域。）绑定的供应商触发熔断后，熔断窗口内发起请求的 Key 自动换绑到其他家（休眠 Key 保留原绑定，直到下次调用）；因此恢复后它的绑定数偏少、优先吸引新分配，无需后台再平衡即可自愈。模型详情页显示每家供应商当前的绑定 Key 数（进入页面时的瞬时快照）。

其余一切——失败转移、Key 轮换、熔断、预算——两种模式完全一致。

**已知限制：** 绑定表为进程内存态。重启后 Key 会被重新分配（很快收敛回同样的均匀分布）；多实例部署下各实例独立计算自己的分摊，没有跨实例共享的绑定表。从不含调度模式的旧版本滚动升级期间，未升级实例会把所有模型当 failover 运行——请在全部实例升级完成后再把模型切到均衡调度。绑定表全局上限 4096 条（Key × 模型组合），超限后最久未用的绑定被淘汰、其 Key 下次请求时重新分配——极宽的部署（数百 Key × 数十个均衡模型）会在边际上损失部分粘性。

## 成本优化

两项功能默认关闭，在后台全局设置，也可以按 API Key 单独覆盖。

**自定义系统提示词注入。** 不改客户端代码，就能给每个请求的系统提示追加统一规则。追加
的位置跟随调用方自己的协议形态，而且是确定性的：多次请求得到的系统内容字节一致，仍然能
命中上游的 prompt 缓存。后台展示的「预计节省费用 / Token」背后是一组公开的开/关
配对基准实验——实验方法与全部 150 对原始数据见
[docs/concise-output-benchmark_zh.md](docs/concise-output-benchmark_zh.md)。

**输入压缩。** 编码类 agent 会回传大量高度冗余的工具输出。Yolorouter 会识别请求中每个
内容块的类型——`go test` 输出、git diff、grep 结果、普通日志——只去掉噪声、保留信号：
失败、堆栈、每一条不同的匹配都会保留。压缩不会碰对话尾部的活跃编辑区，并且只有压完确实
更短时才替换。

缓存读 / 缓存写 token 在仪表盘、分析和成本页里全程单独计量和计价，所以 prompt 缓存省下
多少是一个能看到的数字，不是感觉。

→ **细节与调优：**
[yolorouter.com/docs/self-hosted/configuration](https://yolorouter.com/docs/self-hosted/configuration?utm_source=oss-readme&utm_medium=repo)

## 文档

| 主题 | 链接 |
| --- | --- |
| 安装（全平台、从源码构建） | [安装](https://yolorouter.com/docs/self-hosted/installation?utm_source=oss-readme&utm_medium=repo) |
| `config.yaml` 全字段与 CLI | [配置](https://yolorouter.com/docs/self-hosted/configuration?utm_source=oss-readme&utm_medium=repo) |
| 升级、回滚、卸载 | [升级与卸载](https://yolorouter.com/docs/self-hosted/updating?utm_source=oss-readme&utm_medium=repo) |
| 分层结构、协议 IR、存储 | [架构](https://yolorouter.com/docs/self-hosted/architecture?utm_source=oss-readme&utm_medium=repo) |
| API 参考与模型列表 | [文档首页](https://yolorouter.com/docs?utm_source=oss-readme&utm_medium=repo) |
| 钉钉 / 飞书登录接入 | [钉钉 / 飞书登录](docs/dingtalk-feishu-login_zh.md) |

自托管需要你自己准备各家上游供应商的 API Key。如果你不想一家家去注册和充值，
**YoloRouter Cloud** 已经在后台的预置供应商列表里，可以作为其中一个上游选中使用——
详见[托管版](https://yolorouter.com/pricing?utm_source=oss-readme&utm_medium=repo)。

## 从源码构建

依赖：**Go 1.25.7+** 与 **Node.js 22.12+**。

```bash
make build          # 仅后端 -> ./bin/yolorouter
make build-embed    # 内嵌后台的完整二进制
```

### 本地开发与调试

日常开发用一个脚本：重建、跑迁移、重启本地服务。

```bash
./scripts/dev.sh          # 全量重建 + 重启，服务在 http://localhost:8080
./scripts/dev.sh --backend    # 只改了 Go 代码用这个；前端改动用 --frontend
tail -f logs/server.log   # 服务日志 —— 调试问题先看这里
```

配置文件在 `configs/config.yaml`，SQLite 数据库在 `data/yolorouter.db`，都在
首次启动时自动生成。调试具体某个请求时，去后台请求日志的详情页：每次转发的
完整客户端请求体、上游请求体、上游响应体和逐次尝试的路由链都在那里。

改前端不需要走重建循环 —— Vite 开发服务器带热更新，跑在 5173 端口，并把
`/healthz`、`/api`、`/v1`、`/oauth/callback` 代理到后端：

```bash
cd frontend && npm run dev
```

`make test` 跑 Go 测试，`make gates` 跑 CI 强制执行的结构检查。Windows 脚本
（`scripts/dev.ps1`）、lint 与交叉编译目标见
[CONTRIBUTING.md](CONTRIBUTING.md#local-development-and-debugging)。

## 贡献

欢迎提 Issue 和 PR。请先阅读 [CONTRIBUTING.md](CONTRIBUTING.md) 与
[行为准则](CODE_OF_CONDUCT.md)。报告安全问题见 [SECURITY.md](SECURITY.md)。

## 许可证

基于 [Apache License 2.0](LICENSE) 授权。
