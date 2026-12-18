# Gemini Platform Proxy

用于 Google Gemini Platform（原 Vertex AI）的反向代理服务，同时支持标准项目 Key 与快速模式 Key，提供 Gemini 原生协议与 OpenAI 兼容协议转发、多项目与多地区轮询、代理节点池调度，以及可选的公开共享服务。

> **计费提醒**：`Shared Priority` 请求头仅推荐快速模式项目开启（公共凭据生成页默认开启，个人服务默认关闭）；如果你使用的是**绑定结算账户的付费项目 Key**，附加该请求头会产生额外计费，请保持关闭。

---

## 主要功能

- **两套独立服务模式**：
  - **个人服务（默认开启）**：在后台填入自己的项目 ID 与 Google API Key，创建 `sk-` 服务密钥后即可通过 `/v1`（OpenAI 格式）或 `/v1beta`（Gemini 格式）调用。调用记录不会在公开状态页显示。
  - **公共服务（默认关闭）**：开启后提供 `/express` 公共 API、`/status` 状态页与 `/credentials` 凭据生成页。用户在浏览器本地使用服务端公钥（`vpub1.`）将项目与 Key 加密为 `vxe1.` 代理密码，服务端不保存用户的 Google API Key。
- **功能后缀模型**：除原模型外，`/models` 列表同时提供 `<模型名>-假流式`、`<模型名>-抗截断`、`<模型名>-搜索`、`<模型名>-抗截断与搜索`。
- **重试与节点池**：支持多组项目凭据（随机、顺序、随机起点以后顺序）与多地区轮询，遇到 429 自动重试或切换节点；内置 Xray-core 支持常见代理协议与订阅定时更新，也可直接选本机直连。

---

## 编译与运行

### 1. Windows

