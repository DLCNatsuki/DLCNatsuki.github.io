# chat-server — 博客留言板 / 聊天室后端（备用自建方案）

> **当前状态：未接入博客。** 博客留言板已经改用 Twikoo（后端托管在腾讯云 CloudBase），
> 这个 Go 服务是早期自建方案，保留作参考或以后想自己托管时使用。
> 旧前端文件（`chat.js`、`chat.css`、原 `chatroom` shortcode）可以在 git 提交 `2b50e4d` 中找到；需要重新接入的话把注释里的前端逻辑改回来即可。

博客本身是 **Hugo 静态站点**，托管在 **GitHub Pages**，不能运行后端程序。
这个 Go 服务需要单独部署到一台能运行 Go 的机器（VPS、家里电脑、云平台等），博客页面通过 `hugo.toml` 里的 `chatAPI` 指向它。

## 功能

- **无需登录**：只要填写「署名 + 内容」就能留言
- **互相回复**：每条留言都可以点「回复」，用 `parent_id` 组成楼中楼
- **实时更新**：`GET /api/stream` 提供 SSE 推送；前端也会自动轮询兜底
- **数据持久化**：默认存 `data/messages.json`（原子写入，适合个人博客规模）
- **基本防护**：署名 ≤ 24 字、内容 ≤ 500 字；按 IP 限流（默认 10 分钟 20 条、最短间隔 2 秒）
- **管理员删除**：带 `X-Admin-Token` 可删任意留言
- **零第三方依赖**：只使用 Go 标准库，Go 1.22+

## 本地运行

```bash
cd chat-server
go run . -addr :8080
```

或编译后运行：

```bash
go build -o chat-server .
./chat-server -addr :8080 -data data/messages.json
```

Windows 下是 `chat-server.exe`。启动后打开 <http://localhost:8080/api/health> 应返回 `{"ok":true}`。

### 参数 / 环境变量

| 参数 | 环境变量 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `-addr` | `CHAT_ADDR` / `PORT` | `:8080` | 监听地址 |
| `-data` | `CHAT_DATA` | `data/messages.json` | 数据文件 |
| `-origins` | `CHAT_ORIGINS` | `*` | 允许的跨域来源，逗号分隔 |
| `-admin-token` | `CHAT_ADMIN_TOKEN` | 空 | 管理员删除令牌；留空则禁用删除 |
| `-rate-limit` | — | `20` | 每个 IP 在时间窗口内最多留言条数 |
| `-rate-window` | — | `10m` | 限流时间窗口 |
| `-min-interval` | — | `2s` | 两次留言最短间隔 |
| `-trust-proxy` | `CHAT_TRUST_PROXY=1` | 关闭 | 放在反向代理后时读取 `X-Forwarded-For` |

## API

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/health` | 健康检查 |
| GET | `/api/messages` | 返回 `{"messages":[...]}` |
| POST | `/api/messages` | 留言，JSON：`{"name":"小明","content":"你好","parent_id":""}` |
| DELETE | `/api/messages/{id}` | 删除，需请求头 `X-Admin-Token` |
| GET | `/api/stream` | SSE 实时推送（新留言 / 删除） |

```bash
# 留言
curl -X POST http://localhost:8080/api/messages \
  -H "Content-Type: application/json" \
  -d '{"name":"小明","content":"你好"}'

# 回复（parent_id 上传你回复的留言 id）
curl -X POST http://localhost:8080/api/messages \
  -H "Content-Type: application/json" \
  -d '{"name":"小红","content":"回复你","parent_id":"<留言id>"}'

# 查看
curl http://localhost:8080/api/messages

# 删除（需要启动时设置了 -admin-token 或 CHAT_ADMIN_TOKEN）
curl -X DELETE http://localhost:8080/api/messages/<留言id> \
  -H "X-Admin-Token: 你的令牌"
```

## 和 Hugo 博客对接

早期方案的前端文件已不在当前博客工作区（可在 git 历史 `2b50e4d` 找回）：

- `content/chat/index.md`（页面 `/chat/`，现在是 Twikoo 版）
- `layouts/shortcodes/chatroom.html`（现在是 Twikoo 版）
- `static/chat/chat.js`（旧前端逻辑）
- `assets/css/extended/chat.css`（旧样式）
- `hugo.toml`：`[menu.main]` 里加了「留言板」入口

如果以后想切回自建 Go 版：在 `hugo.toml` 里加回
```toml
[params]
chatAPI = 'https://chat.dlcnatsuki.top'
```
并把 old shortcode / chat.js / chat.css 从 `2b50e4d` 恢复。

⚠️ **GitHub Pages 是纯静态托管，无法在 `dlcnatsuki.top` 上直接运行这个 Go 进程**。所以最省事的做法是：
给后端一个子域名（如 `chat.dlcnatsuki.top`），或者用纯静态之外的托管方式。

## 部署示例：Ubuntu VPS + systemd + Caddy

1. 交叉编译并上传：

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o chat-server .
scp chat-server user@your-server:/opt/chat-server/
```

2. 服务器上准备目录和用户：

```bash
sudo useradd -r -s /usr/sbin/nologin chatserver
sudo mkdir -p /opt/chat-server /var/lib/chat-server
sudo chown -R chatserver:chatserver /var/lib/chat-server
```

3. systemd（`/etc/systemd/system/chat-server.service`）：

```ini
[Unit]
Description=Blog chat server
After=network.target

[Service]
ExecStart=/opt/chat-server/chat-server -addr 127.0.0.1:8080 -data /var/lib/chat-server/messages.json
Environment=CHAT_ADMIN_TOKEN=请改成随机长字符串
Environment=CHAT_TRUST_PROXY=1
Environment=CHAT_ORIGINS=https://dlcnatsuki.top
Restart=on-failure
User=chatserver

[Install]
WantedBy=multi-user.target
```

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now chat-server
```

4. Caddy（`/etc/caddy/Caddyfile`）：

```
chat.dlcnatsuki.top {
    reverse_proxy 127.0.0.1:8080
}
```

5. DNS 给 `chat.dlcnatsuki.top` 加一条 **A 记录** 指向服务器 IP；放行 80/443 端口。Caddy 会自动申请 HTTPS 证书。
6. 修好 `hugo.toml` 的 `chatAPI`，push 到 GitHub，等 Actions 发布。

## Docker

```bash
docker build -t chat-server .
docker run -d --name chat-server -p 8080:8080 \
  -v chat-data:/app/data \
  -e CHAT_ADMIN_TOKEN=请改成随机长字符串 \
  chat-server
```

## 备份与重置

所有留言都在一个 JSON 文件里（默认 `data/messages.json`，`chat-server/data/` 已在 `.gitignore` 中）。备份它即可；停止服务后删除它可清空留言。

## 安全与运营提示

- 这个聊天室设计成**完全公开匿名**，建议定期清理广告；删除用管理员令牌。
- 放在反向代理后面时务必开启 `CHAT_TRUST_PROXY=1`，否则限流会把所有人当成同一个 IP。
- 生产环境建议把 `CHAT_ORIGINS` 设为 `https://dlcnatsuki.top`，不要用默认的 `*`。
- 站点是 HTTPS 时，后端也必须是 HTTPS，否则浏览器会拦截混合内容。
- 不要选没有持久磁盘的免费托管，否则实例重启 / 重新部署后留言会丢。
