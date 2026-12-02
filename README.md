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

在**两台**同一局域网内的机器上各运行：

```bash
ghostnet start
```

第一次启动会把整个引导过程记在命令行上（在进入全屏界面之前，一条一条地出）：

```
time=… level=INFO msg="启动 GHostNet" platform=windows/amd64 commit=1fbd42d
time=… level=INFO msg=配置目录 path=C:\Users\you\AppData\Roaming\ghostnet
time=… level=INFO msg=身份密钥 algo=Ed25519 state=新建 id=c5f9d7cf
time=… level=INFO msg=加密套件 kex=X25519 aead=AES-256-GCM sig=Ed25519
time=… level=INFO msg=配置文件 path=…\config.json state=未找到，将创建
time=… level=INFO msg=显示名称 state=未设置
请输入用户名（直接回车使用 "alice-pc"）: alice-pc
time=… level=INFO msg=显示名称 name=alice-pc
time=… level=INFO msg=监听端口 port=9000 dual_stack=true
time=… level=INFO msg=发现组播 group=239.255.42.42 port=9999
time=… level=INFO msg=历史记录 enabled=true
time=… level=INFO msg=配置已保存 path=…\config.json
time=… level=INFO msg=正在启动发现层与消息服务
```

之后再启动就只走一遍同样的检查、不再问名字。`--no-history`、`--debug`、`--headless` 仍然可用，`--name` 的含义是「改名并写回配置」。

> 格式和运行期其它日志完全一致，只是**一条一条地出**，每条之间停约 110ms，这样才看得清启动都做了什么。只有在终端里运行时才有这个节奏；管道、服务和脚本里内容照打但一口气打完。
>
> 端口是固定值，不需要也不允许在命令行指定——正常使用中你不需要知道它的存在。要改就改 `config.json`。

几秒内两台机器就会互相显示，`Tab` 切到节点列表，`↑` `↓` 选中对方，`Enter` 开始聊天。

---

## 使用

### 命令

```
ghostnet start [flags]       正常启动：读配置、补齐首次运行所需的身份与名字，再进界面
ghostnet listen              仅运行 TCP 服务端，把收到的消息写入日志（调试用）
ghostnet dial                向本机 9000 端口发送一条测试消息（调试用）
ghostnet daemon [flags]      低层启动入口，参数全部显式给出（调试与自动化用）
```

### 参数

`start` 与 `daemon` 都接受：

| 参数 | 默认值 | 说明 |
|---|---|---|
| `--headless` | `false` | 强制行式 REPL。stdin 不是终端时会自动降级 |
| `--debug` | `false` | 输出 Debug 日志，包含每轮广播细节 |
| `--no-history` | `false` | 不把聊天记录与手动节点写入磁盘（连目录都不会创建） |

只有 `daemon` 才接受 `--name` 与 `--port`；`start` 从配置文件读它们，`--name` 在
`start` 上的含义是「改名并写回配置」。

### 快捷键

| 按键 | 作用 |
|---|---|
| `Enter` | 发送消息（以 `/` 开头时按命令解析，见下） |
| `Tab` | 在输入框与节点列表之间切换焦点 |
| `↑` `↓` / `k` `j` | 选择节点 |
| `PgUp` `PgDn` | 翻阅会话历史 |
| `Ctrl+C` | 退出 |

### 手动连接

发现层依赖 UDP 组播，而组播在 VPN、Wi-Fi 接入点、虚拟机的 NAT 网络里经常不可用。这时可以直接指定地址：

```
/connect 172.16.181.165:9201
/connect [2408:8207:1234::5]:9201
```

连接过程会照常完成认证握手，因此对端身份仍然是被证明过的；名字则来自对方在加密通道里自报的档案。登记下来的地址**不会**因为对端停止广播而消失。

### 行式 REPL

stdin 不是终端（管道、重定向、服务环境）时自动启用：

```
/peers                      列出已发现的节点
/msg <id|name> <text>       向指定节点发送消息
/connect <ip:port>          手动连接一个节点
/quit                       退出
```

---

## 工作原理

每个节点向 `239.255.42.42:9999` 组播组周期性宣告自己的存在（每 3 秒一次，10 秒未收到即判定离线），随后通过 TCP 直连，**先完成一次双向认证握手，再用协商出的会话密钥收发加密消息**。

```
┌────────┐        UDP multicast 239.255.42.42:9999        ┌────────┐
│ node A │◄──────────────  announce / 3s  ───────────────►│ node B │
└────────┘                                                └────────┘
    │                                                          │
    └──── TCP · authenticated handshake · AES-256-GCM frames ───┘
```

