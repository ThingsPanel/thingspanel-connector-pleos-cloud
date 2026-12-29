# Pleos 自有车辆数据监测

通过 Pleos 官方 My Vehicle Data API，在 ThingsPanel 中查看欧洲地区已登记的 Hyundai、Kia、Genesis 自有车辆状态。适合车主个人自托管环境，使用自己的 API key；每个插件实例仅对应一个品牌、一辆车及一个指定租户。

## 支持的数据
| 数据 | 单位 |
|---|---|
| 电池剩余电量 | % |
| 充电枪连接、充电状态 | 布尔值 |
| 预计剩余充电时间 | 分钟 |
| 预计续航、累计里程 | km |

不同车型、服务订阅和数据更新周期可能影响可用字段。采集成功在线不等于车辆在线。仅监测，不唤醒车辆、不发送控制指令、不采集定位或行程。

## 配置与使用
1. 车主在[官方 Pleos Playground](https://document.pleos.ai/en/api-reference/vehicle-data-api/getting-started/for-private-users/request-my-vehicle-api-key)选择自己的车辆品牌，阅读并接受厂商条款和隐私声明，取得个人 Client ID、Client Secret。
2. 管理员在插件安装配置中填写自己的品牌、指定租户、VIN、API key 和随机 32 字节引用（64 位小写十六进制）；所有字段均须显式填写，并确认仅本人自托管使用。
3. 在指定租户接入设备时填写随机引用及本人授权确认。不要把 API key、VIN 或品牌账号密码写入租户接入凭证。限制插件回调网络，勿对公网暴露。
4. 停止使用时解绑设备，并在厂商页面撤销个人 API key。

配置凭据保存在 Agent 私有配置和运行环境中；宿主机和 Docker 管理员仍可能查看。插件源码采用 Apache-2.0，不包含厂商数据、账号授权或 API 服务费用；实际用量、资费、隐私条件应由车主核对。仅面向个人自托管；不提供商业代管、多租户共享或第三方数据服务。

当前提供 0.1.0 源码和本地模拟验证；正式安装包及原版平台、真实车辆验证尚未完成。技术细节与验证记录见 [来源和验收](docs/sources-and-gates.md) 及 [隐私与部署边界](docs/owner-security.md)。
