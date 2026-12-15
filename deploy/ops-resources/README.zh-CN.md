# 管理后台的服务器资源

仅用于 Linux、systemd、cgroup v2。生产环境由单个 `full` 应用容器处理管理和模型请求。采集脚本明确写入 `combined: true`，后台将应用和网关显示为一项。未带此标记的旧采样继续显示原来的独立网关，缺失的读数仍标记为不可用。

1. 在主机安装 Python 3，将本目录的脚本安装到 `/usr/local/libexec/aihub-ops-resources.py`，将同名服务单元安装到 `/etc/systemd/system/aihub-ops-resources.service`。文件应由 root 所有。
2. 执行 `systemctl daemon-reload` 和 `systemctl enable --now aihub-ops-resources.service`。约 5 秒后核对 `/var/lib/aihub-ops/resources.json`。服务以 systemd 分配的临时身份运行，不需要 Docker 套接字、数据库凭据或外部网络。
3. 仅给主应用容器设置 `OPS_HOST_RESOURCES=1`，将 `/var/lib/aihub-ops:/run/ops-resources:ro` 作为只读目录挂载。按正常的生产切换流程应用容器配置。默认关闭时沿用原展示。
4. 在管理员运维监控页检查采样时间与整机、主应用、PostgreSQL 和 Redis 四组读数。采样文件过期 30 秒、无法解析或大于 8192 字节时，界面显示不可用。采集端要求每个容器进程名只匹配一个 Docker scope，临时测试副本可能令相应项缺失。

整机已用内存为 MemTotal 减 MemAvailable，服务内存取各自的 memory.current。显式设置上限时分母为 memory.max，否则使用整机容量。各项上限不能相加。CPU 使用占整机算力的百分比。管理页刷新频率由页面设置决定。历史报表、数据库连接数与告警继续使用各自原有指标。
