# US-01 项目管理验收
## AC1
当 director 登录后查询项目时，则分页显示全部 8 项，总预算 7550 万元。
## AC2
当华东区 manager 登录后，则仅返回 A、C、E、H，并可新增本区项目。
## AC3
当华南区 viewer 登录时，则只返回 B、F 且不得新增项目。
## AC4
当西区 viewer 查询时，则返回空列表和零合计。

### 新增和拒绝
当未登录请求清单时，则返回 403。当有权用户新增时，则返回 201 并可查，事件与项目 ID 一致。

### Q2 项目编号唯一
当 director 或 manager 提交重复项目编号时，则接口返回 409，不增加业务记录和 Outbox 事件。编号字段 code 全局唯一，沿用 MySQL 表的排序规则。用 V004 增量升级并保留全部历史 SQL。项目编号唯一，ID 为技术主键。
```i3-pbc-v4
{
  "story": "US-01",
  "title": "项目管理",
  "entity": "Project",
  "slug": "projects",
  "fields": [
    [
      "code",
      "项目编号",
      "text"
    ],
    [
      "name",
      "项目名称",
      "text"
    ],
    [
      "owner",
      "负责人",
      "text"
    ],
    [
      "phase",
      "阶段",
      "text"
    ],
    [
      "budget",
      "预算（万元）",
      "int"
    ],
    [
      "progress",
      "进度（%）",
      "int"
    ]
  ],
  "summary": "budget",
  "ranges": {
    "budget": [
      0,
      100000000
    ],
    "progress": [
      0,
      100
    ]
  },
  "scopes": {
    "east": "华东区",
    "south": "华南区",
    "north": "华北区"
  },
  "roles": {
    "director": "all",
    "manager": "scope",
    "viewer": "scope"
  },
  "writers": [
    "director",
    "manager"
  ],
  "fixtures": [
    [
      "A",
      "east",
      "PR-026",
      "滨江智慧园区",
      "许清",
      "实施中",
      1280,
      68
    ],
    [
      "B",
      "south",
      "PR-027",
      "南湾物流中心",
      "陈安",
      "验收中",
      860,
      92
    ],
    [
      "C",
      "east",
      "PR-028",
      "城市数据平台",
      "周敏",
      "规划中",
      540,
      15
    ],
    [
      "D",
      "north",
      "PR-029",
      "北辰储能一期",
      "田野",
      "实施中",
      2300,
      45
    ],
    [
      "E",
      "east",
      "PR-030",
      "智造协同平台",
      "沈言",
      "已完成",
      620,
      100
    ],
    [
      "F",
      "south",
      "PR-031",
      "港区仓储改造",
      "王维",
      "实施中",
      860,
      72
    ],
    [
      "G",
      "north",
      "PR-032",
      "新城管廊监测",
      "罗一",
      "规划中",
      380,
      8
    ],
    [
      "H",
      "east",
      "PR-033",
      "园区能耗改造",
      "许清",
      "验收中",
      710,
      89
    ]
  ],
  "cases": [
    [
      "AC1",
      "director",
      "east",
      [
        "A",
        "B",
        "C",
        "D",
        "E",
        "F",
        "G",
        "H"
      ]
    ],
    [
      "AC2",
      "manager",
      "east",
      [
        "A",
        "C",
        "E",
        "H"
      ]
    ],
    [
      "AC3",
      "viewer",
      "south",
      [
        "B",
        "F"
      ]
    ],
    [
      "AC4",
      "viewer",
      "west",
      []
    ]
  ],
  "unique": "code"
}
```
