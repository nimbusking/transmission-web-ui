## ADDED Requirements

### Requirement: 智能限流设置

Web UI SHALL 在“带宽限制”中提供智能限流开关、线路模式和默认折叠的高级设置。

#### Scenario: 服务不可用

- **WHEN** 旁路服务未安装、离线、认证失败或版本过旧
- **THEN** 开关禁用，并显示对应原因；原有带宽设置可正常使用。

#### Scenario: 备用限速冲突

- **WHEN** 启用时服务返回 `alt_speed_conflict`
- **THEN** 界面说明冲突；用户确认后先由服务接管普通限速，再关闭备用限速。

#### Scenario: 旧版服务

- **WHEN** 服务状态中没有 `capabilities`
- **THEN** 只禁用智能限流并提示升级，迁移功能不受影响。

#### Scenario: 迁移功能关闭

- **WHEN** 迁移开关关闭或没有迁移任务
- **THEN** 智能限流状态仍可查看、修改和刷新。

### Requirement: 状态与原因可见

Web UI SHALL 显示当前限速、生效原因、各窗口用量与预算，以及覆盖、失效和不可达警告。

#### Scenario: 受预算限制

- **WHEN** 24 小时规则给出最低速度值
- **THEN** 界面显示当前限速，并说明受 24 小时预算限制。

#### Scenario: Transmission 不可达

- **WHEN** 服务返回 `upstream_unavailable`
- **THEN** 界面显示 Transmission 不可达，并说明修改或关闭请求未被受理。

### Requirement: 受管字段保护

Web UI SHALL 在策略启用时将上传限速和全局连接数设为只读，并在设置导入时跳过受管字段和备用限速开关。

#### Scenario: 保存其他设置

- **WHEN** 策略启用时用户修改下载限速并保存
- **THEN** 请求只包含下载限速相关字段。

#### Scenario: 旧草稿与导入预览

- **WHEN** 启用策略前已有未保存的受管字段草稿或导入预览，或在其他标签页启用策略
- **THEN** 发送前过滤受管字段和备用限速开关，不覆盖策略。

### Requirement: 验收报告查看

Web UI SHALL 允许用户选择时段查看验收报告，并下载报告和原始审计日志。

#### Scenario: 存在异常

- **WHEN** 报告包含警告或不通过
- **THEN** 界面优先列出异常项、发生时间、实测值和界限。

### Requirement: 每日记录与范围说明

Web UI SHALL 显示并可导出每日上传量，并说明策略只管理 Transmission、默认值不是运营商标准。

#### Scenario: 导出

- **WHEN** 用户导出每日记录
- **THEN** 浏览器在本机生成 CSV，内容不含种子名称、Tracker 或账号信息。
