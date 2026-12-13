## MODIFIED Requirements

### Requirement: 版本兼容
系统 SHALL 支持Transmission 3.00、4.0.x、4.1.4与4.1.5，并依据能力规范化字段和命令。

#### Scenario: 版本兼容的可观察结果
- **WHEN** 连接3.00、4.0.0、4.0.6、4.1.4或4.1.5
- **THEN** 展示真实版本，文件添加使用metainfo，wanted数值和布尔响应均正确解释。

#### Scenario: 4.1.x兼容协议
- **WHEN** 连接用户指定的SynoCommunity 4.1.4-32或4.1.5-33对应daemon
- **THEN** 通过其保留的旧RPC协议执行握手、认证、读写、添加和文件/Tracker操作，并将JSON-RPC 2.0与未来移除旧协议的边界明确记录，不宣称支持未经验证的未来版本。
