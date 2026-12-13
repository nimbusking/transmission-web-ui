## MODIFIED Requirements

### Requirement: SynoCommunity定版接入
系统 SHALL 仅为用户确认的SynoCommunity精确版本4.1.4-32和4.1.5-33提供只读检测和可撤销XDG接入，保留供应方脚本与自带UI。

#### Scenario: 实际进程核对后接入
- **WHEN** 对4.1.4-32或4.1.5-33执行attach且真实服务账户、PID二进制/config-dir、进程环境、持久化数据位置和资源可读检查均满足
- **THEN** 仅创建指向受管理prefix/current的XDG Web链接及注册记录，不修改启动脚本或设置文件，不自行重启服务；界面提示通过套件中心重启并验证。

#### Scenario: 套件升级后继续热更新
- **WHEN** 在4.1.4-32下已接入，套件升级为4.1.5-33且注册记录前三行与实际XDG链接、prefix/current一致
- **THEN** 安装器通过预检并以热更新切换current，不重启套件、不改写原注册记录。

#### Scenario: 不安全或未知接入环境
- **WHEN** 版本不在白名单、进程身份不符、Web环境覆盖、临时数据路径、已有其他UI或工具能力不足
- **THEN** 非零退出且不替换原有UI，提供可理解的拒绝原因，inspect不写配置或创建目录。

#### Scenario: 显式解绑后卸载
- **WHEN** 用户先detach再卸载，或外部更改了注册链接
- **THEN** 仅移除仍属于自己的链接，外部改动拒绝删除；有注册记录的安装拒绝直接卸载，解绑重启可恢复原UI。
