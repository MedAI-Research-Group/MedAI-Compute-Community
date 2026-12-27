# 安全与部署

请通过 GitHub 私密安全报告或维护者的私密联系方式报告安全问题。公开工单和测试只使用合成数据，避免粘贴真实账号、地址、令牌、私钥和日志。

## 首次部署

- 使用独立服务账号。Docker 用户组拥有主机高权限，限制服务和套接字访问。公共贡献的 CI 作业只能使用隔离的临时执行器。
- 在部署 Nginx 前，将示例域名和证书路径替换为受控站点的实际配置。先完成 TLS 和 HTTP 跳转验证，再开放登录。旧版前端容器仅用于隔离网络，要求内部服务名 server，外部访问须经 TLS 网关。
- 生产配置、初始化凭据、SSH 主机密钥、JWT 密钥和实例密码密钥在仓库外单独生成与保管。不得把真实配置打进镜像。初始化后删除临时凭据并轮换必要的密钥。
- 先用临时实例验证成员隔离、资源配额、网络策略和恢复流程。训练镜像在独立测试节点验证后再上架。
- 切勿把真实数据集、业务数据库、运行日志或内部验收报告提交到版本库。升级前核对备份与回退步骤。

## 依赖与可选功能

- 服务端使用独立的 Moby Go 客户端和 API 模块。AWS SDK 仍有模块级公告。升级或启用新功能时，在 Linux 上从 server 目录执行 govulncheck ./...，并检查实际发布的二进制文件。当前的检查结果不能覆盖其他构建标签或外部部署。
- 社区版前端按 web/src/router/index.js 注册功能。旧模板中的表单设计器、富文本编辑和动态组件加载页面未启用，依赖也已移除。请勿直接注册这些模板页面。确有需求时，应先选用受维护的依赖并重新进行安全审查和构建测试。

## Docker Engine

请在各节点使用已包含下列修复的受维护稳定版。对于 Docker 官方版本，这组公告的最低基线为 29.8.2。建议采用最新安全补丁，参考 [Docker Engine 29 发布说明](https://docs.docker.com/engine/release-notes/29/)。

| 范围 | 上游公告 |
|---|---|
| 插件权限校验 | [CVE-2026-33997](https://github.com/advisories/GHSA-pxq6-2prw-chj9) |
| 容器文件复制及归档解压 | [CVE-2026-41567](https://github.com/advisories/GHSA-x86f-5xw2-fm2r)、[CVE-2026-41568](https://github.com/advisories/GHSA-vp62-88p7-qqf5)、[CVE-2026-42306](https://github.com/advisories/GHSA-rg2x-37c3-w2rh) |
| Swarm 加密覆盖网络 | [CVE-2026-92542](https://github.com/advisories/GHSA-6m9p-4h64-m6vh) |
| 镜像仓库连接 | [CVE-2026-92543](https://github.com/advisories/GHSA-7cfq-22r6-qp73) |

在有权只读查询相应引擎的受信任管理终端上运行 `bash scripts/deploy-medai-tianqi.sh --check-docker`。先确认 Docker 上下文指向实际计算节点。此检查只读取服务端版本，不修改节点。无法解析的版本、预发布版本及低于基线的发行版需要单独核对供应商补丁记录。更新 Go 客户端不会更新节点上的 dockerd。引擎升级前先在隔离环境验证 GPU、存储驱动、项目配额和工作目录迁移，再安排维护窗口。
