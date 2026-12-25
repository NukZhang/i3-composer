// Package docs 内嵌面向用户的在线指南文档，确保服务端二进制与容器运行不依赖源码目录。
package docs

import _ "embed"

// WorkBuddyQuickstartFilename 是下载 WorkBuddy 快速开始指南时的默认文件名。
const WorkBuddyQuickstartFilename = "jincheng-workbuddy-quickstart.md"

// WorkBuddyQuickstartMarkdown 与仓库 docs/WORKBUDDY_QUICKSTART.md 完全同源。
//
//go:embed WORKBUDDY_QUICKSTART.md
var WorkBuddyQuickstartMarkdown string
