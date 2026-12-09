# Sub2API 0.2.19 人民币定制版

本目录为官方 v0.2.16 基线上的既有人民币账本改动，与官方 v0.2.19 合并后的源码。生产镜像：`sub2api-cny:0.2.19-merged`。生产 Compose：`/srv/ssd/compose/sub2api/compose.yaml`。

余额和账本金额使用 CNY；模型目录基础价格使用 USD，每个请求按其汇率快照换算一次。已有数据已经转换过，升级时不得再次执行历史货币转换。汇率快照保存在 `/srv/ssd/appdata/sub2api/data/billing-fx.json`。

`/app` 允许应用用户写入，但 CNY 模式禁止内置的官方二进制更新和官方版本回滚：官方二进制不包含人民币定制，容器内替换也不会持久化到镜像。后续升级应合并源码、测试并重建镜像；页面会明确提示该要求。

升级前数据库备份位于 `/srv/ssd/appdata/sub2api/upgrade-backups/`。不要在运行中的数据库目录直接复制文件作为数据库备份；应使用 PostgreSQL 逻辑备份。
