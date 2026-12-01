# GHostNet

**零配置的局域网 P2P 聊天工具 —— 没有服务器，没有账号，不依赖互联网。**

[![Go](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)](https://go.dev)
[![License](https://img.shields.io/badge/license-MIT-8B7CF6)](LICENSE)
[![Platform](https://img.shields.io/badge/platform-linux%20%7C%20macOS%20%7C%20Windows-lightgrey)]()

GHostNet 让同一局域网内的设备自动互相发现、识别身份并直接收发消息。启动即用，不需要中心服务器、不需要注册账号、不需要连外网。身份由 Ed25519 公钥派生，消息走点对点 TCP 直连。

![screenshot](docs/screenshot.png)

---

## 特性

- **自动发现** —— 向本机所有可用网卡组播宣告，无需任何配置；周期性宣告 + 超时淘汰维护在线状态
- **稳定身份** —— PeerID 由 Ed25519 公钥派生，跨重启保持不变
- **点对点直连** —— TCP 直连收发，不经过任何中转节点
- **终端界面** —— 多节点会话、未读数、历史滚动、离线态展示；非 TTY 环境自动降级为行式 REPL
- **纯 Go，无 CGO** —— 单一静态二进制，交叉编译即可跨平台分发

---

## 安装

**用 `go install`（推荐）**

```bash
go install github.com/ziranviperis/ghostnet@latest
```

**从源码构建**

```bash
git clone https://github.com/ziranviperis/ghostnet.git
cd ghostnet
go build -o ghostnet .
```

需要 Go 1.27 或更新版本。

---

## 快速开始

在**两台**同一局域网内的机器上各运行一个实例：

```bash
# 机器 A
ghostnet daemon --name alice

# 机器 B
ghostnet daemon --name bob
```

几秒内两边就会显示对方。`Tab` 切到节点列表，`↑` `↓` 选中对方，`Enter` 开始聊天。

> 建议显式指定 `--name`：默认取主机名，两台同名主机会难以区分。

---

## 使用

### 命令

```
ghostnet daemon [flags]   运行发现层、TCP 服务与交互界面
ghostnet listen           仅运行 TCP 服务端，把收到的消息写入日志
ghostnet dial             向本机 9000 端口发送一条测试消息
```

### `daemon` 参数

| 参数 | 默认值 | 说明 |
|---|---|---|
| `--name <name>` | 主机名 | 展示用名称 |
| `--port <port>` | `9000` | 对端可访问的 TCP 端口，随宣告一起广播 |
| `--headless` | `false` | 强制行式 REPL。stdin 不是终端时会自动降级 |
| `--debug` | `false` | 输出 Debug 日志，包含每轮广播细节 |

### 快捷键

| 按键 | 作用 |
|---|---|
| `Enter` | 发送消息 |
| `Tab` | 在输入框与节点列表之间切换焦点 |
| `↑` `↓` / `k` `j` | 选择节点 |
| `PgUp` `PgDn` | 翻阅会话历史 |
| `Ctrl+C` | 退出 |

### 行式 REPL

stdin 不是终端（管道、重定向、服务环境）时自动启用：

```
/peers                      列出已发现的节点
/msg <id|name> <text>       向指定节点发送消息
/quit                       退出
```

---

## 工作原理

每个节点向 `239.255.42.42:9999` 组播组周期性宣告自己的存在（每 3 秒一次，10 秒未收到即判定离线），随后通过 TCP 直连收发**换行分隔的 JSON** 消息。

```
┌────────┐        UDP multicast 239.255.42.42:9999        ┌────────┐
│ node A │◄──────────────  announce / 3s  ───────────────►│ node B │
└────────┘                                                └────────┘
    │                                                          │
    └──────────── TCP · newline-delimited JSON ────────────────┘
```

| 层 | 实现 |
|---|---|
| 发现 | UDP 组播，宣告报文带 PeerID、公钥、名称、TCP 端口 |
| 身份 | Ed25519 密钥对；`PeerID = sha256(pubkey)[:16]` 的十六进制（32 字符） |
| 消息 | TCP 短连接，每条消息一次投递；JSON + `\n` 分帧 |
| 终端界面 | [bubbletea](https://github.com/charmbracelet/bubbletea) + [lipgloss](https://github.com/charmbracelet/lipgloss) |

### 本地文件

| 平台 | 路径 |
|---|---|
| Linux / macOS | `~/.config/ghostnet/` |
| Windows | `%AppData%\ghostnet\` |

| 文件 | 说明 |
|---|---|
| `identity.key` | Ed25519 私钥（64 字节）。**删除即更换身份** |
| `ghostnet.log` | 全屏界面运行时的日志 |

---

## 排障

组播在真实网络中相当脆弱。最常见的两种情况：

- **装了 VPN** —— VPN 网卡常常劫持全部组播流量，导致双方永远碰不上。退出 VPN 或调高其接口 metric。
- **走 Wi-Fi** —— 不少家用路由器不转发无线客户端之间的组播帧。改用有线通常即可。

完整排查清单见 [docs/troubleshooting.md](docs/troubleshooting.md)。

---

## 安全性

> [!WARNING]
> **当前版本没有任何身份认证或加密。请勿用于传输敏感信息。**

- 宣告报文不带签名，可被伪造或重放
- TCP 连接无挑战应答，任何能连上的人都可以声称自己是任意 PeerID
- 消息明文传输

身份认证（Ed25519 挑战应答）与传输加密在规划中，见 [Roadmap](#roadmap)。

---

## Roadmap

- [x] 局域网自动发现（UDP 组播）
- [x] 稳定身份（Ed25519）
- [x] 在线状态与超时淘汰
- [x] 点对点文本消息
- [x] 终端交互界面
- [ ] Ed25519 挑战应答认证
- [ ] 消息加密
- [ ] 手动添加节点（组播失效时的兜底）
- [ ] 消息持久化
- [ ] 多地址合并（同一节点多网卡可达）
- [ ] 文件传输

---

## 开发

```bash
go build ./...
go vet ./...
go test ./...
```

并发相关代码请带竞态检测运行（Windows 需要 cgo 与一个 C 编译器，如 MinGW 的 gcc）：

```bash
CGO_ENABLED=1 go test -race ./...
```

交叉编译到 Linux（静态二进制，目标机无需安装 Go）：

```bash
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o ghostnet-linux .
```

### 项目结构

```
main.go              入口与子命令分发
server.go            入站 TCP 连接管理
repl.go              行式 REPL
internal/
  discovery/         纯逻辑：宣告编解码、网卡筛选
  beacon/            运行时：组播 socket、定时广播、收包入表
  peer/              并发安全的节点表
  protocol/          TCP 报文格式
  identity/          Ed25519 身份与持久化
  tui/               全屏交互界面
```

分层原则：`discovery` 只做纯逻辑，不持有 socket、不起 goroutine；所有 socket 与 goroutine 集中在 `beacon`；`protocol`、`peer`、`identity` 不依赖任何上层。

---

## 贡献

这是一个以学习 Go 为目的的项目，欢迎 Issue 与 PR。提交前请确保 `gofmt`、`go vet` 与 `go test -race ./...` 均通过。

---

## License

[MIT](LICENSE)