1. 安装 [Go](https://go.dev/dl/)（1.27 及以上版本）和 [Git](https://git-scm.com/)。
2. 打开 PowerShell，拉取源码并编译启动：
   ```powershell
   git clone https://github.com/akiyamayosomi/gemini-platform-proxy.git
   cd gemini-platform-proxy
   $env:CGO_ENABLED="0"
   go build -trimpath -ldflags="-s -w" -o gemini-platform-proxy.exe ./cmd/gemini-platform-proxy
   .\gemini-platform-proxy.exe
   ```
3. **首次启动**时，终端会输出**管理控制台访问地址**（形如 `http://127.0.0.1:2156/xxxxxxxxxxxxxxxx/`）和**初始密码**（同时保存在 `config/state/.initial_admin_password`）。
4. 复制该地址到浏览器打开，输入初始密码登录后台，使用期间保持终端窗口运行。若本机无法直连 Google，请开启系统代理的 TUN 模式，或在后台「节点与网络」导入代理节点。

### 2. 安卓手机 Termux

适合在手机本地配合各类 AI 聊天客户端编译运行：

1. 打开 Termux，安装 Go 与 Git 并拉取编译：
   ```bash
   pkg update -y && pkg install -y golang git
   git clone https://github.com/akiyamayosomi/gemini-platform-proxy.git
   cd gemini-platform-proxy
   CGO_ENABLED=0 go build -trimpath -ldflags="-checklinkname=0 -s -w" -o gemini-platform-proxy ./cmd/gemini-platform-proxy
   ./gemini-platform-proxy
   ```
2. 复制终端输出的 `http://127.0.0.1:2156/<16位路径>/` 与初始密码，用手机浏览器打开登录后台。
3. 为防止切到后台被系统清理，建议在通知栏开启 Termux 的 **Acquire wakelock（唤醒锁）**，并在系统电池设置中将 Termux 设为无限制。

### 3. 其他环境引导

- **Linux**：安装 Go 1.27+ 后执行 `CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o gemini-platform-proxy ./cmd/gemini-platform-proxy && ./gemini-platform-proxy`。公网服务器建议通过 `GPP_LISTEN_ADDR=127.0.0.1:2156` 仅监听本机，前置 Nginx 配置 HTTPS 反代（参考 [`deploy/nginx.conf.example`](deploy/nginx.conf.example) 与 [`deploy/gemini-platform-proxy.service`](deploy/gemini-platform-proxy.service)）。
- **Docker**：克隆源码后在项目根目录执行 `docker compose up -d --build`，配置与数据库持久化在宿主机 `./config` 目录。
- **容器云平台（ClawCloud、Render、Hugging Face Spaces 等）**：
  - 支持直接关联源码仓库通过内置 `Dockerfile` 构建运行；程序会自动识别平台注入的 `PORT` 环境变量（未设置时默认监听 `2156`）。
  - 在支持持久存储的平台（如 ClawCloud）请将持久卷挂载至 `/app/config`；Render 免费实例与 Hugging Face Spaces 默认无持久硬盘，容器休眠重启后后台设置与统计记录会重置。公网运行请及时修改强密码。

---

## 后台配置与客户端接入

### 方式一：个人自用（个人服务）

1. 登录后台，在 **个人服务 -> 个人设置** 中选择是否启用代理池（默认「直连」，使用订阅节点选「代理池」）；快速模式用户可开启「附加 Shared Priority 请求头」，**付费 Key 用户请保持关闭**。
2. 进入 **个人服务 -> 个人项目池**，填入一或多组 Google Cloud `Project ID` 与 `API Key`（支持按 `project_id,key` 每行一组批量粘贴），点击左下角 **保存更改**。
3. 进入 **个人服务 -> 服务密钥**，创建一个 `sk-` 服务密钥并复制保存。
4. 在支持 Gemini 原生接口或 OpenAI 兼容接口的客户端中填写：
   - **Google AI Studio 反向代理地址**：`http://127.0.0.1:2156/v1beta`
   - **OpenAI 兼容接口地址**：`http://127.0.0.1:2156/v1`
   - **代理密码 / API 密钥**：粘贴刚创建的 `sk-` 服务密钥

### 方式二：多人共享（公共服务）

1. 登录后台，进入 **公共服务 -> 服务开关与密钥**，开启「启用公共服务」，选择是否启用代理池与子功能开关，点击左下角 **保存更改**。
2. 将 `https://你的域名/credentials` 发给使用者。使用者填入自己的 `Project ID` 与 `Google API Key`，选择连接格式后在本地生成反向代理地址与 `vxe1.` 代理密码即可在客户端连接使用。

---

## 路由与 URL 参数

### 1. 常用路由

| 用途 | 路径 | 鉴权凭据 |
| :--- | :--- | :--- |
| 个人 Gemini 接口 | `/v1beta/models` · `/v1beta/models/{model}:generateContent` · `:streamGenerateContent` | `sk-` 服务密钥 |
| 个人 OpenAI 接口 | `/v1/models` · `/v1/chat/completions` | `sk-` 服务密钥 |
| 公共转发接口 | `/express/{yes\|no}/[可选参数...]/v1beta` · `/express/{yes\|no}/[可选参数...]/v1` | `/credentials` 生成的 `vxe1.` 代理密码 |
| 公开状态与凭据页 | `/status` · `/credentials` | 公开访问（需在后台开启） |
| 健康检查 | `/healthz` | 无鉴权 |

### 2. `/express` 路径可选参数

在 `/express/{yes|no}/` 与末尾 `/v1beta`（或 `/v1`）之间可按任意顺序添加：

- `yes` / `no`：`yes` 启用参数调整以及 `-抗截断`、`-搜索`、`-抗截断与搜索` 模型；`no` 原样转发请求（两种模式均支持 `-假流式`）。
- **思考等级**（仅 `yes` 生效）：`minimal`、`low`、`medium`、`high`、`xhigh`，例如 `/express/yes/high/v1beta`。
- **流式排队超时**：`cs<秒数>`（`cs0` 为不限排队时间），例如 `/express/yes/cs90/v1beta`，仅对流式请求生效。
- **Shared Priority 请求头**：`priority-yes`（默认）或 `priority-no`（付费项目建议设为 `priority-no`）。

### 3. 常用环境变量（可选）

- `GPP_LISTEN_ADDR`：指定监听地址（如 `127.0.0.1:2156`）；未设置时依次读取 `PORT` 环境变量与配置文件端口。
- `GPP_CONFIG` / `GPP_API_KEYS` / `GPP_MODELS`：自定义主配置、服务密钥与模型配置文件路径。

---

## 许可证与说明

- **开源协议**：本项目基于 [PolyForm Noncommercial License 1.0.0](LICENSE) 协议发布，仅限个人与非商业用途免费使用。完整版权与第三方组件声明见 [NOTICE](NOTICE)。
- **项目来源与致谢**：本项目分支自社区的无头 Vertex 项目，感谢 Deconstructed_Cube、Seremiel、Quietherz、Aemeath、SCV 以及其他未留名的早期贡献者的工作。
- **隐私说明**：默认配置不记录对话正文与媒体内容，仅保留脱敏后的用量统计和短期错误摘要；公共服务模式下服务端从不保存用户的 Google API Key。
