# 排障指南

GHostNet 的发现层依赖 UDP 组播，而组播在真实网络中相当脆弱。**发现不了节点时，按下面的顺序排查。**

## 0. 先打开详细日志

```bash
ghostnet --debug
```

Debug 级别会打印每一轮收到的宣告、来源、以及是从哪张网卡收到的。有了这些再往下看。

```bash
# 也可以直接看全屏界面运行时的日志文件
tail -f ~/Library/Application\ Support/ghostnet/ghostnet.log   # macOS
tail -f ~/.config/ghostnet/ghostnet.log                        # Linux
```

判断方法：

| 现象 | 含义 |
|---|---|
| 完全没有 `beacon: peer seen` | 一个包都没收到，问题在网络 |
| 有 `peer seen` 但 `iface=` 指向奇怪的网卡 | 出口网卡选错了 |
| 有 `beacon: drop malformed announce` | 收到了东西，但版本或格式不匹配 |
| 两边日志里 `id=` 相同 | 两台机器共用同一个身份，见第 4 节 |
| 有 `handshake failed` | 知道对方在哪，但握手没通过：身份不符、版本不一致，或对面根本不是 GHostNet |

> [!NOTE]
> `handshake failed` 只在 Debug 级别输出。节点能互相发现、消息却一直发不出去时，几乎都是这一条——先按第 0 节打开 `--debug` 再看。

---

## 1. 组播走的是哪张网卡？

GHostNet 会枚举所有支持组播的 IPv4 网卡，在**每张网卡上分别入组并显式指定出口**（`IP_MULTICAST_IF`）。因此路由表里的默认出口不决定它走哪张网卡——先看日志，别猜。

```bash
ghostnet --debug
```

```powershell
# Windows：这张机器上程序在哪些网卡上工作
Get-NetIPInterface -AddressFamily IPv4 | Sort-Object InterfaceMetric
```

```bash
# macOS：同一件事
ifconfig | grep -E "^[a-z0-9]+:|inet "
networksetup -listallhardwareports

# Linux
ip -4 addr
```

看两个字段：

- `interfaces=N` —— 启动时选中了几张候选网卡；
- `iface=xxx` —— 每条 `peer seen` 是从哪张网卡收到的。

如果 `iface=` 全是意料之外的网卡（VPN、VMware 虚拟网卡、WSL 的 vEthernet），说明枚举范围太宽。这不致命，但会让同一条宣告被处理多次，也容易把虚拟网段上的节点混进来。

> [!NOTE]
> 早前这里写着"VPN 抢走 `224.0.0.0/4` 的路由会让组播彻底不通，程序无法自救"。
> **2026-12 复测推翻了这个结论**：Radmin VPN 在线、接口 metric 为 `1`、`224.0.0.0/4` 有 13 条路由指向它，Windows 主机与 VMware 里的 Linux 节点仍然互发现成功（`iface=以太网`）。
>
> 原因是程序对每张候选网卡都显式调用了 `IP_MULTICAST_IF`，而 Windows 尊重这个设置。所以**不要一上来就退出 VPN 或改 metric**，先按第 0 节看 `iface=`。

VPN 仍然可能造成问题的场景：VPN 客户端自己丢组播、对端其实挂在 VPN 的虚拟网段上而不是物理网段、或者 VPN 网卡也在入组并导致重复/回环。

---

## 2. Wi-Fi 会不会丢组播？

很多家用路由器默认不转发无线客户端之间的组播帧，或者开启了「AP 隔离 / 客户端隔离」。

**解决**：改用有线连接，或进路由器设置里关闭客户端隔离。这是「同一台交换机上的机器互通、但两个 Wi-Fi 设备不通」的典型原因。

---

## 3. 防火墙与系统授权

需要放通两个方向：

| 协议 | 端口 | 用途 |
|---|---|---|
| UDP | `9999` | 接收宣告 |
| TCP | `9000`（`config.json` 里的 `port`） | 接收消息 |

```bash
# Linux（测试环境用；生产请只放通端口）
systemctl stop firewalld
iptables -L INPUT -n
```

```powershell
# Windows
Get-NetFirewallProfile
```

Windows 上首次运行可执行文件时防火墙会弹窗询问 —— **如果当时点了取消，之后不会再问**，需要手动添加规则。

### macOS：这是本程序在 Mac 上最常见的坑

macOS 15 起，组播收发要过一道「本地网络」隐私授权（TCC）。**没授权时发送会直接失败**，
日志里是这样的：

```
level=WARN msg="beacon: send failed" iface=en0 err="…sendto: no route to host"
```

此时路由表看着完全正常（`224.0.0/4` 挂在网卡上），`/connect` 也能用 —— 因为被拦的是
组播，不是 TCP。处理顺序：

1. 第一次运行时系统会弹一次「允许…访问本地网络」，点允许；**点了拒绝就得手动来**：
   系统设置 → 隐私与安全性 → 本地网络，把跑它的终端（Terminal / iTerm / 你打包的 App）打开。
2. 授权后必须**重启进程**才生效，改完再看 `--debug` 里有没有 `peer seen`。
3. 从 `cron`、`launchd`、SSH 会话里跑，可能拿不到这个授权；先用普通终端确认能发现，再谈后台化。

> 判断方法：同一条命令重跑一次就好了，说明是授权而不是网络 —— 授权前 en0 与 en5 会
> **同时**报 `no route to host`，而真实的网络问题通常只影响其中一张网卡。

---

## 4. 两台机器是不是共用同一个身份？

如果两个节点显示成同一个 ID，它们会**互相把对方当成「自己」而丢弃**。现象是：双方都在正常运行，但一个节点都发现不了。

判定方法：看启动日志里的 `identity loaded id=...`，两边是否相同。

常见于从同一台虚拟机克隆出来的多台机器。

**解决**：

```bash
rm ~/Library/Application\ Support/ghostnet/identity.key   # macOS
rm ~/.config/ghostnet/identity.key                        # Linux
rm %AppData%\ghostnet\identity.key                        # Windows
```

重启后会生成新身份。注意这会丢掉原有身份，之前认识你的人需要重新认识。

---

## 5. 虚拟机网络模式

VMware 的 **NAT 和 Host-Only 模式不会转发「宿主机 → 虚拟机」方向的组播**（反方向可以）。

用虚拟机做测试时，请把网卡设成 **桥接（Bridged）**，让虚拟机和宿主机处在同一个物理二层网络。

---

## 6. 确认程序真的收到了包

先排除「程序根本没加入组播组」这种可能：

```bash
# Linux：确认 9999 端口上确实有 socket 在监听
ss -ulnp | grep 9999

# macOS：同一件事
lsof -nP -iUDP:9999
```

再结合第 0 节的 Debug 日志判断。

> 不建议用 `nc` 测组播：`-p`、`-b` 等参数在各 netcat 实现之间含义不同，容易得出错误结论。

---

## 7. 端口被占用

```bash
# Linux
ss -tlnp | grep 9000

# macOS
lsof -nP -iTCP:9000 -sTCP:LISTEN

# Windows
Get-NetTCPConnection -LocalPort 9000
```

改 `config.json` 里的 `port` 即可。这个端口同时用于 TCP 监听和宣告广播，改它不影响 UDP 组播端口。

---

## 8. 仍然不通？

请附上以下信息提 Issue：

- 操作系统与版本
- `ghostnet --debug` 的完整日志
- 两台机器的 `ip addr` / `ifconfig` / `ipconfig` 输出
- 是否有 VPN、虚拟机网卡、多网卡
