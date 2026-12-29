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
1. 车主在[官方 Pleos Playground](https://document.pleos.ai/en/api-reference/vehicle-data-api/getting-started/for-private-users/request-my-vehicle-api-key)选择自己的车辆品牌，阅读并接受厂商条款和隐私声明。每个厂商仅签发一个个人 API key；先在[密钥管理](https://document.pleos.ai/en/api-reference/vehicle-data-api/getting-started/for-private-users/manage-my-vehicle-api-key)核对现有密钥状态，在条款允许时使用本人有效的 Client ID、Client Secret。不要为接入 ThingsPanel 随意重新签发，旧密钥的 access token 会失效，可能影响其他工具。
2. 管理员在插件安装配置中填写自己的品牌、指定租户、VIN、API key 和随机 32 字节引用（64 位小写十六进制）；所有字段均须显式填写，并确认仅本人自托管使用。
3. 在指定租户接入设备时填写随机引用及本人授权确认。不要把 API key、VIN 或品牌账号密码写入租户接入凭证。限制插件回调网络，勿对公网暴露。
4. 仅停止 ThingsPanel 接入时，先解绑设备并删除对应的租户接入点（仅解绑设备并不移除接入点）。不再使用此实例时，在插件管理中卸载本实例并确认卸载完成，按平台流程移除该实例的安装凭据。不要仅为移除 ThingsPanel 就撤销厂商密钥；只有确需使其他使用者的同一密钥失效或怀疑凭据泄露时，才在厂商页面撤销/重新签发，并提前考虑其他工具的影响。

无数据时（例如厂商返回 4045）：核对车辆是否已在签发密钥时登记、车联网服务及隐私/数据共享设置、车型支持和数据更新情况，不直接判断为密钥错误或盲目重新签发。若新登记车辆必须重新签发密钥，先确认对其他工具的影响。参考[官方车辆列表](https://document.pleos.ai/en/api-reference/vehicle-data-api/vehicle-data-api/for-private-users/get-vehicles)及[常见问题](https://document.pleos.ai/en/api-reference/vehicle-data-api/faq)。

配置凭据保存在 Agent 私有配置和运行环境中；宿主机和 Docker 管理员仍可能查看。插件源码采用 Apache-2.0，不包含厂商数据、账号授权或 API 服务费用；实际用量、资费、隐私条件应由车主核对。仅面向个人自托管；不提供商业代管、多租户共享或第三方数据服务。

技术细节与验证记录见 [来源和验收](docs/sources-and-gates.md) 及 [隐私与部署边界](docs/owner-security.md)。
