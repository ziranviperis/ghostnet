# 排障指南

GHostNet 的发现层依赖 UDP 组播，而组播在真实网络中相当脆弱。**发现不了节点时，按下面的顺序排查。**

## 0. 先打开详细日志

```bash
ghostnet daemon --name alice --debug
```

Debug 级别会打印每一轮收到的宣告、来源、以及是从哪张网卡收到的。有了这些再往下看。

```bash
# 也可以直接看全屏界面运行时的日志文件
tail -f ~/.config/ghostnet/ghostnet.log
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

## 1. 是不是装了 VPN？

**这是最常见的原因。** VPN 网卡经常把组播流量全部劫持走，导致你的节点和对端根本不在同一条链路上。

```powershell
# Windows：查看组播路由与各接口 metric
Get-NetRoute -AddressFamily IPv4 | Where-Object { $_.DestinationPrefix -eq '224.0.0.0/4' }
Get-NetIPInterface -AddressFamily IPv4 | Sort-Object InterfaceMetric
```

```bash
# Linux
ip route show 224.0.0.0/4
ip link
```

如果某张 VPN 网卡的 `InterfaceMetric` 特别小（例如 `1`），所有组播都会从它出去，而你的对端在物理网卡那边 —— 双方永远碰不上。

**解决**：退出 VPN，或调大它的接口 metric。

```powershell
# Windows，需要管理员权限
Set-NetIPInterface -InterfaceAlias "你的VPN网卡" -InterfaceMetric 999
```

> 即使在程序里对每张网卡都调用了 `IP_MULTICAST_IF` 显式指定出口，Windows 也可能被路由表架空 —— 实测中出现过，程序无法自救。

---

## 2. Wi-Fi 会不会丢组播？

很多家用路由器默认不转发无线客户端之间的组播帧，或者开启了「AP 隔离 / 客户端隔离」。

**解决**：改用有线连接，或进路由器设置里关闭客户端隔离。这是「同一台交换机上的机器互通、但两个 Wi-Fi 设备不通」的典型原因。

---

## 3. 防火墙

需要放通两个方向：

| 协议 | 端口 | 用途 |
|---|---|---|
| UDP | `9999` | 接收宣告 |
| TCP | 你的 `--port` 端口 | 接收消息 |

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

---

## 4. 两台机器是不是共用同一个身份？

如果两个节点显示成同一个 ID，它们会**互相把对方当成「自己」而丢弃**。现象是：双方都在正常运行，但一个节点都发现不了。

判定方法：看启动日志里的 `identity loaded id=...`，两边是否相同。

常见于从同一台虚拟机克隆出来的多台机器。

**解决**：

```bash
rm ~/.config/ghostnet/identity.key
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
```

再结合第 0 节的 Debug 日志判断。

> 不建议用 `nc` 测组播：`-p`、`-b` 等参数在各 netcat 实现之间含义不同，容易得出错误结论。

---

## 7. 端口被占用

```bash
# Linux
ss -tlnp | grep 9000

# Windows
Get-NetTCPConnection -LocalPort 9000
```

换一个 `--port` 即可。注意 `--port` 同时用于 TCP 监听和宣告广播，改它不影响 UDP 组播端口。

---

## 8. 仍然不通？

请附上以下信息提 Issue：

- 操作系统与版本
- `ghostnet daemon --debug` 的完整日志
- 两台机器的 `ip addr` / `ipconfig` 输出
- 是否有 VPN、虚拟机网卡、多网卡
