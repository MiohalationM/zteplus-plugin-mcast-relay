# zteplus-plugin-mcast-relay（组播转单播 · 官方插件）

[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

ZTEPlus 官方插件：在已有 IPv4 组播接入的中兴原厂路由器上，将 UDP / RTP 承载的 MPEG-TS 组播频道转为局域网 HTTP 单播或定向 UDP 单播，支持 IPTV 播放、M3U 订阅、在线试收、多人共享与联网设备快捷推送。

> 仅限自有网络和有权接收的节目，安装包不含任何频道源；不修改原厂驱动、VLAN、IGMP 代理、防火墙或 FFE 硬件加速。

## 安装方式

适用 ARM64 完整版 ZTEPlus **`v2.2.0+`**（在联网设备页展示「推送组播频道」快捷入口需 **`v2.3.5+`**）：

1. 在 ZTEPlus 控制台「插件中心 → 社区插件市场」搜索 **组播转单播（`mcast-relay`）** 直接一键安装。
2. 已安装官方公共组件 [**`zteplus-box v2.4.0+`**](https://github.com/MiohalationM/zteplus-plugin-box) 时，市场会自动匹配 **轻量版（`-shared.rpkg`，约 8–10 KiB）**，与其余 8 款官方插件共用代码页；未装公共组件或需要独立运行时，自动使用 **独立版（`-arm64.rpkg`，约 2.0 MiB）**。

## 首次使用

1. 启动插件并打开「组播转单播」，选择**实际能收到组播**的网卡或已配置的 IPTV VLAN 接口。
2. 点击「导入 M3U / TXT」或直接粘贴频道列表（以下为合成格式示例，请替换为自有频道；裸地址默认按 UDP 处理）：

   ```text
   示例一台,udp://@239.1.1.1:5000
   示例二台,rtp://@239.1.1.2:5000
   ```

3. 保存后点击频道右侧「试收」，8 秒内应收到有效 MPEG-TS 封包；无信号时依次检查上游组播业务、网卡、IGMP、源地址与 UDP / RTP 协议。
4. 在电视、机顶盒或 VLC 打开面板显示的 `http://<LAN-IP>:4022/playlist.m3u`（或单个频道的 `/udp/<组地址>:<端口>`、`/rtp/<组地址>:<端口>` 地址）。HTTP 播放仅限局域网同网段访问，请勿将 4022 端口暴露至公网。
5. 如需向固定设备持续推送 UDP 单播，可在「定向 UDP 推送」添加设备，或直接从 ZTEPlus「联网设备」页点击设备上的 **「推送组播频道」** 快捷按钮；在接收端用 VLC 打开 `udp://@:<端口>` 即可观看。

## 运行边界与安全设计

- **资源上限**：最多 512 个频道、4 路并发组播、8 个并发订阅连接（含试收与最多 4 个定向 UDP 推送目标）；同频道多人共看只加入一次组播，最后一个连接退出且无推送时立即退组；连续 8 秒无有效 MPEG-TS 自动断流（定向推送 5 秒后重试）。
- **零串台与协议校验**：Linux 侧开启 `IP_MULTICAST_ALL=0` 并直接绑定组播目标地址与指定接口，避免同端口多频道串流；仅转发完整 188 字节 MPEG-TS 帧，支持 RTP v2 头、CSRC、扩展头与填充剥离，不做转码。
- **隔离与零闪存磨损**：管理界面走宿主登录态与 Unix Socket，播放端口仅监听 `RPKG_LAN_IP` 且校验局域网同网段来源；仅在显式保存配置时以 `0600` 原子替换 `RPKG_DATA_DIR/channels.json`（先校验内置 `≥ 2.5 MiB` / USB `≥ 64 MiB` 空间底线），实时统计与缓冲全驻留内存。

## 本地验证与可复现构建

源码为纯 Go 标准库零第三方依赖模块，导出 `applet.Main()` 以纳入官方九合一 `zteplus-box`：

```bash
export ZTEPLUS_ROOT=/path/to/zteplus
./verify.sh
./pack.sh dev -listen 127.0.0.1:19098 -theme light
./pack.sh dist
```

打包自动执行 `rpkg lint`、Go 校验与独立 Python 校验。

## 许可

MIT License（见 [LICENSE](LICENSE)）。