| 层 | 实现 |
|---|---|
| 发现 | UDP 组播，宣告报文带 PeerID、公钥、名称、TCP 端口 |
| 身份 | Ed25519 密钥对；`PeerID = sha256(pubkey)[:16]` 的十六进制（32 字符） |
| 认证 | 挑战应答握手：临时 X25519 交换 + 双方对握手摘要签名，1.5 RTT |
| 消息 | TCP 短连接，每条消息一次投递；AES-256-GCM 加密，长度前缀分帧 |
| 终端界面 | [bubbletea](https://github.com/charmbracelet/bubbletea) + [lipgloss](https://github.com/charmbracelet/lipgloss) |

每条消息的行尾都会标出这次会话**实际使用的地址**：出站是你拨通的那一个，入站是对方的临时源端口，后面再附上它在档案里自报的监听地址。两者分开显示——前者是观测，后者只是声明。

TCP 服务是**双栈监听**的，同一个端口同时接受 IPv4 与 IPv6；档案里也会带上全局/ULA 的 IPv6 地址。但发现层仍基于 IPv4 组播，所以纯 IPv6 节点之间要靠 `/connect` 手输地址，自动发现要等 `Announce` 携带地址列表那一步。

### 本地文件

| 平台 | 路径 |
|---|---|
| Linux / macOS | `~/.config/ghostnet/` |
| Windows | `%AppData%\ghostnet\` |

| 文件 | 说明 |
|---|---|
| `identity.key` | Ed25519 私钥（64 字节）。**删除即更换身份** |
| `config.json` | 展示名与监听端口。首次启动时自动创建 |
| `ghostnet.log` | 全屏界面运行时的日志 |
| `history/<peerid>.jsonl` | 与某个对端的聊天记录，追加写；单文件超过 1 MiB 时只保留尾部 |
| `peers.json` | 手动添加的节点与地址。广播里听来的地址是临时的，不落盘 |

> [!WARNING]
> `history/` 与 `peers.json` 都是**明文**。线路加密不等于磁盘加密——拿到磁盘的人不受那套握手保护。不想留下痕迹就用 `--no-history`，它连目录都不会创建。

---

## 排障

组播在真实网络中相当脆弱。发现不了节点时，**先开 `--debug` 看 `iface=` 字段**，再往下猜：

```bash
ghostnet start --debug          # 名字与端口从配置读
ghostnet daemon --name alice --debug   # 想显式指定每一个参数时
```

- **`--debug` 里一个 `peer seen` 都没有** —— 组播没通。常见原因是对端在另一个网段、Wi-Fi 接入点开了客户端隔离，或者虚拟机的网卡不是桥接。
- **`iface=` 指向奇怪的网卡** —— 枚举范围太宽，同一条宣告会被处理多次。
- **装了 VPN 但不一定是元凶** —— 程序对每张候选网卡都显式指定了出口（`IP_MULTICAST_IF`），路由表里的 VPN 优先级不会把它架空。实测过 VPN 在线、组播路由 metric 为 1 的情况下仍然互通。
- **实在不通就直接指定地址** —— `/connect <ip:port>` 完全绕开发现层。

完整排查清单见 [docs/troubleshooting.md](docs/troubleshooting.md)。

---

## 安全性

连接是双向认证并加密的。仍有一些明确的边界需要知道。

**能做到的**

- **身份不可冒充**：对端必须证明自己持有它声称的 `PeerID` 对应的私钥，否则握手失败、连接关闭。报文里没有任何"我是谁"的字段可以伪造——身份只来自握手。
- **内容不可窃听**：消息用每次会话独立协商的 AES-256-GCM 密钥加密，同网段的抓包只能看到握手阶段的公钥与签名。
- **内容不可篡改**：任一字节被改动都会导致认证失败，消息被丢弃。
- **无法重放**：整段握手包含双方的新鲜随机，旧会话的报文套不进新会话。

**做不到的**

- **防不住主动阻断**：能切断你网络的人可以让工具完全不可用。局域网内的拒绝服务不在防护范围内。
- **不隐藏元数据**：同一网段的人看得出有几台机器在跑、谁在和谁通信。
- **落盘是明文**——聊天记录与手动节点以明文写入磁盘。线路加密不等于磁盘加密，拿到你磁盘的人不受这套握手保护。
- **没有信任链**：身份是自证的（`PeerID` 就是公钥的哈希），没有 CA，也不替你判断"这个 ID 是不是我要找的人"。要确认对方是谁，需要带外核对 ID。

宣告报文本身仍然不带签名，可以被伪造或重放——但它只是一条线索：真正的证明发生在握手阶段，地址被伪造只会导致连不上，不会让你误认身份。

---

## Roadmap

- [x] 局域网自动发现（UDP 组播）
- [x] 稳定身份（Ed25519）
- [x] 在线状态与超时淘汰
- [x] 点对点文本消息
- [x] 终端交互界面
- [x] Ed25519 挑战应答认证
- [x] 消息加密
- [x] 手动添加节点（组播失效时的兜底）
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
