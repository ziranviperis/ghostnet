# GHostNet

**零配置的局域网 P2P 聊天工具。**

[![Go](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)](https://go.dev)
[![License](https://img.shields.io/badge/license-MIT-8B7CF6)](LICENSE)
[![Platform](https://img.shields.io/badge/platform-linux%20%7C%20macOS%20%7C%20Windows-lightgrey)]()

GHostNet 让同一局域网内的设备自动互相发现、识别身份并直接收发消息。启动即用，不需要中心服务器、不需要注册账号、不需要连外网。身份由 Ed25519 公钥派生，消息走点对点 TCP 直连。

---

## 特性

- **自动发现** —— 向本机所有可用网卡组播宣告，无需任何配置；周期性宣告 + 超时淘汰维护节点表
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
ghostnet
```

第一次启动会自动配置目录和私钥，并询问一次用户名：

```
time=… level=INFO msg="启动 GHostNet" platform=darwin/arm64 commit=1fbd42d
time=… level=INFO msg=配置目录 path="/Users/you/Library/Application Support/ghostnet"
time=… level=INFO msg=身份密钥 algo=Ed25519 state=新建 id=c5f9d7cf
time=… level=INFO msg=加密套件 kex=X25519 aead=AES-256-GCM sig=Ed25519
time=… level=INFO msg=配置文件 path="…/config.json" state=未找到，将创建
time=… level=INFO msg=显示名称 state=未设置
请输入用户名（直接回车使用 "alice-pc"）: alice-pc
time=… level=INFO msg=显示名称 name=alice-pc
time=… level=INFO msg=监听端口 port=9000 dual_stack=true
time=… level=INFO msg=发现组播 group=239.255.42.42 port=9999
time=… level=INFO msg=历史记录 enabled=true
time=… level=INFO msg=配置已保存 path="…/config.json"
time=… level=INFO msg=正在启动发现层与消息服务
```

之后再启动就只走一遍同样的检查、不再问名字。启动参数见下面的「参数」一节。

> 端口是固定值，不在命令行上：要改就改 `config.json`。

几秒内两台机器就会互相显示，`Tab` 切到节点列表，`↑` `↓` 选中对方，`Enter` 开始聊天。

---

## 使用

### 命令

只有一条命令，没有任何子命令：

```
ghostnet [--参数]
```

### 参数

参数一律写成 `--名字`；带取值时用等号，中间不留空格：

```bash
ghostnet --name=alice --debug
```

| 参数 | 说明 |
|---|---|
| `--name[=名字]` | 重新设置用户名：带取值就直接用，不带取值就弹出来问 |
| `--headless` | 强制行式 REPL。stdin 不是终端时会自动降级 |
| `--debug` | 输出 Debug 日志，包含每轮广播细节 |
| `--no-history` | 不把聊天记录与手动节点写入磁盘（连目录都不会创建） |

`ghostnet --help` 打印同一份说明。端口不在命令行上：它是固定值，要改就改
`config.json`。

> **为什么强制等号。** `--name` 带不带取值是两种形态。要是允许 `--name alice`，
> 那 `--name --debug` 就没法只靠参数自身判断后面那一项是取值还是下一个参数——
> 结果是名字变成 `--debug`，Debug 日志永远开不起来。规定成等号之后，每个参数
> 自身就说明了自己有没有取值，`--name alice` 会被直接拒绝并提示改成
> `--name=alice`。

### 改名

界面里没有改名的地方，所以：

```bash
ghostnet --name             # 像第一次启动那样再问一次
ghostnet --name=alice       # 直接写成这个名字，不问
```

前者是给人用的：提示行里的默认值是当前的名字，直接回车就等于不改。后者是给脚本和
服务用的——那里没有人能回答提问，`--name` 不带取值会报错退出，因为「沉默地保持原名」
和「编一个名字出来」都不是用户要的。

注意改名**不改身份**：`PeerID` 来自密钥，对端列表里的还是同一个人，只是名字变了。

### 快捷键

| 按键 | 作用 |
|---|---|
| `Enter` | 在输入框：发送消息（以 `/` 开头时按命令解析，见下）；在节点列表：进入这个会话，并顺手问对方一句「还在吗」 |
| `Tab` | 在输入框与节点列表之间切换焦点 |
| `↑` `↓` / `k` `j` | 选择节点 |
| `PgUp` `PgDn` | 翻阅会话历史 |
| `Ctrl+C` | 退出 |

> **为什么只有回车会去连一下对方。** 界面上没有「在线」这个词——我们没法诚实地知道
> 这件事。列表里能看到的是两类事实：**最后一次交流是多久以前**（聊过或问过，排序只看
> 聊过的时间，也写进 `peers.json`），以及**上一次问它、它回话了没有**（右上角的
> `可达` / `无回应`）。`↑↓` 扫列表一个字节都不发出去，只有按下回车这个明确的动作才会
> 拨一次号、握一次手、立刻断开。这个结论一分多钟就会褪成灰色，因为一次成功的连接只
> 证明那一刻通路是好的。

> **界面上不写废话。** 排序规则、空会话、回车发送这类一眼可见或约定俗成的事都没有
> 提示文字，底栏只留了 `Tab`——焦点不在左栏时上下键到不了节点列表，这是一个不告诉你
> 就永远发现不了的键。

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

每个节点向 `239.255.42.42:9999` 组播组周期性宣告自己的存在（每 3 秒一次，10 秒未收到即从节点表淘汰），随后通过 TCP 直连，**先完成一次双向认证握手，再用协商出的会话密钥收发加密消息**。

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

每条消息的行尾都会标出这次会话**实际使用的地址**：出站是你拨通的那一个，入站是对方的临时源端口，后面再附上它在档案里自报的监听地址。

TCP 服务是**双栈监听**的，同一个端口同时接受 IPv4 与 IPv6；档案里也会带上全局/ULA 的 IPv6 地址。但发现层仍基于 IPv4 组播，所以纯 IPv6 节点之间要靠 `/connect` 手动指定地址，自动发现要等 `Announce` 携带地址列表那一步。

### 界面上的两类事实

界面刻意不展示「在线 / 离线」。这个判断曾经的依据是「最近有没有收到它的广播」，而那个依据两头都不准：手动登记的地址永远不会从广播来（于是 `/connect` 连上了却显示离线），广播还在也不代表现在连得上。

现在卡片上只有两类能指出出处的东西：

| 显示 | 含义 | 什么时候变 |
|---|---|---|
| 右上角 `可达` / `无回应` | 上一次询问的结果 | 一次拨号+握手真的通了 / 没通。临时记录，重启即忘，**从不参与排序**；超过一分钟褪成灰色 |
| 第二行 `3m前` / `5m前问过` / `从未` | 最近一次交流（聊天或询问）有多久以前 | 消息真的送到或真的收到时更新；光问不聊只会更新"问过"的时间。排序只看**说过话**的时间，它也会写进 `peers.json` |

「问过没回应」和「从来没问过」长得不一样，这是有意的：后者什么都不能说明。

发送失败也会说清楚：会话里保留原文并加红色 `!`（认证失败）或灰色 `!`（连不上、还在冷却），没送出去的正文回到输入框，列表上那一行也会一直带着 `!`，直到下次发送成功或收到对方消息。认证失败之所以单独用红色，是因为它已经越过网络问题那一层——对面可能根本不是你以为的那个人。

### 本地文件

| 平台 | 路径 |
|---|---|
| macOS | `~/Library/Application Support/ghostnet/` |
| Linux | `~/.config/ghostnet/` |
| Windows | `%AppData%\ghostnet\` |

> [!NOTE]
> 三个路径都由 Go 的 `os.UserConfigDir()` 决定，不额外支持 XDG 之类的覆盖。
> macOS 上它指向 `~/Library/Application Support`，**不是** `~/.config`。

| 文件 | 说明 |
|---|---|
| `identity.key` | Ed25519 私钥（64 字节）。**删除即更换身份** |
| `config.json` | 展示名与监听端口。首次启动时自动创建；改名用 `ghostnet --name` |
| `ghostnet.log` | 全屏界面运行时的日志 |
| `history/<peerid>.jsonl` | 与某个对端的聊天记录，追加写；单文件超过 1 MiB 时只保留尾部 |
| `peers.json` | 手动添加的节点与地址，以及各自最后一次说话的时间。广播里听来的地址是临时的，不落盘 |

> [!WARNING]
> `history/` 与 `peers.json` 都是**明文**。线路加密不等于磁盘加密——拿到磁盘的人不受那套握手保护。不想留下痕迹就用 `--no-history`，它连目录都不会创建。

---

## 排障

组播在真实网络中相当脆弱。发现不了节点时，**先开 `--debug` 看 `iface=` 字段**，再往下猜：

```bash
ghostnet --debug              # 名字与端口都从配置读
ghostnet --name --debug       # 顺便重新问一次名字
```

- **`--debug` 里一个 `peer seen` 都没有** —— 组播没通。常见原因是对端在另一个网段、Wi-Fi 接入点开了客户端隔离，或者虚拟机的网卡不是桥接。
- **macOS 上第一次运行就 `send failed: no route to host`** —— 「本地网络」隐私授权还没给。系统会弹一次对话框，去「系统设置 → 隐私与安全性 → 本地网络」里放行后再启动。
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
- **看得见的安全事件**：一条消息因为对方身份对不上而被拒时，界面上是**红色**的 `!` 并写明原因。这类错误已经越过了网络问题那一层（数据到了、也解开了，只是签名不符），它和「暂时连不上」必须长得不一样。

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
- [x] 节点表与超时淘汰
- [x] 点对点文本消息
- [x] 终端交互界面
- [x] Ed25519 挑战应答认证
- [x] 消息加密
- [x] 手动添加节点（组播失效时的兜底）
- [x] 消息持久化
- [x] 多地址合并（同一节点多网卡可达）
- [x] 按需询问（回车探一次「还在吗」，替代推导出来的在线状态）
- [ ] 公网可达（announce 携带地址列表）
- [ ] 文件传输

---

## 开发

```bash
go build ./...
go vet ./...
go test ./...
```

并发相关代码请带竞态检测运行。Linux 与 macOS 装上 Go 就能直接用；Windows 还需要 cgo 与一个 C 编译器（如 MinGW 的 gcc）：

```bash
go test -race ./...
```

交叉编译到 Linux（静态二进制，目标机无需安装 Go）：

```bash
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o ghostnet-linux .
```

### 项目结构

```
main.go              入口、服务装配与收尾顺序
cli.go               参数解析与首次运行的引导（身份、名字、配置）
boot.go              启动序列的打印节奏与构建信息
server.go            入站连接：握手、读循环、空闲超时
send.go              出站投递与询问：选地址、拨号、每地址失败冷却
connect.go           手动连接（/connect）与本地档案构造
history.go           聊天记录与手动节点表的落盘适配
repl.go              行式 REPL（stdin 不是终端时自动启用）
logging.go           日志级别与输出重定向
internal/
  discovery/         纯逻辑：宣告编解码、网卡筛选
  beacon/            运行时：组播 socket、定时广播、收包入表
  peer/              并发安全的节点表（多地址 + 来源 + 新鲜度 + 最后说话时间）
  transport/         按 Endpoint 拨号与监听
  secure/            握手、会话密钥、加密帧、档案交换
  protocol/          线上消息词汇
  identity/          Ed25519 身份与持久化
  config/            用户配置（展示名、端口）
  persist/           聊天记录与 peers.json
  atomicfile/        整文件原子替换
  tui/               全屏交互界面
```

分层原则：`discovery` 只做纯逻辑，不持有 socket、不起 goroutine；所有 socket 与 goroutine 集中在 `beacon`；`protocol`、`peer`、`identity` 不依赖任何上层。

---

## 贡献

这是一个以学习 Go 为目的的项目，欢迎 Issue 与 PR。提交前请确保 `gofmt`、`go vet` 与 `go test -race ./...` 均通过。

---

## License

[MIT](LICENSE)
