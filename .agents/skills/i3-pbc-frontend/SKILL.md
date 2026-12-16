---
name: i3-pbc-frontend
description: 按 i3 PBC 契约实现 Vue 3 页面、表单、分页和服务端权限交互。已有静态原型时配合原型保真验收。
---
从目标工程 contracts/openapi、docs/requirements 与原型映射找到模块。先核对接口、角色、无权限状态和字段格式。

- 在 frontend/src/modules 的对应模块内组织 types、api、composables、views 和 components。统一使用 infrastructure/http。原型类名、布局和资源优先保留，避免引入会改变控件外观的全局样式。
- 真实查询驱动列表、汇总和详情。查无结果时显示空态。切换筛选时重置页码，忽略过期响应。退出、切换身份或权限失效后清空私有数据。写操作确认后按当前过滤条件重新查询。
- 按验收用例验证接口响应、表格单元格和按钮权限，核对空态及加载失败。构建前端后重新打包 JAR，防止验收旧页面。
