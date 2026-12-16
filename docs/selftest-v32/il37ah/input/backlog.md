# 项目管理 Backlog

## US-01 项目管理台账查询与新增 [5pt] @x-fe
- 验收口径：当 director 登录后查询项目时，则分页显示全部 8 项，总预算 7550 万元。 当华东区 manager 登录后，则仅返回 A、C、E、H，并可新增本区项目。 当华南区 viewer 登录时，则只返回 B、F 且不得新增项目。 当西区 viewer 查询时，则返回空列表和零合计。
- 数据范围：biz_projects, pbc_principal, pbc_scope, pbc_outbox
- 验收人：BA 业务
- 合规背责人：SA 系统
